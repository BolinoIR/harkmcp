package main

// Hark chat link: when the user writes in the VS Code chat, post a short
// "check messages" into their own Hark conversation so Hark wakes up and reads
// it over MCP. Uses the same first-party web routes as the Hark web app (the
// wire calls documented by the Chark SDK, github.com/BolinoIR/chark):
//   GET  https://app.hark.com/api/conversations
//   GET  https://app.hark.com/api/conversations/main?timezone=...
//   POST https://app.hark.com/api/messages/send?cid=<id>
// authenticated with the user's own session cookie __Secure-hark.session_token.
// Off unless the user links it; the cookie stays in ~/.harkmcp/config.json (0600).

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

var harkBase = func() string {
	if b := os.Getenv("HARKMCP_HARK_BASE"); b != "" {
		return b
	}
	return "https://app.hark.com"
}()

type HarkLink struct {
	app *App

	mu         sync.Mutex
	kick       chan struct{}
	lastSent   time.Time
	lastSeqAt  int64 // readUpto when we last pinged; a new ping waits until Hark read past it
	pending    bool
	lastResult string
	lastError  string
}

func newHarkLink(a *App) *HarkLink { return &HarkLink{app: a, kick: make(chan struct{}, 1)} }

func (h *HarkLink) enabled() bool {
	c := h.app.cfg
	return c.HarkSession != "" && c.HarkNotify
}

// Kick is called on every message the user writes in VS Code.
func (h *HarkLink) Kick() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

func (h *HarkLink) Snapshot() map[string]any {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.app.cfg
	out := map[string]any{"linked": c.HarkSession != "", "enabled": h.enabled(),
		"conversation": c.HarkConversation, "conversation_title": c.HarkConversationTitle}
	if !h.lastSent.IsZero() {
		out["last_sent"] = h.lastSent.Format(time.RFC3339)
	}
	if h.lastError != "" {
		out["error"] = h.lastError
	}
	return out
}

func (h *HarkLink) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.kick:
		}
		// Debounce: people send thoughts in pieces.
		quiet := time.NewTimer(4 * time.Second)
	collect:
		for {
			select {
			case <-ctx.Done():
				return
			case <-h.kick:
				quiet.Reset(4 * time.Second)
			case <-quiet.C:
				break collect
			}
		}
		if !h.enabled() {
			continue
		}
		b := h.app.bridge
		b.mu.Lock()
		waiting := b.waiting
		unread := len(b.unreadLocked(false))
		readUpto := b.readUpto
		b.mu.Unlock()
		if waiting || unread == 0 {
			continue // Hark is already listening, or already read them
		}
		h.mu.Lock()
		// One nudge until Hark reads; nudge again only after 10 minutes unread.
		skip := h.pending && readUpto == h.lastSeqAt && time.Since(h.lastSent) < 10*time.Minute
		h.mu.Unlock()
		if skip {
			continue
		}
		text := h.app.cfg.HarkNotifyText
		if strings.TrimSpace(text) == "" {
			text = "check messages"
		}
		err := h.send(ctx, text)
		h.mu.Lock()
		if err != nil {
			h.lastError = err.Error()
			log.Printf("hark link: %v", err)
		} else {
			h.lastError = ""
			h.lastSent = time.Now()
			h.pending = true
			h.lastSeqAt = readUpto
		}
		h.mu.Unlock()
		if err != nil {
			b.Add(Event{Role: "system", Kind: "warning", Text: "Couldn't notify Hark: " + err.Error()})
		} else {
			b.Add(Event{Role: "activity", Tool: "hark_notify", Text: "Told Hark: “" + text + "”"})
		}
		h.app.writeStatus()
	}
}

func (h *HarkLink) request(ctx context.Context, method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, harkBase+"/api"+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Origin", harkBase)
	req.Header.Set("Referer", harkBase+"/")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "harkmcp/"+version+" (+https://github.com/BolinoIR/harkmcp)")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.AddCookie(&http.Cookie{Name: "__Secure-hark.session_token", Value: h.app.cfg.HarkSession})
	c := &http.Client{Timeout: 30 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return nil, errf("Hark session expired or invalid (HTTP %d); link it again", resp.StatusCode)
	case resp.StatusCode == 429:
		return nil, errf("Hark rate-limited the request (HTTP 429)")
	case resp.StatusCode >= 300:
		return nil, errf("Hark answered HTTP %d: %s", resp.StatusCode, truncate(strings.TrimSpace(string(data)), 200))
	}
	return data, nil
}

type harkConv struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	Archived bool   `json:"archived"`
}

func (h *HarkLink) Conversations(ctx context.Context) ([]harkConv, error) {
	data, err := h.request(ctx, "GET", "/conversations", nil)
	if err != nil {
		return nil, err
	}
	var raw []map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		var wrapped struct {
			Conversations []map[string]any `json:"conversations"`
		}
		if err2 := json.Unmarshal(data, &wrapped); err2 != nil {
			return nil, errf("unexpected /conversations answer")
		}
		raw = wrapped.Conversations
	}
	var out []harkConv
	for _, m := range raw {
		c := harkConv{}
		for _, k := range []string{"id", "conversationId", "threadId"} {
			if s, ok := m[k].(string); ok && s != "" {
				c.ID = s
				break
			}
		}
		c.Title, _ = m["title"].(string)
		c.Kind, _ = m["kind"].(string)
		c.Archived, _ = m["archived"].(bool)
		if c.ID != "" && !c.Archived {
			if c.Title == "" && c.Kind != "project" {
				c.Title = "Main chat"
			}
			out = append(out, c)
		}
	}
	return out, nil
}

func (h *HarkLink) mainConversation(ctx context.Context) (string, error) {
	data, err := h.request(ctx, "GET", "/conversations/main?timezone="+localZone(), nil)
	if err != nil {
		return "", err
	}
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	for _, k := range []string{"id", "conversationId", "threadId"} {
		if s, ok := m[k].(string); ok && s != "" {
			return s, nil
		}
	}
	return "", errf("could not find the main Hark conversation")
}

func (h *HarkLink) send(ctx context.Context, text string) error {
	cid := h.app.cfg.HarkConversation
	if cid == "" {
		var err error
		if cid, err = h.mainConversation(ctx); err != nil {
			return err
		}
	}
	body := map[string]any{"timezone": localZone(), "conversationId": cid, "message": text,
		"idempotencyKey": newUUID()}
	_, err := h.request(ctx, "POST", "/messages/send?cid="+cid, body)
	return err
}

func localZone() string {
	if z := time.Local.String(); z != "" && z != "Local" {
		return z
	}
	_, off := time.Now().Zone()
	return fmt.Sprintf("Etc/GMT%+d", -off/3600)
}

// newUUID returns a random RFC 4122 version-4 UUID (Hark requires one per send).
func newUUID() string {
	var b [16]byte
	_, _ = crand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
