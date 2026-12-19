package main

// Cloudflare tunnel, supervised: if cloudflared dies or loses its connection,
// it is restarted and the new public URL is announced in the chat and status.

import (
	"bufio"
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
	"sync"
	"time"
)

var quickURL = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

type Tunnel struct {
	app   *App
	mu    sync.Mutex
	url   string
	state string // starting | online | reconnecting | off | error
	err   string
	cmd   *exec.Cmd
	proto string // auto, or http2 when QUIC (UDP 7844) is blocked
}

func (t *Tunnel) Snapshot() (url, state, errMsg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.url, t.state, t.err
}

func (t *Tunnel) set(url, state, errMsg string) {
	t.mu.Lock()
	t.url, t.state, t.err = url, state, errMsg
	t.mu.Unlock()
	t.app.writeStatus()
	t.app.bridge.mu.Lock()
	t.app.bridge.notifyStateChange()
	t.app.bridge.mu.Unlock()
}

func cloudflaredAsset() (string, string) {
	arch := runtime.GOARCH
	switch runtime.GOOS {
	case "windows":
		return "cloudflared-windows-" + arch + ".exe", "cloudflared.exe"
	case "darwin":
		return "cloudflared-darwin-" + arch + ".tgz", "cloudflared"
	default:
		return "cloudflared-linux-" + arch, "cloudflared"
	}
}

// findCloudflared: next to harkmcp.exe, on PATH, in ~/.harkmcp/bin, else download.
func findCloudflared() (string, error) {
	asset, name := cloudflaredAsset()
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), name)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath("cloudflared"); err == nil {
		return p, nil
	}
	local := filepath.Join(binDir(), name)
	if _, err := os.Stat(local); err == nil {
		return local, nil
	}
	if runtime.GOOS == "darwin" {
		return "", errf("install cloudflared with: brew install cloudflared")
	}
	_ = os.MkdirAll(binDir(), 0o700)
	log.Printf("downloading %s", asset)
	resp, err := http.Get("https://github.com/cloudflare/cloudflared/releases/latest/download/" + asset)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", errf("downloading cloudflared: HTTP %d", resp.StatusCode)
	}
	tmp := local + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return "", err
	}
	f.Close()
	_ = os.Chmod(tmp, 0o755)
	return local, os.Rename(tmp, local)
}

// Run keeps the tunnel up until ctx ends.
func (t *Tunnel) Run(ctx context.Context) {
	cfg := t.app.cfg
	if cfg.Tunnel == "none" {
		t.set(cfg.PublicURL, "off", "")
		return
	}
	backoff := 2 * time.Second
	for ctx.Err() == nil {
		exe, err := findCloudflared()
		if err != nil {
			t.set("", "error", err.Error())
			log.Printf("tunnel: %v", err)
			sleepCtx(ctx, 30*time.Second)
			continue
		}
		started := time.Now()
		if t.proto == "" {
			t.proto = "auto"
		}
		wentOnline := t.runOnce(ctx, exe)
		if !wentOnline {
			// Never connected: networks that block QUIC need HTTP/2 over TCP 443/7844. Alternate.
			if t.proto == "auto" {
				t.proto = "http2"
			} else {
				t.proto = "auto"
			}
			log.Printf("tunnel: never connected; next try uses --protocol %s", t.proto)
		}
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > 2*time.Minute {
			backoff = 2 * time.Second
		}
		_, _, e := t.Snapshot()
		t.set("", "reconnecting", e)
		log.Printf("tunnel: cloudflared exited, restarting in %s", backoff)
		sleepCtx(ctx, backoff)
		if backoff < time.Minute {
			backoff *= 2
		}
	}
}

func (t *Tunnel) runOnce(ctx context.Context, exe string) (wentOnline bool) {
	cfg := t.app.cfg
	local := fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
	var args []string
	if cfg.Tunnel == "named" && cfg.TunnelName != "" {
		args = []string{"tunnel", "--no-autoupdate", "--protocol", t.proto, "run", "--url", local, cfg.TunnelName}
	} else {
		args = []string{"tunnel", "--no-autoupdate", "--protocol", t.proto, "--url", local}
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(runCtx, exe, args...)
	// If it hasn't connected in 45 s, kill it so the supervisor retries (maybe with HTTP/2).
	go func() {
		select {
		case <-time.After(45 * time.Second):
			if _, s, _ := t.Snapshot(); s != "online" {
				log.Printf("tunnel: no connection after 45s, restarting cloudflared")
				cancel()
			}
		case <-runCtx.Done():
		}
	}()
	hideWindow(cmd)
	pipe, _ := cmd.StderrPipe()
	cmd.Stdout = cmd.Stderr
	t.set("", "starting", "")
	if err := cmd.Start(); err != nil {
		t.set("", "error", err.Error())
		return false
	}
	t.mu.Lock()
	t.cmd = cmd
	t.mu.Unlock()

	named := cfg.Tunnel == "named"
	sc := bufio.NewScanner(pipe)
	for sc.Scan() {
		line := sc.Text()
		log.Printf("cloudflared: %s", line)
		if !named {
			if m := quickURL.FindString(line); m != "" {
				_, state, _ := t.Snapshot()
				if state != "online" {
					t.set(m, "starting", "")
				}
			}
		}
		if strings.Contains(line, "Registered tunnel connection") {
			url := cfg.PublicURL
			if !named {
				url, _, _ = t.Snapshot()
			}
			_, prevState, _ := t.Snapshot()
			if prevState != "online" {
				t.set(url, "online", "")
				t.app.announceURL(url)
			}
			wentOnline = true
		}
		if strings.Contains(line, "ERR") && strings.Contains(line, "failed") {
			u, s, _ := t.Snapshot()
			t.set(u, s, truncate(line, 300))
		}
	}
	_ = cmd.Wait()
	return wentOnline
}

func (t *Tunnel) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cmd != nil && t.cmd.Process != nil {
		_ = t.cmd.Process.Kill()
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
