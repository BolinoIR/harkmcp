package main

// Usage guard, IDE context and handoff for the Hark chat link.
//
// Usage guard: when the active Hark account's remaining usage (daily or monthly)
// drops below hark_guard_percent (default 10, -1 turns it off), the next message
// forwarded to Hark carries a note asking it to write AGENTS.md and HANDOFF.md.
// The VS Code chat shows an alert with a "Switch account" button; nothing
// switches by itself. After the user picks another account, the extension
// calls /bridge/hark/handoff and that account's chat is asked to read the
// handoff files and get up to speed.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const guardNote = `[Usage guard] This Hark account has about %d%% of its %s usage left.
Before going further, write two files in the project's root folder with harkmcp write_file:
- AGENTS.md: what the project is, how it is laid out, how to build, run and test it, conventions.
- HANDOFF.md: what was asked, what is done, what is not done yet, open problems, exact next steps.
Add any other short reports a newcomer would need. Then tell the user in the VS Code chat that the handoff files are ready.`

const handoffText = `A message from HarkMCP: the user switched to this Hark account to continue a project from their PC.
First connect to their PC: add the MCP server named "harkmcp" at %s using bearer-token auth (or reconnect it if it is already registered). Ask for the token with your secure form; harkmcp's VS Code extension helps the user fill it in. Never ask for it in chat.
Then investigate the project before doing anything else: call harkmcp vscode_state to see the open workspace, then read AGENTS.md and HANDOFF.md in the project root (harkmcp read_file), and any reports they point to.
Then tell the user in the VS Code chat (harkmcp send_message) what the project is, what's done, what's left, and what you'll do next, and wait for their go-ahead.`

func (c *Config) guardPercent() int {
	if c.HarkGuardPercent == 0 {
		return 10
	}
	return c.HarkGuardPercent
}

// guardCheck returns the guard note to add to the next message, once per account and reset.
func (h *HarkLink) guardCheck(acc *HarkAccount) string {
	limit := h.app.cfg.guardPercent()
	if limit < 0 || acc == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	ai := h.info[acc.ID]
	if ai == nil {
		return ""
	}
	var m *UsageMeter
	which := ""
	for _, c := range []struct {
		m *UsageMeter
		n string
	}{{ai.Daily, "daily"}, {ai.Monthly, "monthly"}} {
		if c.m != nil && c.m.Limit > 0 && (m == nil || c.m.RemainingPercent < m.RemainingPercent) {
			m, which = c.m, c.n
		}
	}
	if m == nil || m.RemainingPercent >= limit {
		return ""
	}
	key := which + "|" + m.ResetsAt
	if h.guarded == nil {
		h.guarded = map[string]string{}
	}
	if h.guarded[acc.ID] == key {
		return ""
	}
	h.guarded[acc.ID] = key
	who := acc.Email
	if who == "" {
		who = "This account"
	}
	h.app.bridge.Add(Event{Role: "system", Kind: "usage_guard", Text: fmt.Sprintf(
		"%s has %d%% of its %s Hark usage left. Hark was asked to write AGENTS.md and HANDOFF.md. You can switch to another account when you're ready.", who, m.RemainingPercent, which)})
	return fmt.Sprintf(guardNote, m.RemainingPercent, which)
}

// Handoff asks the active account's chat to pick the project up.
func (h *HarkLink) Handoff(ctx context.Context) error {
	acc := h.active()
	if acc == nil {
		return errf("no Hark account linked")
	}
	u := h.app.publicURL()
	if u == "" {
		u = "(the URL shown in the user's VS Code Hark chat)"
	}
	text := fmt.Sprintf(handoffText, u)
	if ide := h.ideLine(); ide != "" {
		text += "\n\n" + ide
	}
	cid, err := h.send(ctx, acc, text)
	if err != nil {
		return err
	}
	h.app.bridge.Add(Event{Role: "system", Text: "Asked Hark on " + firstNonEmpty(acc.Email, "the new account") + " to read the handoff files and catch up."})
	go h.watch(acc, cid, text)
	return nil
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---------------------------------------------------------------- IDE context

// IDEContext is what the extension sends with each message: where the user is in VS Code.
type IDEContext struct {
	Workspace []string `json:"workspace_folders,omitempty"`
	File      string   `json:"active_file,omitempty"`
	Language  string   `json:"language,omitempty"`
	Line      int      `json:"line,omitempty"`
	Selection string   `json:"selection,omitempty"`
	Dirty     bool     `json:"unsaved_changes,omitempty"`
	Tabs      []string `json:"open_tabs,omitempty"`
	Errors    int      `json:"errors,omitempty"`
	Warnings  int      `json:"warnings,omitempty"`
	Problems  []string `json:"problems,omitempty"`
	Branch    string   `json:"git_branch,omitempty"`
}

func (h *HarkLink) SetIDE(raw json.RawMessage) {
	if len(raw) == 0 || string(raw) == "null" {
		return
	}
	var c IDEContext
	if json.Unmarshal(raw, &c) != nil {
		return
	}
	h.mu.Lock()
	h.ide = &c
	h.mu.Unlock()
}

// ideLine renders the IDE context compactly (a few hundred characters at most, plus any selection).
func (h *HarkLink) ideLine() string {
	if h.app.cfg.HarkNoIDEContext {
		return ""
	}
	h.mu.Lock()
	c := h.ide
	h.mu.Unlock()
	if c == nil || (c.File == "" && len(c.Workspace) == 0) {
		return ""
	}
	var b strings.Builder
	b.WriteString("[IDE]")
	if len(c.Workspace) > 0 {
		b.WriteString(" workspace: " + strings.Join(c.Workspace, ", "))
	}
	if c.Branch != "" {
		b.WriteString(" (git " + c.Branch + ")")
	}
	if c.File != "" {
		b.WriteString(" · file: " + c.File)
		if c.Line > 0 {
			fmt.Fprintf(&b, ":%d", c.Line)
		}
		if c.Dirty {
			b.WriteString(" (unsaved)")
		}
	}
	if len(c.Tabs) > 0 {
		names := make([]string, 0, len(c.Tabs))
		seen := map[string]bool{}
		for _, t := range c.Tabs {
			n := filepath.Base(t)
			if !seen[n] && t != c.File {
				seen[n] = true
				names = append(names, n)
			}
		}
		sort.Strings(names)
		if len(names) > 8 {
			names = append(names[:8], fmt.Sprintf("+%d", len(names)-8))
		}
		if len(names) > 0 {
			b.WriteString(" · tabs: " + strings.Join(names, ", "))
		}
	}
	if c.Errors+c.Warnings > 0 {
		fmt.Fprintf(&b, " · problems: %d errors, %d warnings", c.Errors, c.Warnings)
		for i, p := range c.Problems {
			if i == 5 {
				break
			}
			b.WriteString("\n  - " + clip(p, 200))
		}
	}
	if s := strings.TrimSpace(c.Selection); s != "" {
		b.WriteString("\nSelected text:\n```\n" + clip(s, 4000) + "\n```")
	}
	return b.String()
}

// ---------------------------------------------------------------- Hark's forms

// noticeForms tells the user (once per form) when Hark opens a form, such as the
// secure token form after a handoff. The form's shape is logged to
// ~/.harkmcp/hark-forms.log so filling it in automatically can be wired up.
func (h *HarkLink) noticeForms(cid string, forms []map[string]any) {
	for _, f := range forms {
		id := str(f, "dispatchId")
		if r, ok := f["userInputRequest"].(map[string]any); ok && str(r, "requestId") != "" {
			id = str(r, "requestId")
		}
		if id == "" {
			continue
		}
		h.mu.Lock()
		if h.formsSeen == nil {
			h.formsSeen = map[string]bool{}
		}
		seen := h.formsSeen[id]
		h.formsSeen[id] = true
		h.mu.Unlock()
		if seen {
			continue
		}
		name := str(f, "toolName")
		if in, ok := f["input"].(map[string]any); ok && name == "deferred_tool" && str(in, "tool") != "" {
			name = str(in, "tool")
		}
		prompt := ""
		if r, ok := f["userInputRequest"].(map[string]any); ok {
			prompt = str(r, "prompt", "title", "label")
		}
		if b, err := json.Marshal(map[string]any{"at": time.Now().Format(time.RFC3339), "conversation": cid,
			"tool": name, "status": f["status"], "input": f["input"], "userInputRequest": f["userInputRequest"]}); err == nil {
			if fh, err := os.OpenFile(filepath.Join(homeDir(), "hark-forms.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				fh.Write(append(b, '\n'))
				fh.Close()
			}
		}
		log.Printf("hark link: Hark opened a %s form in %s", name, cid)
		text := "Hark opened a form in its chat"
		if name != "" {
			text += " (" + name + ")"
		}
		if prompt != "" {
			text += ": " + clip(prompt, 200)
		}
		text += ". If it asks for the harkmcp token, copy it here and paste it into the form."
		h.app.bridge.Add(Event{Role: "system", Kind: "hark_form", Text: text})
	}
}
