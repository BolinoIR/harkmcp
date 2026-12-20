package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const instructions = `This server is the user's own computer, reached remotely through harkmcp.

The user watches a "Hark" chat in VS Code. Every command you run appears there as
it starts, updates with live output, and shows its exit code when it ends. Use
send_message to tell the user what you are doing or to ask something, then
wait_for_reply for the answer. Check get_user_messages now and then: they may have
written to you first.

Start with system_info (OS, user, home folder, whether VS Code is connected).
Prefer reading over changing. Ask in the chat before deleting files, killing
processes, or anything hard to undo.

GUI work: screenshot -> decide -> mouse_click / type_text / press_keys ->
screenshot to verify. Mouse coordinates are in the last screenshot's pixels by
default, so you can use what you see directly.

Save usage (the user's Hark budget is limited): prefer search_files and read_file
with a line range over dumping whole files or long listings; pipe noisy commands
through Select-Object -Last N (PowerShell) or tail; take screenshots only when you
must see the screen, with a small max_width; don't re-read what you already know.
Messages from the user may end with an [IDE] line (their open workspace, file and
problems) and, when their usage runs low, a [Usage guard] note: follow it first.`

// Tools that are chat traffic themselves, or too chatty, get no "activity" line in the chat.
var quietTools = map[string]bool{
	"send_message": true, "get_user_messages": true, "wait_for_reply": true, "get_conversation": true,
	"run_command": true, "run_script": true, "system_info": true, "screen_info": true, "screenshot": true,
	"vscode_state": true,
}

type permission int

const (
	permRead permission = iota
	permWrite
	permShell
	permInput
	permScreen
)

func (a *App) guard(p permission) error {
	c := a.cfg
	switch {
	case p == permWrite && c.ReadOnly:
		return &PolicyError{"harkmcp is in read-only mode on this computer"}
	case p == permShell && (c.ReadOnly || !c.AllowShell):
		return &PolicyError{"running commands is turned off on this computer"}
	case p == permInput && (c.ReadOnly || !c.AllowInputControl):
		return &PolicyError{"mouse and keyboard control is turned off on this computer"}
	case p == permScreen && !c.AllowScreenshots:
		return &PolicyError{"screenshots are turned off on this computer"}
	}
	return nil
}

func textResult(v any) *mcp.CallToolResult {
	var s string
	switch t := v.(type) {
	case string:
		s = t
	default:
		b, _ := json.MarshalIndent(v, "", "  ")
		s = string(b)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func errorResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}

// addTool registers a tool with policy checks, audit logging and chat activity.
func addTool[In any](a *App, name, desc string, perm permission, fn func(ctx context.Context, in In) (any, error)) {
	mcp.AddTool(a.server, &mcp.Tool{Name: name, Description: desc},
		func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			if err := a.guard(perm); err != nil {
				a.audit(name, in, "refused: "+err.Error())
				a.bridge.Add(Event{Role: "activity", Tool: name, OK: ptr(false), Text: describe(name, in) + " — refused: " + err.Error()})
				return errorResult(err), nil, nil
			}
			out, err := fn(ctx, in)
			if err != nil {
				a.audit(name, in, "error: "+err.Error())
				if !quietTools[name] {
					a.bridge.Add(Event{Role: "activity", Tool: name, OK: ptr(false), Text: describe(name, in) + " — " + err.Error()})
				}
				return errorResult(err), nil, nil
			}
			a.audit(name, in, "ok")
			if !quietTools[name] {
				a.bridge.Add(Event{Role: "activity", Tool: name, OK: ptr(true), Text: describe(name, in)})
			}
			if r, ok := out.(*mcp.CallToolResult); ok {
				return r, nil, nil
			}
			return textResult(out), nil, nil
		})
}

// describe turns a call into a short line for the chat ("Read file C:\x.txt").
func describe(name string, in any) string {
	var m map[string]any
	b, _ := json.Marshal(in)
	_ = json.Unmarshal(b, &m)
	verb := map[string]string{
		"list_dir": "Listed", "file_info": "Checked", "read_file": "Read", "read_file_base64": "Read",
		"write_file": "Wrote", "write_file_base64": "Wrote", "edit_file": "Edited", "make_dir": "Created folder",
		"copy_path": "Copied", "move_path": "Moved", "delete_path": "Deleted", "search_files": "Searched",
		"download_url": "Downloaded", "open_path": "Opened", "open_url": "Opened", "mouse_move": "Moved the mouse",
		"mouse_click": "Clicked", "mouse_drag": "Dragged", "mouse_scroll": "Scrolled", "type_text": "Typed",
		"press_keys": "Pressed", "list_windows": "Listed windows", "focus_window": "Focused",
		"clipboard_get": "Read the clipboard", "clipboard_set": "Set the clipboard", "list_processes": "Listed processes",
		"kill_process": "Ended process", "notify": "Showed a notification", "start_process": "Started",
		"vscode_diagnostics": "Read problems", "vscode_open_file": "Opened in VS Code", "vscode_show_diff": "Proposed changes to",
	}[name]
	if verb == "" {
		verb = strings.ReplaceAll(name, "_", " ")
	}
	subject := ""
	for _, k := range []string{"path", "source", "url", "root", "title", "command", "pid"} {
		if v, ok := m[k]; ok && fmt.Sprint(v) != "" {
			subject = fmt.Sprint(v)
			break
		}
	}
	switch name {
	case "type_text":
		subject = fmt.Sprintf("%d characters", len([]rune(fmt.Sprint(m["text"]))))
	case "clipboard_set":
		subject = ""
	case "press_keys":
		subject = fmt.Sprint(m["keys"])
	case "mouse_click", "mouse_move":
		if m["x"] != nil {
			subject = fmt.Sprintf("at %v, %v", m["x"], m["y"])
		}
	case "mouse_scroll":
		subject = fmt.Sprint(m["amount"])
	case "copy_path", "move_path":
		subject = fmt.Sprintf("%v → %v", m["source"], m["destination"])
	case "search_files":
		subject = fmt.Sprintf("%v for %v", m["root"], m["pattern"])
	}
	return strings.TrimSpace(verb + " " + truncate(subject, 160))
}

// ---------- chat tools ----------

type SendMessageIn struct {
	Text string `json:"text" jsonschema:"the message, Markdown allowed"`
	Kind string `json:"kind,omitempty" jsonschema:"info (default), question, success, warning or error"`
}
type UserMessagesIn struct {
	IncludeRead bool `json:"include_read,omitempty" jsonschema:"also return messages you already read"`
	Limit       int  `json:"limit,omitempty" jsonschema:"max messages (default 20)"`
}
type WaitReplyIn struct {
	TimeoutSeconds int `json:"timeout_seconds,omitempty" jsonschema:"how long to wait, 1 to 280 (default 50)"`
}
type ConversationIn struct {
	Limit int `json:"limit,omitempty" jsonschema:"how many recent entries (default 40)"`
}

func (a *App) addChatTools() {
	addTool(a, "send_message", "Post a message to the user's Hark chat in VS Code (saved on their computer). "+
		"Use kind=question when you need an answer, then call wait_for_reply.", permRead,
		func(ctx context.Context, in SendMessageIn) (any, error) {
			kind := in.Kind
			if kind == "" {
				kind = "info"
			}
			ev := a.bridge.Add(Event{Role: "hark", Text: in.Text, Kind: kind, Account: a.hark.AccountTag(true)})
			return map[string]any{"sent": true, "id": ev.ID, "vscode_connected": a.bridge.ExtensionConnected()}, nil
		})
	addTool(a, "get_user_messages", "Messages the user wrote to you in the VS Code Hark chat that you have not read yet.", permRead,
		func(ctx context.Context, in UserMessagesIn) (any, error) {
			limit := in.Limit
			if limit <= 0 {
				limit = 20
			}
			var msgs []Event
			if in.IncludeRead {
				a.bridge.UnreadReplies(true)
				a.bridge.mu.Lock()
				for _, e := range a.bridge.events {
					if e.Role == "user" {
						msgs = append(msgs, *e)
					}
				}
				a.bridge.mu.Unlock()
			} else {
				msgs = a.bridge.UnreadReplies(true)
			}
			if len(msgs) > limit {
				msgs = msgs[len(msgs)-limit:]
			}
			return map[string]any{"messages": userMsgs(msgs), "vscode_connected": a.bridge.ExtensionConnected()}, nil
		})
	addTool(a, "wait_for_reply", "Wait for the user to write in the VS Code Hark chat. The chat shows them you are waiting.", permRead,
		func(ctx context.Context, in WaitReplyIn) (any, error) {
			t := in.TimeoutSeconds
			if t <= 0 {
				t = 50
			}
			if t > 280 {
				t = 280
			}
			msgs := a.bridge.WaitForReply(time.Duration(t) * time.Second)
			out := userMsgs(msgs)
			return map[string]any{"replied": len(out) > 0, "messages": out}, nil
		})
	addTool(a, "get_conversation", "The saved chat so far: messages, commands with exit codes, activity. Newest last.", permRead,
		func(ctx context.Context, in ConversationIn) (any, error) {
			limit := in.Limit
			if limit <= 0 {
				limit = 40
			}
			a.bridge.mu.Lock()
			evs := a.bridge.all()
			a.bridge.mu.Unlock()
			if len(evs) > limit {
				evs = evs[len(evs)-limit:]
			}
			out := []map[string]any{}
			for _, e := range evs {
				m := map[string]any{"t": e.T, "role": e.Role, "text": truncate(e.Text, 500)}
				if e.Status != "" {
					m["status"] = e.Status
				}
				if e.ExitCode != nil {
					m["exit_code"] = *e.ExitCode
				}
				if len(e.Files) > 0 {
					m["attachments"] = attachmentInfo(e.Files)
				}
				out = append(out, m)
			}
			return map[string]any{"events": out}, nil
		})
}

// ---------- VS Code tools ----------

type VSPathIn struct {
	Path string `json:"path,omitempty" jsonschema:"a file; empty for the whole workspace"`
}
type VSOpenIn struct {
	Path   string `json:"path" jsonschema:"file to open"`
	Line   int    `json:"line,omitempty" jsonschema:"1-based line"`
	Column int    `json:"column,omitempty" jsonschema:"1-based column"`
}
type VSDiffIn struct {
	Path       string `json:"path" jsonschema:"file to change"`
	NewContent string `json:"new_content" jsonschema:"the full proposed file content"`
	Title      string `json:"title,omitempty" jsonschema:"short description of the change"`
}
type NoArgs struct{}

func (a *App) vscode(kind string, payload map[string]any, timeout time.Duration) (map[string]any, error) {
	if !a.bridge.ExtensionConnected() {
		return nil, errf("VS Code with the Hark extension is not open right now")
	}
	return a.bridge.AskExtension(kind, payload, timeout)
}

func (a *App) addVSCodeTools() {
	addTool(a, "vscode_state", "What the user has open in VS Code: workspace folders, active file, cursor, selected text, open tabs, problem counts.", permRead,
		func(ctx context.Context, in NoArgs) (any, error) {
			return a.vscode("editor_state", nil, 20*time.Second)
		})
	addTool(a, "vscode_diagnostics", "Errors and warnings VS Code shows, for one file or the whole workspace.", permRead,
		func(ctx context.Context, in VSPathIn) (any, error) {
			p := ""
			if in.Path != "" {
				var err error
				if p, err = a.path(in.Path); err != nil {
					return nil, err
				}
			}
			return a.vscode("diagnostics", map[string]any{"path": p}, 20*time.Second)
		})
	addTool(a, "vscode_open_file", "Open a file in the user's VS Code, optionally at a line.", permRead,
		func(ctx context.Context, in VSOpenIn) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			return a.vscode("open_file", map[string]any{"path": p, "line": in.Line, "column": in.Column}, 20*time.Second)
		})
	addTool(a, "vscode_show_diff", "Show the user a diff of a proposed file change in VS Code. They Accept (the file is written, "+
		"with any tweaks they made) or Reject. Returns {accepted}. Waits up to 10 minutes.", permWrite,
		func(ctx context.Context, in VSDiffIn) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			return a.vscode("show_diff", map[string]any{"path": p, "new_content": in.NewContent, "title": in.Title}, 10*time.Minute)
		})
}

// userMsgs is how the user's chat messages are handed to Hark, attachments included.
func userMsgs(msgs []Event) []map[string]any {
	out := []map[string]any{}
	for _, m := range msgs {
		x := map[string]any{"text": m.Text, "time": m.T}
		if len(m.Files) > 0 {
			x["attachments"] = attachmentInfo(m.Files)
		}
		out = append(out, x)
	}
	return out
}
