package main

// The conversation shown in VS Code: Hark's messages, the user's replies, every
// command with its live output, and other tool activity. Saved as JSON lines in
// ~/.harkmcp/conversations/current.jsonl; "new conversation" archives it.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Event struct {
	Seq        int64        `json:"seq"`
	SeqUpdated int64        `json:"seq_updated,omitempty"`
	ID         string       `json:"id"`
	T          string       `json:"t"`
	Role       string       `json:"role"` // hark | user | command | activity | system | image
	Text       string       `json:"text"`
	Kind       string       `json:"kind,omitempty"`   // hark: info|question|success|warning|error
	Status     string       `json:"status,omitempty"` // command: running|done|error|timeout|declined
	ExitCode   *int         `json:"exit_code,omitempty"`
	Output     string       `json:"output,omitempty"`
	Cwd        string       `json:"cwd,omitempty"`
	Seconds    float64      `json:"seconds,omitempty"`
	Tool       string       `json:"tool,omitempty"`
	OK         *bool        `json:"ok,omitempty"`
	Media      string       `json:"media,omitempty"` // image file name under conversations/media
	Shell      string       `json:"shell,omitempty"`
	ReadByHark bool         `json:"read_by_hark,omitempty"`
	Files      []Attachment `json:"files,omitempty"`
	Account    string       `json:"account,omitempty"` // which Hark account, when more than one is linked
}

type Bridge struct {
	mu       sync.Mutex
	changed  chan struct{} // closed and replaced on every change (broadcast)
	events   []*Event
	seq      int64
	epoch    string
	readUpto int64

	// requests for the VS Code extension and their answers
	requests []map[string]any
	results  map[string]map[string]any

	extLastSeen time.Time
	extInfo     map[string]any
	waiting     bool // Hark is blocked in wait_for_reply
}

func convDir() string  { return filepath.Join(homeDir(), "conversations") }
func mediaDir() string { return filepath.Join(convDir(), "media") }
func currentPath() string {
	return filepath.Join(convDir(), "current.jsonl")
}

func now() string { return time.Now().Format(time.RFC3339) }

func NewBridge() *Bridge {
	_ = os.MkdirAll(mediaDir(), 0o700)
	b := &Bridge{changed: make(chan struct{}), epoch: randomString(6), results: map[string]map[string]any{},
		extInfo: map[string]any{}}
	if f, err := os.Open(currentPath()); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var e Event
			if json.Unmarshal(sc.Bytes(), &e) == nil {
				b.events = append(b.events, &e)
				if e.Seq > b.seq {
					b.seq = e.Seq
				}
				if e.SeqUpdated > b.seq {
					b.seq = e.SeqUpdated
				}
				if e.Role == "user" && e.ReadByHark && e.Seq > b.readUpto {
					b.readUpto = e.Seq
				}
				// a command left "running" by a crash will never finish
				if e.Role == "command" && e.Status == "running" {
					e.Status = "error"
					e.Output += "\n[harkmcp restarted before this finished]"
				}
			}
		}
		f.Close()
	}
	return b
}

// notify wakes every waiter. Caller holds mu.
func (b *Bridge) notify() {
	close(b.changed)
	b.changed = make(chan struct{})
}

func (b *Bridge) appendFile(e *Event) {
	f, err := os.OpenFile(currentPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	line, _ := json.Marshal(e)
	f.Write(append(line, '\n'))
}

func (b *Bridge) rewriteFile() {
	tmp := currentPath() + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return
	}
	w := bufio.NewWriter(f)
	for _, e := range b.events {
		line, _ := json.Marshal(e)
		w.Write(append(line, '\n'))
	}
	w.Flush()
	f.Close()
	_ = os.Rename(tmp, currentPath())
}

// Add appends an event and returns a copy of it.
func (b *Bridge) Add(e Event) Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	e.Seq = b.seq
	e.ID = randomString(9)
	e.T = now()
	ev := e
	b.events = append(b.events, &ev)
	b.appendFile(&ev)
	b.notify()
	return ev
}

// Update changes an event already shown. persist=false only tells VS Code (live output).
func (b *Bridge) Update(id string, persist bool, fn func(e *Event)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range b.events {
		if e.ID == id {
			fn(e)
			b.seq++
			e.SeqUpdated = b.seq
		}
	}
	if persist {
		b.rewriteFile()
	}
	b.notify()
}

func (b *Bridge) cursor() int64 {
	var c int64
	for _, e := range b.events {
		if e.Seq > c {
			c = e.Seq
		}
		if e.SeqUpdated > c {
			c = e.SeqUpdated
		}
	}
	return c
}

func (b *Bridge) changesSince(after int64) []Event {
	out := []Event{}
	for _, e := range b.events {
		if e.Seq > after || e.SeqUpdated > after {
			out = append(out, *e)
		}
	}
	return out
}

func (b *Bridge) all() []Event {
	out := make([]Event, 0, len(b.events))
	for _, e := range b.events {
		out = append(out, *e)
	}
	return out
}

// WaitEvents long-polls for changes after cursor in conversation epoch.
func (b *Bridge) WaitEvents(after int64, epoch string, timeout time.Duration) (evs []Event, reset bool, cur int64, ep string, waiting bool) {
	deadline := time.After(timeout)
	for {
		b.mu.Lock()
		if epoch != b.epoch {
			evs, reset = b.all(), true
		} else if ch := b.changesSince(after); len(ch) > 0 {
			evs = ch
		}
		if evs != nil {
			cur, ep, waiting = b.cursor(), b.epoch, b.waiting
			b.mu.Unlock()
			return
		}
		wake := b.changed
		b.mu.Unlock()
		select {
		case <-wake:
		case <-deadline:
			b.mu.Lock()
			defer b.mu.Unlock()
			return []Event{}, false, b.cursor(), b.epoch, b.waiting
		}
	}
}

func (b *Bridge) NewConversation() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	archived := ""
	if len(b.events) > 0 {
		archived = strings.NewReplacer(":", "-", "+", "_").Replace(b.events[0].T[:19]) + ".jsonl"
		_ = os.Rename(currentPath(), filepath.Join(convDir(), archived))
	}
	b.events, b.seq, b.readUpto, b.epoch = nil, 0, 0, randomString(6)
	b.notify()
	return archived
}

type ConvInfo struct {
	Name     string `json:"name"`
	Started  string `json:"started"`
	Preview  string `json:"preview"`
	Messages int    `json:"messages"`
}

func (b *Bridge) ListConversations() []ConvInfo {
	files, _ := filepath.Glob(filepath.Join(convDir(), "*.jsonl"))
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	out := []ConvInfo{}
	for _, p := range files {
		if filepath.Base(p) == "current.jsonl" {
			continue
		}
		evs := readConversation(p)
		ci := ConvInfo{Name: filepath.Base(p)}
		for _, e := range evs {
			if ci.Started == "" {
				ci.Started = e.T
			}
			if e.Role == "hark" || e.Role == "user" {
				ci.Messages++
				if ci.Preview == "" {
					ci.Preview = truncate(e.Text, 90)
				}
			}
		}
		out = append(out, ci)
	}
	return out
}

func readConversation(p string) []Event {
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	var out []Event
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// UnreadReplies returns the user's messages Hark has not read, marking them read.
func (b *Bridge) UnreadReplies(markRead bool) []Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.unreadLocked(markRead)
}

func (b *Bridge) unreadLocked(markRead bool) []Event {
	out := []Event{}
	for _, e := range b.events {
		if e.Role == "user" && e.Seq > b.readUpto {
			out = append(out, *e)
			if markRead {
				e.ReadByHark = true
				b.seq++
				e.SeqUpdated = b.seq
			}
		}
	}
	if markRead && len(out) > 0 {
		b.readUpto = out[len(out)-1].Seq
		b.rewriteFile()
		b.notify()
	}
	return out
}

func (b *Bridge) WaitForReply(timeout time.Duration) []Event {
	deadline := time.After(timeout)
	b.mu.Lock()
	b.waiting = true
	b.notifyStateChange()
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.waiting = false
		b.notifyStateChange()
		b.mu.Unlock()
	}()
	for {
		b.mu.Lock()
		if got := b.unreadLocked(true); len(got) > 0 {
			b.mu.Unlock()
			return got
		}
		wake := b.changed
		b.mu.Unlock()
		select {
		case <-wake:
		case <-deadline:
			return nil
		}
	}
}

// notifyStateChange bumps the cursor with no event so long-pollers see "waiting" change.
func (b *Bridge) notifyStateChange() {
	if n := len(b.events); n > 0 {
		b.seq++
		b.events[n-1].SeqUpdated = b.seq
	}
	b.notify()
}

// ---------- extension requests ----------

func (b *Bridge) ExtensionConnected() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return time.Since(b.extLastSeen) < 40*time.Second
}

func (b *Bridge) ExtInfo(key string) any {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.extInfo[key]
}

func (b *Bridge) touch() {
	b.mu.Lock()
	b.extLastSeen = time.Now()
	b.mu.Unlock()
}

// AskExtension queues a request for VS Code and blocks until it answers.
func (b *Bridge) AskExtension(kind string, payload map[string]any, timeout time.Duration) (map[string]any, error) {
	id := randomString(9)
	req := map[string]any{"id": id, "kind": kind}
	for k, v := range payload {
		req[k] = v
	}
	b.mu.Lock()
	b.requests = append(b.requests, req)
	b.notify()
	b.mu.Unlock()
	deadline := time.After(timeout)
	for {
		b.mu.Lock()
		if r, ok := b.results[id]; ok {
			delete(b.results, id)
			b.mu.Unlock()
			if msg, ok := r["error"].(string); ok && msg != "" {
				return nil, errf("VS Code: %s", msg)
			}
			return r, nil
		}
		wake := b.changed
		b.mu.Unlock()
		select {
		case <-wake:
		case <-deadline:
			b.mu.Lock()
			kept := b.requests[:0]
			for _, r := range b.requests {
				if r["id"] != id {
					kept = append(kept, r)
				}
			}
			b.requests = kept
			b.mu.Unlock()
			return nil, errf("VS Code did not answer the %s request in time", kind)
		}
	}
}

func (b *Bridge) TakeRequests(timeout time.Duration) []map[string]any {
	deadline := time.After(timeout)
	for {
		b.mu.Lock()
		b.extLastSeen = time.Now()
		if len(b.requests) > 0 {
			taken := b.requests
			b.requests = nil
			b.mu.Unlock()
			return taken
		}
		wake := b.changed
		b.mu.Unlock()
		select {
		case <-wake:
		case <-deadline:
			return []map[string]any{}
		}
	}
}

func (b *Bridge) PutResult(id string, result map[string]any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if result == nil {
		result = map[string]any{}
	}
	b.results[id] = result
	b.notify()
}
