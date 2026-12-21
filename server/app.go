package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type App struct {
	cfg     *Config
	bridge  *Bridge
	tunnel  *Tunnel
	server  *mcp.Server
	started time.Time
	cancel  context.CancelFunc
	hark    *HarkLink
}

func (a *App) publicURL() string {
	if a.cfg.PublicURL != "" {
		return strings.TrimRight(a.cfg.PublicURL, "/") + "/mcp"
	}
	if u, _, _ := a.tunnel.Snapshot(); u != "" {
		return u + "/mcp"
	}
	return ""
}

type Status struct {
	Version     string         `json:"version"`
	PID         int            `json:"pid"`
	Port        int            `json:"port"`
	URL         string         `json:"url"`
	Tunnel      string         `json:"tunnel"`
	TunnelError string         `json:"tunnel_error,omitempty"`
	Started     string         `json:"started"`
	Executable  string         `json:"executable"`
	ReadOnly    bool           `json:"read_only"`
	HarkLink    map[string]any `json:"hark_link,omitempty"`
	ConvLink    ConvLink       `json:"conv_link"`
	ConvLinks   int            `json:"conv_links"`
}

func (a *App) status() Status {
	_, state, e := a.tunnel.Snapshot()
	exe, _ := os.Executable()
	return Status{Version: version, PID: os.Getpid(), Port: a.cfg.Port, URL: a.publicURL(), Tunnel: state,
		TunnelError: e, Started: a.started.Format(time.RFC3339), Executable: exe, ReadOnly: a.cfg.ReadOnly, HarkLink: a.hark.Snapshot(), ConvLink: a.hark.ActiveLink(), ConvLinks: len(a.bridge.Meta().Links)}
}

func (a *App) writeStatus() {
	b, _ := json.MarshalIndent(a.status(), "", "  ")
	_ = os.WriteFile(statusPath(), b, 0o600)
}

func (a *App) announceURL(url string) {
	if url == "" {
		return
	}
	log.Printf("public URL: %s/mcp", url)
	a.bridge.Add(Event{Role: "system", Kind: "tunnel", Text: "Tunnel online at " + url + "/mcp"})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// fromTunnel: cloudflared and ngrok connect from 127.0.0.1 too, but they add
// Cf-*, Ngrok-* or X-Forwarded-* headers. The bridge never accepts those.
func fromTunnel(r *http.Request) bool {
	for k := range r.Header {
		k = strings.ToLower(k)
		if strings.HasPrefix(k, "cf-") || strings.HasPrefix(k, "ngrok-") ||
			strings.HasPrefix(k, "x-forwarded-") || k == "forwarded" || k == "x-real-ip" {
			return true
		}
	}
	return r.Host != "" && !strings.HasPrefix(r.Host, "127.0.0.1") && !strings.HasPrefix(r.Host, "localhost") && !strings.HasPrefix(r.Host, "[::1]")
}

func (a *App) bridgeAuth(next func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("X-Harkmcp-Bridge")
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		if fromTunnel(r) || ip == nil || !ip.IsLoopback() ||
			subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.BridgeKey)) != 1 {
			writeJSON(w, 403, map[string]string{"error": "forbidden"})
			return
		}
		next(w, r)
	}
}

func (a *App) mcpAuth(h http.Handler) http.Handler {
	want := []byte("Bearer " + a.cfg.Token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeJSON(w, 401, map[string]string{"error": "unauthorized"})
			return
		}
		h.ServeHTTP(w, r)
	})
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return a.server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true})
	mux.Handle("/mcp", a.mcpAuth(handler))
	mux.Handle("/mcp/", a.mcpAuth(handler))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "name": "harkmcp", "version": version})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "harkmcp %s is running. Hark connects to /mcp with its bearer token.\n", version)
	})

	b := a.bridge
	mux.HandleFunc("GET /bridge/status", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, a.status())
	}))
	mux.HandleFunc("GET /bridge/connection", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"url": a.publicURL(), "token": a.cfg.Token})
	}))
	mux.HandleFunc("POST /bridge/hello", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		var info map[string]any
		_ = json.NewDecoder(r.Body).Decode(&info)
		b.mu.Lock()
		b.extInfo = info
		b.extLastSeen = time.Now()
		b.mu.Unlock()
		writeJSON(w, 200, map[string]any{"ok": true, "status": a.status()})
	}))
	mux.HandleFunc("GET /bridge/events", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		b.touch()
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		evs, reset, cur, ep, waiting := b.WaitEvents(after, r.URL.Query().Get("epoch"), 25*time.Second)
		writeJSON(w, 200, map[string]any{"events": evs, "reset": reset, "cursor": cur, "epoch": ep,
			"hark_waiting": waiting, "status": a.status()})
	}))
	mux.HandleFunc("GET /bridge/conversations", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"conversations": b.ListConversations()})
	}))
	mux.HandleFunc("GET /bridge/conversation", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Query().Get("name"))
		evs := readConversation(filepath.Join(convDir(), name))
		if evs == nil {
			evs = []Event{}
		}
		writeJSON(w, 200, map[string]any{"name": name, "events": evs})
	}))
	mux.HandleFunc("POST /bridge/new", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		archived := b.NewConversation()
		a.hark.ConversationChanged()
		writeJSON(w, 200, map[string]any{"archived": archived})
	}))
	mux.HandleFunc("POST /bridge/resume", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		archived, err := b.Resume(body.Name)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		a.hark.ConversationChanged()
		m := b.Meta()
		writeJSON(w, 200, map[string]any{"ok": true, "archived": archived, "links": m.List(), "followed": a.hark.FollowLinks(m), "link": a.hark.ActiveLink()})
	}))
	mux.HandleFunc("POST /bridge/reply", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 400<<20)
		var body struct {
			Text  string          `json:"text"`
			Files []attachmentIn  `json:"files"`
			IDE   json.RawMessage `json:"ide"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, 400, map[string]string{"error": "bad request: " + err.Error()})
			return
		}
		text := strings.TrimSpace(body.Text)
		if text == "" && len(body.Files) == 0 {
			writeJSON(w, 400, map[string]string{"error": "empty"})
			return
		}
		if len(body.Files) > 20 {
			writeJSON(w, 400, map[string]string{"error": "attach at most 20 files at once"})
			return
		}
		var files []Attachment
		for _, f := range body.Files {
			att, err := saveAttachment(f)
			if err != nil {
				for _, done := range files {
					os.Remove(done.Path())
				}
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			files = append(files, att)
		}
		a.hark.SetIDE(body.IDE)
		ev := b.Add(Event{Role: "user", Text: text, Files: files, Account: a.hark.AccountTag(false)})
		a.hark.Kick()
		writeJSON(w, 200, map[string]any{"ok": true, "event": ev})
	}))
	mux.HandleFunc("GET /bridge/hark/accounts", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("refresh") != "" {
			a.hark.Refresh(r.Context(), r.URL.Query().Get("id"))
		}
		writeJSON(w, 200, map[string]any{"accounts": a.hark.Accounts(), "link": a.hark.Snapshot()})
	}))
	mux.HandleFunc("POST /bridge/hark/accounts/add", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Session, Label string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		acc, err := a.hark.AddAccount(r.Context(), body.Session, body.Label)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		a.hark.Refresh(r.Context(), acc.ID)
		writeJSON(w, 200, map[string]any{"id": acc.ID, "email": acc.Email, "accounts": a.hark.Accounts()})
	}))
	mux.HandleFunc("POST /bridge/hark/accounts/remove", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ ID string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := a.hark.RemoveAccount(body.ID); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		a.writeStatus()
		writeJSON(w, 200, map[string]any{"accounts": a.hark.Accounts()})
	}))
	mux.HandleFunc("GET /bridge/hark/conversations", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		acc := a.hark.account(r.URL.Query().Get("id"))
		if acc == nil {
			writeJSON(w, 400, map[string]string{"error": "no Hark account linked"})
			return
		}
		convs, err := a.hark.Conversations(r.Context(), acc.Session)
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"conversations": convs})
	}))
	// link: choose the active account, its notify chat, on/off, the message text; optional test send.
	mux.HandleFunc("POST /bridge/hark/handoff", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		if err := a.hark.Handoff(r.Context()); err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	mux.HandleFunc("POST /bridge/hark/link", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Account      *string `json:"account"`
			Conversation *string `json:"conversation"`
			Title        *string `json:"title"`
			Enabled      *bool   `json:"enabled"`
			Text         *string `json:"text"`
			Test         bool    `json:"test"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		c := a.cfg
		if body.Account != nil && a.hark.account(*body.Account) != nil {
			c.HarkActive = *body.Account
		}
		acc := a.hark.active()
		if acc != nil && body.Conversation != nil {
			acc.Conversation = *body.Conversation
			if body.Title != nil {
				acc.ConversationTitle = *body.Title
			}
		}
		if body.Enabled != nil {
			c.HarkNotify = *body.Enabled
		}
		if body.Text != nil {
			c.HarkNotifyText = *body.Text
		}
		if err := c.save(); err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		// Choosing a chat re-links the live local conversation to it.
		if acc != nil && (body.Account != nil || body.Conversation != nil) && acc.Conversation != "" {
			b.SetLink(a.hark.linkFor(acc, acc.Conversation))
		}
		if body.Test {
			if _, err := a.hark.send(r.Context(), acc, "harkmcp is linked: what you write in the VS Code Hark chat will arrive here."); err != nil {
				writeJSON(w, 502, map[string]string{"error": err.Error()})
				return
			}
		}
		a.writeStatus()
		writeJSON(w, 200, map[string]any{"ok": true, "link": a.hark.Snapshot(), "accounts": a.hark.Accounts()})
	}))
	mux.HandleFunc("GET /bridge/requests", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"requests": b.TakeRequests(25 * time.Second)})
	}))
	mux.HandleFunc("POST /bridge/result", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID     string         `json:"id"`
			Result map[string]any `json:"result"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		b.PutResult(body.ID, body.Result)
		writeJSON(w, 200, map[string]any{"ok": true})
	}))
	mux.HandleFunc("GET /bridge/media/{name}", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(mediaDir(), filepath.Base(r.PathValue("name"))))
	}))
	mux.HandleFunc("POST /bridge/stop", a.bridgeAuth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true})
		go func() { time.Sleep(200 * time.Millisecond); a.cancel() }()
	}))
	return mux
}
