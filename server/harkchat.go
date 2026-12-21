package main

// Hark chat link.
//
// When the user writes in the VS Code chat, harkmcp posts their words into a
// Hark conversation they picked ("A message from HarkMCP has been sent by the
// user: ..."), then watches that conversation and mirrors what Hark is doing
// (thinking, tool steps, its reply) back into the VS Code chat as one live card.
//
// It also shows each linked account's email and remaining usage, and keeps
// several accounts (sessions) with one active.
//
// Uses the same first-party web routes as the Hark web app, as documented by
// the Chark SDK (github.com/BolinoIR/chark), implemented natively:
//   GET  /api/auth/get-session            who is signed in
//   GET  /api/billing/summary             plan and usage meters
//   GET  /api/conversations               main chat + Projects
//   GET  /api/conversations/main          main chat id
//   GET  /api/conversations/status        live per-thread status
//   GET  /api/messages/history?v=2        conversation snapshot (records shape)
//   POST /api/messages/send?cid=<id>      send a message
// authenticated with the user's own session cookie __Secure-hark.session_token.
// Sessions stay in ~/.harkmcp/config.json (owner-only) and never leave this PC
// except to app.hark.com.

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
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

// AccountInfo is what the extension shows for an account.
type AccountInfo struct {
	ID                string      `json:"id"`
	Label             string      `json:"label,omitempty"`
	Email             string      `json:"email,omitempty"`
	Name              string      `json:"name,omitempty"`
	Active            bool        `json:"active"`
	Conversation      string      `json:"conversation,omitempty"`
	ConversationTitle string      `json:"conversation_title,omitempty"`
	Plan              string      `json:"plan,omitempty"`
	Daily             *UsageMeter `json:"daily,omitempty"`
	Monthly           *UsageMeter `json:"monthly,omitempty"`
	Checked           string      `json:"checked,omitempty"`
	Error             string      `json:"error,omitempty"`
}

type UsageMeter struct {
	Used             float64 `json:"used"`
	Limit            float64 `json:"limit"`
	RemainingPercent int     `json:"remaining_percent"`
	ResetsAt         string  `json:"resets_at,omitempty"`
}

type HarkLink struct {
	app  *App
	kick chan struct{}

	mu           sync.Mutex
	notifiedUpTo int64  // last user-event seq already forwarded to Hark
	notifiedEp   string // bridge epoch notifiedUpTo belongs to (seqs restart per local conversation)
	lastSent     time.Time
	lastError    string
	info         map[string]*AccountInfo // by account id
	guarded      map[string]string       // account id -> meter|reset already warned about
	ide          *IDEContext
	lastTag      string
	formsSeen    map[string]bool
	watchCancel  context.CancelFunc
}

func newHarkLink(a *App) *HarkLink {
	h := &HarkLink{app: a, kick: make(chan struct{}, 1), info: map[string]*AccountInfo{}}
	// Don't forward what was written before this start.
	a.bridge.mu.Lock()
	h.notifiedUpTo, h.notifiedEp = lastUserSeq(a.bridge.events), a.bridge.epoch
	a.bridge.mu.Unlock()
	return h
}

func lastUserSeq(evs []*Event) int64 {
	var n int64
	for _, e := range evs {
		if e.Role == "user" && e.Seq > n {
			n = e.Seq
		}
	}
	return n
}

// ConversationChanged re-bases the forwarding cursor when the live local
// conversation changes. Event seqs restart at 1 in every local conversation, so
// a cursor left over from the previous one would swallow the new chat's first
// messages (they were never sent to Hark). A new chat starts from 0; a resumed
// one skips what it already holds.
func (h *HarkLink) ConversationChanged() {
	b := h.app.bridge
	b.mu.Lock()
	up, ep := lastUserSeq(b.events), b.epoch
	b.mu.Unlock()
	h.mu.Lock()
	h.notifiedUpTo, h.notifiedEp = up, ep
	if h.watchCancel != nil {
		h.watchCancel()
		h.watchCancel = nil
	}
	h.mu.Unlock()
}

// ---------------------------------------------------------------- accounts

// tagFor names an account for the chat's account tags; empty unless several accounts are linked.
func (h *HarkLink) tagFor(acc *HarkAccount) string {
	if acc == nil || len(h.app.cfg.HarkAccounts) < 2 {
		return ""
	}
	for _, v := range []string{acc.Email, acc.Label, acc.Name, acc.ID} {
		if v != "" {
			return v
		}
	}
	return ""
}

// AccountTag is the account the next message goes to (or the one Hark last heard from).
func (h *HarkLink) AccountTag(last bool) string {
	if last {
		h.mu.Lock()
		t := h.lastTag
		h.mu.Unlock()
		if t != "" {
			return t
		}
	}
	return h.tagFor(h.active())
}

func (h *HarkLink) active() *HarkAccount {
	c := h.app.cfg
	for i := range c.HarkAccounts {
		if c.HarkAccounts[i].ID == c.HarkActive {
			return &c.HarkAccounts[i]
		}
	}
	if len(c.HarkAccounts) > 0 {
		return &c.HarkAccounts[0]
	}
	return nil
}

func (h *HarkLink) account(id string) *HarkAccount {
	if id == "" {
		return h.active()
	}
	c := h.app.cfg
	for i := range c.HarkAccounts {
		if c.HarkAccounts[i].ID == id {
			return &c.HarkAccounts[i]
		}
	}
	return nil
}

func (h *HarkLink) enabled() bool { return h.app.cfg.HarkNotify && h.active() != nil }

// AddAccount checks the session with Hark and stores it. Re-adding the same
// email replaces that account's session (a fresh sign-in).
func (h *HarkLink) AddAccount(ctx context.Context, session, label string) (*HarkAccount, error) {
	session = strings.TrimSpace(session)
	session = strings.TrimPrefix(session, "__Secure-hark.session_token=")
	if len(session) < 16 {
		return nil, errf("that doesn't look like a session cookie")
	}
	email, name, err := h.whoami(ctx, session)
	if err != nil {
		return nil, err
	}
	c := h.app.cfg
	for i := range c.HarkAccounts {
		if email != "" && strings.EqualFold(c.HarkAccounts[i].Email, email) {
			c.HarkAccounts[i].Session, c.HarkAccounts[i].Name = session, name
			if label != "" {
				c.HarkAccounts[i].Label = label
			}
			return &c.HarkAccounts[i], c.save()
		}
	}
	acc := HarkAccount{ID: randomString(6), Label: label, Email: email, Name: name, Session: session}
	c.HarkAccounts = append(c.HarkAccounts, acc)
	if c.HarkActive == "" || len(c.HarkAccounts) == 1 {
		c.HarkActive = acc.ID
	}
	return &c.HarkAccounts[len(c.HarkAccounts)-1], c.save()
}

func (h *HarkLink) RemoveAccount(id string) error {
	c := h.app.cfg
	out := c.HarkAccounts[:0]
	for _, a := range c.HarkAccounts {
		if a.ID != id {
			out = append(out, a)
		}
	}
	c.HarkAccounts = out
	if c.HarkActive == id {
		c.HarkActive = ""
		if len(out) > 0 {
			c.HarkActive = out[0].ID
		}
	}
	h.mu.Lock()
	delete(h.info, id)
	h.mu.Unlock()
	return c.save()
}

// Accounts lists the linked accounts with their last known info (no sessions).
func (h *HarkLink) Accounts() []AccountInfo {
	if h == nil {
		return nil
	}
	c := h.app.cfg
	act := h.active()
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []AccountInfo{}
	for _, a := range c.HarkAccounts {
		ai := AccountInfo{ID: a.ID, Label: a.Label, Email: a.Email, Name: a.Name, Conversation: a.Conversation,
			ConversationTitle: a.ConversationTitle, Active: act != nil && act.ID == a.ID}
		if cached := h.info[a.ID]; cached != nil {
			ai.Plan, ai.Daily, ai.Monthly, ai.Checked, ai.Error = cached.Plan, cached.Daily, cached.Monthly, cached.Checked, cached.Error
		}
		if ai.ConversationTitle == "" {
			ai.ConversationTitle = "Main chat"
		}
		out = append(out, ai)
	}
	return out
}

// Refresh reads email, plan and usage for one account (or all when id is "").
func (h *HarkLink) Refresh(ctx context.Context, id string) {
	c := h.app.cfg
	for i := range c.HarkAccounts {
		a := &c.HarkAccounts[i]
		if id != "" && a.ID != id {
			continue
		}
		ai := &AccountInfo{Checked: time.Now().Format(time.RFC3339)}
		email, name, err := h.whoami(ctx, a.Session)
		if err != nil {
			ai.Error = err.Error()
		} else {
			if email != "" && email != a.Email || name != a.Name {
				a.Email, a.Name = email, name
				_ = c.save()
			}
			if err := h.usage(ctx, a.Session, ai); err != nil {
				ai.Error = err.Error()
			}
		}
		h.mu.Lock()
		h.info[a.ID] = ai
		h.mu.Unlock()
	}
	h.app.writeStatus()
}

func (h *HarkLink) whoami(ctx context.Context, session string) (email, name string, err error) {
	data, err := h.request(ctx, session, "GET", "/auth/get-session", nil)
	if err != nil {
		return "", "", err
	}
	var p struct {
		User *struct {
			Email string `json:"email"`
			Name  string `json:"name"`
		} `json:"user"`
	}
	if json.Unmarshal(data, &p) != nil || p.User == nil {
		return "", "", errf("Hark says this session is signed out; copy a fresh cookie")
	}
	return p.User.Email, p.User.Name, nil
}

func num(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

func meter(used, limit, resets any) *UsageMeter {
	u, ok1 := num(used)
	l, ok2 := num(limit)
	if !ok1 || !ok2 || l <= 0 {
		return nil
	}
	pct := 100 - int(u/l*100)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	m := &UsageMeter{Used: u, Limit: l, RemainingPercent: pct}
	switch r := resets.(type) {
	case string:
		m.ResetsAt = r
	case float64:
		m.ResetsAt = time.UnixMilli(int64(r)).Format(time.RFC3339)
	}
	return m
}

func (h *HarkLink) usage(ctx context.Context, session string, ai *AccountInfo) error {
	data, err := h.request(ctx, session, "GET", "/billing/summary", nil)
	if err != nil {
		return err
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return errf("unexpected billing answer")
	}
	switch p := raw["plan"].(type) {
	case string:
		ai.Plan = p
	case map[string]any:
		for _, k := range []string{"name", "displayName", "id"} {
			if s, ok := p[k].(string); ok && s != "" {
				ai.Plan = s
				break
			}
		}
	}
	if m, ok := raw["meters"].(map[string]any); ok {
		if t, ok := m["harkTokens"].(map[string]any); ok {
			ai.Daily = meter(t["dailyUsed"], t["dailyLimit"], t["dailyResetsAt"])
			ai.Monthly = meter(t["poolUsed"], t["poolLimit"], t["poolResetsAt"])
		}
	}
	return nil
}

// Snapshot is the link state shown in status.json and the extension.
func (h *HarkLink) Snapshot() map[string]any {
	if h == nil {
		return nil
	}
	c := h.app.cfg
	act := h.active()
	out := map[string]any{"linked": act != nil, "enabled": h.enabled(), "accounts": len(c.HarkAccounts),
		"text": c.HarkNotifyText}
	if act != nil {
		out["account"] = act.ID
		out["email"] = act.Email
		out["conversation"] = act.Conversation
		title := act.ConversationTitle
		if title == "" {
			title = "Main chat"
		}
		out["conversation_title"] = title
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if act != nil {
		if ai := h.info[act.ID]; ai != nil {
			if ai.Daily != nil {
				out["daily_left"] = ai.Daily.RemainingPercent
			}
			if ai.Monthly != nil {
				out["monthly_left"] = ai.Monthly.RemainingPercent
			}
			if ai.Plan != "" {
				out["plan"] = ai.Plan
			}
		}
	}
	if !h.lastSent.IsZero() {
		out["last_sent"] = h.lastSent.Format(time.RFC3339)
	}
	if h.lastError != "" {
		out["error"] = h.lastError
	}
	return out
}

// ---------------------------------------------------------------- forwarding

// Kick is called on every message the user writes in VS Code.
func (h *HarkLink) Kick() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

func (h *HarkLink) Run(ctx context.Context) {
	// Account info: now, then every 5 minutes.
	go func() {
		for {
			if len(h.app.cfg.HarkAccounts) > 0 {
				h.Refresh(ctx, "")
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Minute):
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.kick:
		}
		// Debounce: people send thoughts in pieces.
		quiet := time.NewTimer(3 * time.Second)
	collect:
		for {
			select {
			case <-ctx.Done():
				return
			case <-h.kick:
				quiet.Reset(3 * time.Second)
			case <-quiet.C:
				break collect
			}
		}
		h.forward(ctx)
	}
}

func (h *HarkLink) forward(ctx context.Context) {
	b := h.app.bridge
	b.mu.Lock()
	waiting := b.waiting
	var texts []string
	var files []Attachment
	var last int64
	h.mu.Lock()
	if h.notifiedEp != b.epoch {
		// The live conversation changed without ConversationChanged (safety net):
		// everything the user wrote in it since is new.
		h.notifiedUpTo, h.notifiedEp = 0, b.epoch
	}
	from := h.notifiedUpTo
	h.mu.Unlock()
	for _, e := range b.events {
		if e.Role == "user" && e.Seq > from {
			if e.Text != "" {
				texts = append(texts, e.Text)
			}
			files = append(files, e.Files...)
			last = e.Seq
		}
	}
	b.mu.Unlock()
	if len(texts) == 0 && len(files) == 0 {
		return
	}
	h.mu.Lock()
	h.notifiedUpTo = last
	h.mu.Unlock()
	// Hark is already blocked in wait_for_reply and gets these directly.
	if waiting || !h.enabled() {
		return
	}
	acc := h.active()
	tmpl := h.app.cfg.HarkNotifyText
	if strings.TrimSpace(tmpl) == "" {
		tmpl = defaultNotifyText
	}
	joined := strings.Join(texts, "\n\n")
	if len(files) > 0 && joined == "" {
		joined = "(sent attachments)"
	}
	msg := strings.ReplaceAll(tmpl, "[MESSAGE]", joined)
	if !strings.Contains(tmpl, "[MESSAGE]") {
		msg = tmpl + "\n\n" + joined
	}
	if ide := h.ideLine(); ide != "" {
		msg += "\n\n" + ide
	}
	if g := h.guardCheck(acc); g != "" {
		msg += "\n\n" + g
	}
	cid, err := h.send(ctx, acc, msg, files...)
	h.mu.Lock()
	if err != nil {
		h.lastError = err.Error()
	} else {
		h.lastError = ""
		h.lastSent = time.Now()
	}
	h.mu.Unlock()
	if err != nil {
		log.Printf("hark link: %v", err)
		b.Add(Event{Role: "system", Kind: "warning", Text: "Couldn't send your message to Hark: " + err.Error()})
		h.app.writeStatus()
		return
	}
	// The local conversation remembers the Hark chat it talks to.
	h.app.bridge.SetLink(h.linkFor(acc, cid))
	h.app.writeStatus()
	h.watch(acc, cid, msg)
}

func (h *HarkLink) linkFor(acc *HarkAccount, cid string) ConvLink {
	title := acc.ConversationTitle
	if title == "" {
		title = "Main chat"
	}
	label := acc.Email
	if label == "" {
		label = firstNonEmpty(acc.Label, acc.Name, acc.ID)
	}
	return ConvLink{Account: acc.ID, AccountLabel: label, Conversation: cid, Title: title}
}

// FollowLinks points each account at the Hark chat a resumed local conversation used on it.
// It never changes which account is active: switching accounts stays the user's choice.
func (h *HarkLink) FollowLinks(m ConvMeta) int {
	n := 0
	for id, l := range m.Links {
		if acc := h.account(id); acc != nil && l.Conversation != "" {
			acc.Conversation, acc.ConversationTitle = l.Conversation, l.Title
			n++
		}
	}
	if n > 0 {
		_ = h.app.cfg.save()
		h.app.writeStatus()
	}
	return n
}

// ActiveLink is the live conversation's chat on the active account (empty when not linked yet).
func (h *HarkLink) ActiveLink() ConvLink {
	acc := h.active()
	if acc == nil {
		return ConvLink{}
	}
	return h.app.bridge.Meta().Links[acc.ID]
}

// ---------------------------------------------------------------- watching Hark work

type harkMsg struct {
	ID      string
	Role    string
	Text    string
	Status  string
	Job     string
	Stream  bool
	Narr    string
	Tools   []string
	Forms   []map[string]any // tool calls waiting on a form (request_secret and the like)
	Running bool
	Answers bool
	Time    int64
}

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case map[string]any:
			if s, ok := v["text"].(string); ok && s != "" {
				return s
			}
			if s, ok := v["line"].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

var runningWords = []string{"running", "pending", "in_progress", "in-progress", "started", "queued", "working", "streaming", "dispatched", "active"}

func isRunning(s string) bool {
	s = strings.ToLower(s)
	for _, w := range runningWords {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func parseHistory(data []byte) []harkMsg {
	var raw map[string]any
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	var recs []map[string]any
	switch m := raw["messages"].(type) {
	case map[string]any: // shape "records": map + log order
		seen := map[string]bool{}
		if lg, ok := raw["log"].([]any); ok {
			for _, x := range lg {
				if e, ok := x.(map[string]any); ok {
					id, _ := e["id"].(string)
					if r, ok := m[id].(map[string]any); ok && !seen[id] {
						if r["id"] == nil {
							r["id"] = id
						}
						recs = append(recs, r)
						seen[id] = true
					}
				}
			}
		}
		var rest []map[string]any
		for id, x := range m {
			if r, ok := x.(map[string]any); ok && !seen[id] {
				if r["id"] == nil {
					r["id"] = id
				}
				rest = append(rest, r)
			}
		}
		sort.Slice(rest, func(i, j int) bool {
			a, _ := num(rest[i]["timestamp"])
			b, _ := num(rest[j]["timestamp"])
			return a < b
		})
		recs = append(recs, rest...)
	case []any:
		for _, x := range m {
			if r, ok := x.(map[string]any); ok {
				recs = append(recs, r)
			}
		}
	}
	if d, ok := raw["data"].([]any); ok && len(recs) == 0 {
		for _, x := range d {
			if r, ok := x.(map[string]any); ok {
				recs = append(recs, r)
			}
		}
	}
	out := make([]harkMsg, 0, len(recs))
	for _, r := range recs {
		hm := harkMsg{ID: str(r, "id"), Role: str(r, "role"), Text: str(r, "text", "message", "content", "body"),
			Status: str(r, "status"), Job: str(r, "jobStatus")}
		hm.Stream, _ = r["isStreaming"].(bool)
		hm.Answers, _ = r["answersPerson"].(bool)
		if t, ok := num(r["timestamp"]); ok {
			hm.Time = int64(t)
		} else if t, ok := num(r["createdAt"]); ok {
			hm.Time = int64(t)
		}
		if n, ok := r["narration"].(map[string]any); ok {
			hm.Narr, _ = n["line"].(string)
		}
		if tcs, ok := r["toolCalls"].([]any); ok {
			for _, x := range tcs {
				tc, ok := x.(map[string]any)
				if !ok {
					continue
				}
				name, st := str(tc, "toolName", "name"), str(tc, "status")
				if name == "" {
					continue
				}
				if isRunning(st) {
					hm.Running = true
				}
				if st == "waiting_for_input" || tc["userInputRequest"] != nil {
					if tc["userInputResolution"] == nil || st == "waiting_for_input" {
						hm.Forms = append(hm.Forms, tc)
					}
				}
				label := toolLabel(name)
				if st != "" {
					label += " · " + st
				}
				hm.Tools = append(hm.Tools, label)
			}
		}
		if isRunning(hm.Status) || isRunning(hm.Job) || hm.Stream {
			hm.Running = true
		}
		out = append(out, hm)
	}
	return out
}

func toolLabel(name string) string {
	known := map[string]string{
		"web_search": "Searching the web", "web_fetch": "Reading a page", "browser": "Using a browser",
		"shell": "Running code", "send_message": "Writing a reply", "memory": "Checking memory",
		"read_file": "Reading a file", "write_file": "Writing a file", "edit_file": "Editing a file",
		"run_subagent": "Working with a helper", "image_search": "Finding images", "skill": "Loading a specialty",
		"wait_for_subagents": "Waiting on helpers", "deferred_tool": "Using a tool",
	}
	if l, ok := known[name]; ok {
		return l + " (" + name + ")"
	}
	return name
}

// watch mirrors what Hark does in the conversation after our message into one
// live "hark_live" card in VS Code, until Hark has been idle for a while.
func (h *HarkLink) watch(acc *HarkAccount, cid, sent string) {
	h.mu.Lock()
	if h.watchCancel != nil {
		h.watchCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	h.watchCancel = cancel
	h.mu.Unlock()
	b := h.app.bridge
	title := acc.ConversationTitle
	if title == "" {
		title = "Main chat"
	}
	tag := h.tagFor(acc)
	h.mu.Lock()
	h.lastTag = tag
	h.mu.Unlock()
	card := b.Add(Event{Role: "activity", Tool: "hark_live", Status: "running", Kind: "thinking", Account: tag,
		Text: "Sent to Hark (" + title + ") · Hark is thinking…"})
	sentAt := time.Now().Add(-10 * time.Second).UnixMilli()
	go func() {
		defer cancel()
		var lastSig string
		idle := 0
		sawHark := false
		for ctx.Err() == nil {
			sleepCtx(ctx, 3*time.Second)
			if ctx.Err() != nil {
				break
			}
			data, err := h.request(ctx, acc.Session, "GET", "/messages/history?conversationId="+url.QueryEscape(cid)+"&v=2", nil)
			if err != nil {
				continue
			}
			msgs := parseHistory(data)
			// Everything after our own message (matched by text, else by time).
			start := -1
			for i := len(msgs) - 1; i >= 0; i-- {
				if msgs[i].Role == "user" && strings.HasPrefix(strings.TrimSpace(msgs[i].Text), strings.TrimSpace(sent)) {
					start = i
					break
				}
			}
			var after []harkMsg
			for i, m := range msgs {
				if (start >= 0 && i > start) || (start < 0 && m.Time >= sentAt && m.Role != "user") {
					after = append(after, m)
				}
			}
			var steps []string
			var reply string
			running := false
			for _, m := range after {
				if m.Role == "user" {
					continue
				}
				h.noticeForms(cid, m.Forms)
				sawHark = true
				if m.Narr != "" {
					steps = append(steps, "• "+m.Narr)
				}
				for _, t := range m.Tools {
					steps = append(steps, "• "+t)
				}
				if m.Running {
					running = true
				}
				if (m.Role == "assistant" || m.Role == "hark") && m.Text != "" && len(m.Tools) == 0 {
					reply = m.Text
				}
			}
			state, kind, text := "running", "thinking", "Hark is thinking…"
			switch {
			case len(steps) > 0 && running:
				kind, text = "working", "Hark is working: "+strings.TrimPrefix(steps[len(steps)-1], "• ")
			case len(steps) > 0:
				kind, text = "working", "Hark is working…"
			}
			if reply != "" {
				text = "Hark replied in " + title
			}
			out := strings.Join(steps, "\n")
			if reply != "" {
				if out != "" {
					out += "\n\n"
				}
				out += "Reply:\n" + reply
			}
			sig := fmt.Sprint(len(after), text, out, running)
			if sig == lastSig {
				idle++
			} else {
				idle = 0
				lastSig = sig
			}
			done := sawHark && !running && idle >= 3 // ~9 s with nothing new
			if done {
				state, kind = "done", "done"
				if reply == "" {
					text = "Hark finished"
				}
			}
			st, k, tx, o := state, kind, text, out
			b.Update(card.ID, true, func(e *Event) { e.Status, e.Kind, e.Text, e.Output = st, k, tx, o })
			if done {
				go h.Refresh(context.Background(), acc.ID) // usage changed
				return
			}
		}
		b.Update(card.ID, true, func(e *Event) {
			if e.Status == "running" {
				e.Status, e.Kind = "done", "done"
				if !sawHark {
					e.Text = "Sent to Hark (" + title + ")"
				}
			}
		})
	}()
}

// ---------------------------------------------------------------- HTTP

func (h *HarkLink) request(ctx context.Context, session, method, path string, body any) ([]byte, error) {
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
	req.AddCookie(&http.Cookie{Name: "__Secure-hark.session_token", Value: session})
	c := &http.Client{Timeout: 30 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return nil, errf("Hark session expired or invalid (HTTP %d); add the account again", resp.StatusCode)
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

func (h *HarkLink) Conversations(ctx context.Context, session string) ([]harkConv, error) {
	data, err := h.request(ctx, session, "GET", "/conversations", nil)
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
		c := harkConv{ID: str(m, "id", "conversationId", "threadId"), Title: str(m, "title", "name"), Kind: str(m, "kind")}
		c.Archived, _ = m["archived"].(bool)
		if c.ID != "" && !c.Archived {
			if c.Title == "" && c.Kind != "project" {
				c.Title = "Main chat"
			}
			out = append(out, c)
		}
	}
	// Main chat first, then Projects by title.
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Kind == "project") != (out[j].Kind == "project") {
			return out[j].Kind == "project"
		}
		return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title)
	})
	return out, nil
}

func (h *HarkLink) mainConversation(ctx context.Context, session string) (string, error) {
	data, err := h.request(ctx, session, "GET", "/conversations/main?timezone="+url.QueryEscape(localZone()), nil)
	if err != nil {
		return "", err
	}
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	if s := str(m, "id", "conversationId", "threadId"); s != "" {
		return s, nil
	}
	return "", errf("could not find the main Hark conversation")
}

func (h *HarkLink) send(ctx context.Context, acc *HarkAccount, text string, files ...Attachment) (string, error) {
	if acc == nil {
		return "", errf("no Hark account linked")
	}
	cid := acc.Conversation
	if cid == "" {
		var err error
		if cid, err = h.mainConversation(ctx, acc.Session); err != nil {
			return "", err
		}
	}
	body := map[string]any{"timezone": localZone(), "conversationId": cid, "message": text,
		"idempotencyKey": newUUID()}
	var native []map[string]any
	var failed []Attachment
	for _, f := range files {
		if a, err := h.uploadAttachment(ctx, acc, cid, f); err == nil {
			native = append(native, a)
		} else {
			log.Printf("hark link: attaching %s natively failed: %v", f.Name, err)
			failed = append(failed, f)
		}
	}
	if len(native) > 0 {
		body["attachments"] = native
	}
	if len(files) > 0 {
		body["message"] = text + "\n\n" + attachmentLines(files)
		if len(failed) > 0 {
			h.app.bridge.Add(Event{Role: "system", Kind: "warning", Text: fmt.Sprintf("%d attachment(s) couldn't be uploaded to Hark; Hark can still read them from this PC.", len(failed))})
		}
	}
	_, err := h.request(ctx, acc.Session, "POST", "/messages/send?cid="+url.QueryEscape(cid), body)
	return cid, err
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

// uploadAttachment uploads one file into the Hark conversation the way the Hark
// web app does: presign, PUT to storage, finalize. It returns the entry for the
// send call's "attachments" list.
func (h *HarkLink) uploadAttachment(ctx context.Context, acc *HarkAccount, cid string, att Attachment) (map[string]any, error) {
	data, err := os.ReadFile(att.Path())
	if err != nil {
		return nil, err
	}
	raw, err := h.request(ctx, acc.Session, "POST", "/files/upload/"+url.PathEscape(cid)+"/presign",
		map[string]any{"filename": att.Name, "content_type": att.Mime, "size": len(data)})
	if err != nil {
		return nil, fmt.Errorf("presign: %w", err)
	}
	var p map[string]any
	if json.Unmarshal(raw, &p) != nil {
		return nil, errf("presign: unexpected answer")
	}
	ctype := str(p, "content_type")
	if ctype == "" {
		ctype = att.Mime
	}
	put := func(u string) error {
		req, err := http.NewRequestWithContext(ctx, "PUT", u, bytes.NewReader(data))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", ctype)
		resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return errf("upload answered HTTP %d", resp.StatusCode)
		}
		return nil
	}
	if err := put(str(p, "upload_url")); err != nil {
		fb := str(p, "fallback_upload_url")
		if fb == "" {
			return nil, err
		}
		if err2 := put(fb); err2 != nil {
			return nil, err2
		}
	}
	id := str(p, "attachment_id")
	raw, err = h.request(ctx, acc.Session, "POST", "/files/"+url.PathEscape(cid)+"/"+url.PathEscape(id)+"/finalize",
		map[string]any{"s3_key": p["s3_key"], "path": p["path"]})
	if err != nil {
		return nil, fmt.Errorf("finalize: %w", err)
	}
	var f map[string]any
	_ = json.Unmarshal(raw, &f)
	pick := func(k string, def any) any {
		if v, ok := f[k]; ok && v != nil {
			return v
		}
		if v, ok := p[k]; ok && v != nil {
			return v
		}
		return def
	}
	return map[string]any{"attachment_id": pick("attachment_id", id), "name": pick("name", att.Name),
		"media_type": pick("media_type", ctype), "size": pick("size", len(data)), "path": pick("path", ""),
		"s3_key": pick("s3_key", nil), "kind": "file"}, nil
}
