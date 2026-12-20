// harkmcp: lets Hark reach this computer over MCP.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var version = "0.7.1"

const usage = `harkmcp %s — let Hark reach this computer over MCP.

Usage:
  harkmcp                     start the server and a Cloudflare tunnel; prints the URL and token
  harkmcp run [flags]         same, with flags:
      --port N                local port (default 8765)
      --no-tunnel             don't start a tunnel (use your own; see --public-url)
      --public-url URL        the https address of your own/named tunnel
      --tunnel-name NAME      run this named Cloudflare tunnel instead of a quick one
      --tunnel-protocol P     force http2, quic or auto (default: try each in turn)
      --tunnel KIND           quick (Cloudflare, default), named, ngrok, none
  harkmcp ngrok TOKEN [DOMAIN]  use ngrok (works through VPNs; free fixed domain)
      --read-only             Hark can look but not change anything
      --root DIR              only allow files under DIR (repeatable)
      --no-shell --no-input --no-screenshots
      --background            no console output (used by autostart and VS Code)
  harkmcp chat                the Hark chat in this terminal (no VS Code needed)
  harkmcp status              is it running, the URL, tunnel state
  harkmcp connect             the URL and token to give Hark
  harkmcp stop                stop the running server
  harkmcp token               print the token
  harkmcp rotate-token        issue a new token (Hark needs the new one)
  harkmcp autostart on|off    start with Windows (signed-in user)
  harkmcp version

Files: %s
`

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	args := os.Args[1:]
	cmd := "run"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	cfg, err := loadConfig()
	if err != nil {
		fatal("reading %s: %v", configPath(), err)
	}
	switch cmd {
	case "run":
		run(cfg, args)
	case "chat":
		chatCLI(cfg)
	case "token":
		fmt.Println(cfg.Token)
	case "rotate-token":
		cfg.Token = newToken()
		if err := cfg.save(); err != nil {
			fatal("%v", err)
		}
		fmt.Println(cfg.Token)
		fmt.Fprintln(os.Stderr, "New token saved. Restart harkmcp and give Hark the new token.")
	case "status", "connect":
		st, err := localStatus(cfg)
		if err != nil {
			fmt.Println("harkmcp is not running.")
			os.Exit(1)
		}
		if cmd == "connect" {
			fmt.Printf("URL:   %s\nToken: %s\n", st.URL, cfg.Token)
			return
		}
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(b))
	case "stop":
		req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/bridge/stop", cfg.Port), nil)
		req.Header.Set("X-Harkmcp-Bridge", cfg.BridgeKey)
		if _, err := http.DefaultClient.Do(req); err != nil {
			fmt.Println("harkmcp is not running.")
			return
		}
		fmt.Println("Stopped.")
	case "autostart":
		on := len(args) > 0 && args[0] == "on"
		if err := setAutostart(on); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("Start with Windows: %v\n", autostartEnabled())
	case "ngrok":
		if len(args) < 1 {
			fatal("usage: harkmcp ngrok <authtoken> [domain]")
		}
		cfg.NgrokAuthtoken = strings.TrimSpace(args[0])
		if len(args) > 1 {
			cfg.NgrokDomain = strings.TrimSpace(args[1])
		}
		cfg.Tunnel = "ngrok"
		if err := cfg.save(); err != nil {
			fatal("%v", err)
		}
		fmt.Println("ngrok saved; harkmcp will use it from the next start.")
	case "version", "--version", "-v":
		fmt.Println("harkmcp", version)
	case "help", "-h", "--help":
		fmt.Printf(usage, version, homeDir())
	default:
		fmt.Printf(usage, version, homeDir())
		os.Exit(2)
	}
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "harkmcp: "+format+"\n", a...)
	os.Exit(1)
}

func localStatus(cfg *Config) (*Status, error) {
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/bridge/status", cfg.Port), nil)
	req.Header.Set("X-Harkmcp-Bridge", cfg.BridgeKey)
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var st Status
	return &st, json.NewDecoder(resp.Body).Decode(&st)
}

func run(cfg *Config, args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	port := fs.Int("port", 0, "")
	noTunnel := fs.Bool("no-tunnel", false, "")
	publicURL := fs.String("public-url", "", "")
	tunnelName := fs.String("tunnel-name", "", "")
	tunnelProto := fs.String("tunnel-protocol", "", "")
	tunnelKind := fs.String("tunnel", "", "")
	readOnly := fs.Bool("read-only", false, "")
	noShell := fs.Bool("no-shell", false, "")
	noInput := fs.Bool("no-input", false, "")
	noShots := fs.Bool("no-screenshots", false, "")
	background := fs.Bool("background", false, "")
	var roots multiFlag
	fs.Var(&roots, "root", "")
	_ = fs.Parse(args)

	// These flags apply to this run only; config.json keeps the defaults.
	if *port > 0 {
		cfg.Port = *port
	}
	if *noTunnel {
		cfg.Tunnel = "none"
	}
	if *publicURL != "" {
		cfg.PublicURL = *publicURL
	}
	if *tunnelKind != "" {
		cfg.Tunnel = *tunnelKind
	}
	if *tunnelProto != "" {
		cfg.TunnelProtocol = *tunnelProto
	}
	if *tunnelName != "" {
		cfg.Tunnel, cfg.TunnelName = "named", *tunnelName
	}
	if *readOnly {
		cfg.ReadOnly = true
	}
	if *noShell {
		cfg.AllowShell = false
	}
	if *noInput {
		cfg.AllowInputControl = false
	}
	if *noShots {
		cfg.AllowScreenshots = false
	}
	if len(roots) > 0 {
		cfg.AllowedRoots = roots
	}

	// Logs: ~/.harkmcp/server.log, plus the console when there is one.
	logFile, _ := os.OpenFile(logPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if logFile != nil {
		if st, _ := logFile.Stat(); st != nil && st.Size() > 5<<20 {
			logFile.Truncate(0)
		}
	}
	var w io.Writer = logFile
	if !*background && logFile != nil {
		w = io.MultiWriter(os.Stderr, logFile)
	} else if logFile == nil {
		w = os.Stderr
	}
	log.SetOutput(w)
	log.SetFlags(log.LstdFlags)

	if st, err := localStatus(cfg); err == nil {
		if !*background {
			fmt.Printf("harkmcp is already running (pid %d).\nURL:   %s\nToken: %s\n", st.PID, st.URL, cfg.Token)
		}
		return
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", cfg.Host, cfg.Port))
	if err != nil {
		fatal("port %d is busy (%v). Use --port or stop what uses it.", cfg.Port, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	app := &App{cfg: cfg, bridge: NewBridge(), started: time.Now(), cancel: cancel}
	app.hark = newHarkLink(app)
	app.tunnel = &Tunnel{app: app, state: "starting"}
	if cfg.Tunnel == "none" {
		app.tunnel.state = "off"
	}
	app.server = mcp.NewServer(&mcp.Implementation{Name: "harkmcp", Title: "Hark MCP (remote computer)", Version: version},
		&mcp.ServerOptions{Instructions: instructions})
	app.addChatTools()
	registerAttachmentTools(app)
	app.addSystemTools()
	app.addFileTools()
	app.addScreenTools()
	app.addVSCodeTools()

	srv := &http.Server{Handler: app.routes(), ReadHeaderTimeout: 15 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("http: %v", err)
			cancel()
		}
	}()
	log.Printf("harkmcp %s listening on http://%s:%d (pid %d)", version, cfg.Host, cfg.Port, os.Getpid())
	app.writeStatus()
	go app.tunnel.Run(ctx)
	go app.hark.Run(ctx)

	if !*background {
		go func() {
			deadline := time.Now().Add(60 * time.Second)
			for time.Now().Before(deadline) && ctx.Err() == nil {
				if _, state, _ := app.tunnel.Snapshot(); state == "online" || state == "off" {
					break
				}
				time.Sleep(300 * time.Millisecond)
			}
			url := app.publicURL()
			if url == "" {
				url = "(no public URL — tunnel " + func() string { _, s, e := app.tunnel.Snapshot(); return s + " " + e }() + ")"
			}
			fmt.Printf("\n  harkmcp %s is running\n  ─────────────────────────────────────────────\n  URL    %s\n  Token  %s\n"+
				"  ─────────────────────────────────────────────\n  Tell Hark: \"Add my harkmcp MCP server at %s\" and\n"+
				"  paste the token into Hark's secure form. Ctrl+C stops it.\n\n", version, url, cfg.Token, url)
		}()
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	select {
	case <-sig:
	case <-ctx.Done():
	}
	log.Printf("stopping")
	cancel()
	app.tunnel.Stop()
	shutCtx, c2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer c2()
	_ = srv.Shutdown(shutCtx)
	_ = os.Remove(statusPath())
}
