package main

// Cloudflare tunnel, supervised: if cloudflared dies or loses its connection,
// it is restarted and the new public URL is announced in the chat and status.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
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
	proto string // protocol of the current attempt
	edges string // "static" (IPs passed with --edge) or "dns" (cloudflared's own SRV lookup)
	try   int
}

// Ways to reach Cloudflare's edge, tried in turn until one connects.
// HTTP/2 over TCP 7844 first: QUIC (UDP) is dropped on many networks and VPNs.
// Static edge IPs first: VPNs in TUN mode with "fake-ip" DNS (sing-box, Clash,
// v2rayN, Hiddify...) cannot answer the SRV lookup cloudflared does for
// _v2-origintunneld._tcp.argotunnel.com, so cloudflared quits with
// "lookup argotunnel.com: no such host". Passing the edge IPs skips that lookup.
var tunnelAttempts = []struct{ proto, edges string }{
	{"http2", "static"},
	{"http2", "static"},
	{"quic", "static"},
	{"http2", "dns"},
	{"auto", "dns"},
}

// Known Cloudflare tunnel edge addresses (region1 / region2.v2.argotunnel.com),
// used when DNS-over-HTTPS can't refresh them.
var fallbackEdges = map[string][]string{
	"region1.v2.argotunnel.com": {"198.41.192.7", "198.41.192.27", "198.41.192.37", "198.41.192.47", "198.41.192.57", "198.41.192.67", "198.41.192.77", "198.41.192.107", "198.41.192.167", "198.41.192.227"},
	"region2.v2.argotunnel.com": {"198.41.200.13", "198.41.200.23", "198.41.200.33", "198.41.200.43", "198.41.200.53", "198.41.200.63", "198.41.200.73", "198.41.200.113", "198.41.200.193", "198.41.200.233"},
}

// dohLookup resolves an A record over HTTPS (port 443), which works where
// plain DNS is filtered or faked. Addresses are IPs, so no DNS is needed to reach them.
func dohLookup(name string) []string {
	urls := []string{
		"https://1.1.1.1/dns-query?type=A&name=" + name,
		"https://8.8.8.8/resolve?type=A&name=" + name,
		"https://1.0.0.1/dns-query?type=A&name=" + name,
	}
	client := &http.Client{Timeout: 6 * time.Second}
	for _, u := range urls {
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("Accept", "application/dns-json")
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		var d struct {
			Answer []struct {
				Type int    `json:"type"`
				Data string `json:"data"`
			}
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&d)
		resp.Body.Close()
		if err != nil {
			continue
		}
		var ips []string
		for _, a := range d.Answer {
			if a.Type == 1 && net.ParseIP(a.Data) != nil {
				ips = append(ips, a.Data)
			}
		}
		if len(ips) > 0 {
			return ips
		}
	}
	return nil
}

// edgeArgs returns --edge flags for a few addresses in each region, plus
// --edge-bind-address when the edge is only reachable outside a VPN.
func (t *Tunnel) edgeArgs() []string {
	var edges []string
	if len(t.app.cfg.TunnelEdges) > 0 {
		for _, e := range t.app.cfg.TunnelEdges {
			if !strings.Contains(e, ":") {
				e += ":7844"
			}
			edges = append(edges, e)
		}
	} else {
		for _, region := range []string{"region1.v2.argotunnel.com", "region2.v2.argotunnel.com"} {
			ips := dohLookup(region)
			src := "DNS-over-HTTPS"
			if len(ips) == 0 {
				ips, src = append([]string(nil), fallbackEdges[region]...), "built-in list"
			}
			rand.Shuffle(len(ips), func(i, j int) { ips[i], ips[j] = ips[j], ips[i] })
			if len(ips) > 4 {
				ips = ips[:4]
			}
			log.Printf("tunnel: %s edges from %s: %s", region, src, strings.Join(ips, ", "))
			for _, ip := range ips {
				edges = append(edges, ip+":7844")
			}
		}
	}
	args := []string{"--edge-ip-version", "4"}
	for _, e := range edges {
		args = append(args, "--edge", e)
	}
	if bind := t.pickRoute(edges); bind != "" {
		args = append(args, "--edge-bind-address", bind)
	}
	return args
}

// pickRoute probes TCP to the edge, first over the default route (the VPN, if
// one is on), then from each physical network adapter. Many VPNs refuse port
// 7844 while the plain connection allows it; binding to the adapter's address
// sends cloudflared's traffic around the VPN. Returns "" for the default route.
func (t *Tunnel) pickRoute(edges []string) string {
	if b := t.app.cfg.TunnelBind; b != "" {
		if b == "default" {
			return ""
		}
		return b
	}
	probe := func(local string) bool {
		d := net.Dialer{Timeout: 4 * time.Second}
		if local != "" {
			d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(local)}
		}
		for i, e := range edges {
			if i >= 3 {
				break
			}
			c, err := d.Dial("tcp4", e)
			if err == nil {
				c.Close()
				return true
			}
			log.Printf("tunnel: probe %s via %s: %v", e, orDefault(local), err)
		}
		return false
	}
	if probe("") {
		log.Printf("tunnel: edge reachable over the default route")
		return ""
	}
	for _, ip := range physicalIPv4s() {
		if probe(ip) {
			log.Printf("tunnel: edge reachable from adapter address %s; binding cloudflared to it (bypasses the VPN for the tunnel only)", ip)
			return ip
		}
	}
	log.Printf("tunnel: edge not reachable by any route; trying anyway")
	return ""
}

func orDefault(s string) string {
	if s == "" {
		return "default route"
	}
	return s
}

// physicalIPv4s lists IPv4 addresses of real network adapters, skipping VPN/TUN ones.
func physicalIPv4s() []string {
	skip := []string{"vpn", "tun", "tap", "wintun", "wireguard", "wg", "sing", "clash", "v2ray", "xray", "hiddify",
		"nekoray", "outline", "zerotier", "tailscale", "loopback", "vethernet", "virtualbox", "vmware", "hyper-v", "docker", "wsl"}
	_, fake, _ := net.ParseCIDR("198.18.0.0/15")
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	var out []string
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(ifc.Name)
		bad := false
		for _, k := range skip {
			if strings.Contains(name, k) {
				bad = true
				break
			}
		}
		if bad {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || ip.IsLinkLocalUnicast() || fake.Contains(ip) || cgnat.Contains(ip) {
				continue
			}
			out = append(out, ip.String())
		}
	}
	return out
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
	if cfg.Tunnel == "ngrok" {
		for ctx.Err() == nil {
			exe, err := findNgrok()
			if err != nil {
				t.set("", "error", err.Error())
				log.Printf("tunnel: %v", err)
				sleepCtx(ctx, 30*time.Second)
				continue
			}
			started := time.Now()
			t.runNgrokOnce(ctx, exe)
			if ctx.Err() != nil {
				return
			}
			if time.Since(started) > 2*time.Minute {
				backoff = 2 * time.Second
			}
			_, _, e := t.Snapshot()
			t.set("", "reconnecting", e)
			log.Printf("tunnel: ngrok exited, restarting in %s", backoff)
			sleepCtx(ctx, backoff)
			if backoff < time.Minute {
				backoff *= 2
			}
		}
		return
	}
	for ctx.Err() == nil {
		exe, err := findCloudflared()
		if err != nil {
			t.set("", "error", err.Error())
			log.Printf("tunnel: %v", err)
			sleepCtx(ctx, 30*time.Second)
			continue
		}
		started := time.Now()
		at := tunnelAttempts[t.try%len(tunnelAttempts)]
		t.proto, t.edges = at.proto, at.edges
		if p := cfg.TunnelProtocol; p != "" {
			t.proto = p
		}
		log.Printf("tunnel: attempt %d: protocol %s, edge %s", t.try+1, t.proto, t.edges)
		wentOnline := t.runOnce(ctx, exe)
		if wentOnline {
			t.try = 0 // what worked is tried first next time
			for i, a := range tunnelAttempts {
				if a.proto == t.proto && a.edges == t.edges {
					t.try = i
					break
				}
			}
		} else {
			t.try++
			log.Printf("tunnel: never connected; trying another way to reach Cloudflare")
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
	args := []string{"tunnel", "--no-autoupdate", "--no-prechecks", "--protocol", t.proto}
	if t.edges == "static" {
		args = append(args, t.edgeArgs()...)
	}
	if cfg.Tunnel == "named" && cfg.TunnelName != "" {
		args = append(args, "run", "--url", local, cfg.TunnelName)
	} else {
		args = append(args, "--url", local)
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
		if strings.Contains(line, "no such host") && strings.Contains(line, "argotunnel") {
			u, s, _ := t.Snapshot()
			t.set(u, s, "DNS can't resolve Cloudflare's tunnel servers (VPN fake-ip DNS?); retrying with built-in edge addresses")
		} else if strings.Contains(line, "ERR") && strings.Contains(line, "failed") {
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
