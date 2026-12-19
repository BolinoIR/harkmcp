package main

// Attachments the user adds in the VS Code chat (files picked, dropped or
// pasted). Each is copied into ~/.harkmcp/conversations/media so the chat keeps
// it, shown in the user's bubble, listed in the message sent to Hark, and
// readable by Hark with the get_attachment tool (images come back as images).

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxAttachment = 50 << 20 // 50 MB each

type Attachment struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Mime  string `json:"mime,omitempty"`
	Media string `json:"media"`          // file name under conversations/media
	From  string `json:"from,omitempty"` // original path on this PC, when picked from disk
}

func (a Attachment) Path() string  { return filepath.Join(mediaDir(), a.Media) }
func (a Attachment) IsImage() bool { return strings.HasPrefix(a.Mime, "image/") }

type attachmentIn struct {
	Name string `json:"name"`
	Path string `json:"path,omitempty"` // a file on this PC
	Data string `json:"data,omitempty"` // base64 (pasted)
	Mime string `json:"mime,omitempty"`
}

func safeName(n string) string {
	n = filepath.Base(strings.ReplaceAll(n, "\\", "/"))
	n = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			return '_'
		}
		return r
	}, n)
	if n == "" || n == "." {
		n = "file"
	}
	if len(n) > 120 {
		ext := filepath.Ext(n)
		n = n[:120-len(ext)] + ext
	}
	return n
}

func mimeOf(name, given string) string {
	if given != "" {
		return given
	}
	if m := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); m != "" {
		return strings.Split(m, ";")[0]
	}
	return "application/octet-stream"
}

func saveAttachment(in attachmentIn) (Attachment, error) {
	_ = os.MkdirAll(mediaDir(), 0o700)
	name := safeName(in.Name)
	if name == "file" && in.Path != "" {
		name = safeName(in.Path)
	}
	id := randomString(8)
	att := Attachment{ID: id, Name: name, Mime: mimeOf(name, in.Mime), Media: "att-" + id + "-" + name}
	dst, err := os.OpenFile(att.Path(), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return att, err
	}
	defer dst.Close()
	var n int64
	switch {
	case in.Path != "":
		src, err := os.Open(in.Path)
		if err != nil {
			os.Remove(att.Path())
			return att, err
		}
		defer src.Close()
		if st, _ := src.Stat(); st != nil && st.IsDir() {
			os.Remove(att.Path())
			return att, errf("%s is a folder; attach files", in.Path)
		}
		n, err = io.Copy(dst, io.LimitReader(src, maxAttachment+1))
		if err != nil {
			os.Remove(att.Path())
			return att, err
		}
		att.From = in.Path
	case in.Data != "":
		data := in.Data
		if i := strings.Index(data, ";base64,"); i >= 0 && strings.HasPrefix(data, "data:") {
			if att.Mime == "application/octet-stream" || in.Mime == "" {
				att.Mime = strings.TrimPrefix(data[:i], "data:")
			}
			data = data[i+8:]
		}
		b, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			os.Remove(att.Path())
			return att, errf("bad attachment data")
		}
		w, err := dst.Write(b)
		if err != nil {
			os.Remove(att.Path())
			return att, err
		}
		n = int64(w)
	default:
		os.Remove(att.Path())
		return att, errf("attachment has no path or data")
	}
	if n > maxAttachment {
		dst.Close()
		os.Remove(att.Path())
		return att, errf("%s is larger than 50 MB", name)
	}
	att.Size = n
	return att, nil
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// attachmentLines describes attachments for Hark.
func attachmentLines(atts []Attachment) string {
	if len(atts) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Attachments (on the user's PC; read each with harkmcp get_attachment):")
	for _, a := range atts {
		fmt.Fprintf(&b, "\n- %s (%s, %s) id=%s", a.Name, a.Mime, humanSize(a.Size), a.ID)
	}
	return b.String()
}

func attachmentInfo(atts []Attachment) []map[string]any {
	out := []map[string]any{}
	for _, a := range atts {
		m := map[string]any{"id": a.ID, "name": a.Name, "mime": a.Mime, "size": a.Size, "path": a.Path()}
		if a.From != "" {
			m["original_path"] = a.From
		}
		out = append(out, m)
	}
	return out
}

func (b *Bridge) findAttachment(key string) (Attachment, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.events) - 1; i >= 0; i-- {
		for _, a := range b.events[i].Files {
			if a.ID == key || a.Name == key {
				return a, true
			}
		}
	}
	return Attachment{}, false
}

type GetAttachmentIn struct {
	ID       string `json:"id" jsonschema:"the attachment id (or file name) from the user's message"`
	MaxChars int    `json:"max_chars,omitempty" jsonschema:"for text files: how many characters to return (default 100000)"`
}

func registerAttachmentTools(a *App) {
	addTool(a, "get_attachment", "Read a file the user attached in the VS Code Hark chat. Images come back as images; text files as text; anything else as its path and size (then use read_file or run_command).", permRead,
		func(ctx context.Context, in GetAttachmentIn) (any, error) {
			att, ok := a.bridge.findAttachment(strings.TrimSpace(in.ID))
			if !ok {
				return nil, errf("no attachment %q in this conversation", in.ID)
			}
			data, err := os.ReadFile(att.Path())
			if err != nil {
				return nil, err
			}
			info := fmt.Sprintf("%s (%s, %s) saved at %s", att.Name, att.Mime, humanSize(att.Size), att.Path())
			if att.From != "" {
				info += "; original: " + att.From
			}
			if att.IsImage() && len(data) <= 15<<20 {
				return &mcp.CallToolResult{Content: []mcp.Content{
					&mcp.ImageContent{Data: data, MIMEType: att.Mime},
					&mcp.TextContent{Text: info},
				}}, nil
			}
			if utf8.Valid(data) || strings.HasPrefix(att.Mime, "text/") {
				max := in.MaxChars
				if max <= 0 {
					max = 100000
				}
				s := string(data)
				truncated := false
				if len(s) > max {
					s, truncated = s[:max], true
				}
				return map[string]any{"info": info, "text": s, "truncated": truncated}, nil
			}
			return map[string]any{"info": info, "path": att.Path(), "size": att.Size,
				"note": "binary file: use read_file with encoding base64, or run_command to inspect it"}, nil
		})
}
