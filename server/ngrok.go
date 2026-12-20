package main

// ngrok tunnel: the agent reaches ngrok over ordinary HTTPS (port 443), so it
// works through VPNs and filters that block Cloudflare's tunnel port, and a
// free ngrok account comes with one fixed domain, so the URL never changes.

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var ngrokURL = regexp.MustCompile(`url=(https://[^\s"]+)`)

func ngrokExeName() string {
	if runtime.GOOS == "windows" {
		return "ngrok.exe"
	}
	return "ngrok"
}

// findNgrok: next to harkmcp.exe, on PATH, in ~/.harkmcp/bin, else download the official agent.
func findNgrok() (string, error) {
	name := ngrokExeName()
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath("ngrok"); err == nil {
		return p, nil
	}
	local := filepath.Join(binDir(), name)
	if _, err := os.Stat(local); err == nil {
		return local, nil
	}
	ext := "tgz"
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		ext = "zip"
	}
	goos := runtime.GOOS
	if goos == "android" {
		goos = "linux"
	}
	u := fmt.Sprintf("https://bin.equinox.io/c/bNyj1mQVY4c/ngrok-v3-stable-%s-%s.%s", goos, runtime.GOARCH, ext)
	log.Printf("tunnel: downloading ngrok agent from %s", u)
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(u)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", errf("downloading ngrok: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 200<<20))
	if err != nil {
		return "", err
	}
	var bin []byte
	if ext == "zip" {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return "", err
		}
		for _, f := range zr.File {
			if filepath.Base(f.Name) == name {
				rc, err := f.Open()
				if err != nil {
					return "", err
				}
				bin, err = io.ReadAll(rc)
				rc.Close()
				if err != nil {
					return "", err
				}
			}
		}
	} else {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return "", err
		}
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if err != nil {
				break
			}
			if filepath.Base(h.Name) == name {
				bin, _ = io.ReadAll(tr)
			}
		}
	}
	if len(bin) == 0 {
		return "", errf("ngrok download did not contain %s", name)
	}
	_ = os.MkdirAll(binDir(), 0o700)
	tmp := local + ".part"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return "", err
	}
	return local, os.Rename(tmp, local)
}

// ngrokConfig writes a private agent config so the user's own ngrok.yml is untouched.
func ngrokConfig(cfg *Config) (string, error) {
	p := filepath.Join(homeDir(), "ngrok.yml")
	body := fmt.Sprintf("version: \"3\"\nagent:\n  authtoken: %s\n  update_check: false\n", cfg.NgrokAuthtoken)
	return p, os.WriteFile(p, []byte(body), 0o600)
}

func (t *Tunnel) runNgrokOnce(ctx context.Context, exe string) (wentOnline bool) {
	cfg := t.app.cfg
	if cfg.NgrokAuthtoken == "" {
		t.set("", "error", "ngrok needs an authtoken: run  harkmcp ngrok <authtoken> [domain]")
		sleepCtx(ctx, 30*time.Second)
		return false
	}
	conf, err := ngrokConfig(cfg)
	if err != nil {
		t.set("", "error", err.Error())
		return false
	}
	args := []string{"http", fmt.Sprintf("127.0.0.1:%d", cfg.Port), "--config", conf,
		"--log", "stdout", "--log-format", "logfmt", "--log-level", "info", "--inspect=false"}
	if d := strings.TrimSpace(cfg.NgrokDomain); d != "" {
		d = strings.TrimPrefix(strings.TrimPrefix(d, "https://"), "http://")
		args = append(args, "--url", "https://"+strings.TrimSuffix(d, "/"))
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	hideWindow(cmd)
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = cmd.Stdout
	t.set("", "starting", "")
	if err := cmd.Start(); err != nil {
		t.set("", "error", err.Error())
		return false
	}
	t.mu.Lock()
	t.cmd = cmd
	t.mu.Unlock()
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		log.Printf("ngrok: %s", line)
		if strings.Contains(line, "started tunnel") {
			if m := ngrokURL.FindStringSubmatch(line); m != nil {
				url := m[1]
				t.set(url, "online", "")
				t.app.announceURL(url)
				wentOnline = true
			}
		}
		if (strings.Contains(line, "lvl=eror") || strings.Contains(line, "lvl=crit")) && strings.Contains(line, "err=") {
			u, s, _ := t.Snapshot()
			msg := strings.Trim(line[strings.Index(line, "err=")+4:], `"`)
			if i := strings.Index(msg, `\n`); i > 0 {
				msg = msg[:i]
			}
			t.set(u, s, "ngrok: "+truncate(msg, 280))
		}
		if strings.Contains(line, "session closed") || strings.Contains(line, "reconnecting") {
			u, _, e := t.Snapshot()
			t.set(u, "reconnecting", e)
		}
		if strings.Contains(line, "client session established") {
			if u, s, _ := t.Snapshot(); s == "reconnecting" && u != "" {
				t.set(u, "online", "")
			}
		}
	}
	_ = cmd.Wait()
	return wentOnline
}
