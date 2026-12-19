package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type PathIn struct {
	Path string `json:"path" jsonschema:"absolute path, or relative to the home folder; ~ and %VARS% work"`
}
type ListDirIn struct {
	Path       string `json:"path,omitempty" jsonschema:"folder (default: home)"`
	ShowHidden bool   `json:"show_hidden,omitempty"`
	Limit      int    `json:"limit,omitempty" jsonschema:"default 500"`
}
type ReadFileIn struct {
	Path   string `json:"path"`
	Offset int    `json:"offset,omitempty" jsonschema:"first line, 0-based"`
	Limit  int    `json:"limit,omitempty" jsonschema:"number of lines (default 2000)"`
}
type ReadB64In struct {
	Path     string `json:"path"`
	MaxBytes int64  `json:"max_bytes,omitempty" jsonschema:"refuse bigger files (default 10 MB)"`
}
type WriteFileIn struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Append  bool   `json:"append,omitempty" jsonschema:"add to the end instead of replacing"`
}
type WriteB64In struct {
	Path       string `json:"path"`
	Base64Data string `json:"base64_data"`
}
type EditFileIn struct {
	Path       string `json:"path"`
	OldText    string `json:"old_text" jsonschema:"exact text to find"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}
type SrcDstIn struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Overwrite   bool   `json:"overwrite,omitempty"`
}
type DeleteIn struct {
	Path      string `json:"path"`
	Recursive bool   `json:"recursive,omitempty" jsonschema:"required to delete a folder"`
	Permanent bool   `json:"permanent,omitempty" jsonschema:"skip the Recycle Bin"`
}
type SearchIn struct {
	Root       string `json:"root,omitempty" jsonschema:"folder to search (default: home)"`
	Pattern    string `json:"pattern,omitempty" jsonschema:"file name glob, e.g. *.pdf (default *)"`
	Contains   string `json:"contains,omitempty" jsonschema:"only files containing this text"`
	MaxResults int    `json:"max_results,omitempty" jsonschema:"default 200"`
	MaxDepth   int    `json:"max_depth,omitempty" jsonschema:"default 8"`
}
type DownloadIn struct {
	URL         string `json:"url"`
	Destination string `json:"destination" jsonschema:"file path to save to"`
}

func fileTime(t time.Time) string { return t.Format("2006-01-02 15:04:05") }

func (a *App) addFileTools() {
	addTool(a, "list_dir", "List a folder: name, type, size and modified time of each entry, folders first.", permRead,
		func(ctx context.Context, in ListDirIn) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			entries, err := os.ReadDir(p)
			if err != nil {
				return nil, err
			}
			sort.Slice(entries, func(i, j int) bool {
				if entries[i].IsDir() != entries[j].IsDir() {
					return entries[i].IsDir()
				}
				return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
			})
			limit := in.Limit
			if limit <= 0 {
				limit = 500
			}
			out := []map[string]any{}
			for _, e := range entries {
				if !in.ShowHidden && strings.HasPrefix(e.Name(), ".") {
					continue
				}
				m := map[string]any{"name": e.Name(), "type": "file"}
				if e.IsDir() {
					m["type"] = "dir"
				}
				if info, err := e.Info(); err == nil {
					if !e.IsDir() {
						m["size"] = info.Size()
					}
					m["modified"] = fileTime(info.ModTime())
				}
				out = append(out, m)
				if len(out) >= limit {
					break
				}
			}
			return map[string]any{"path": p, "count": len(out), "entries": out}, nil
		})
	addTool(a, "file_info", "Whether a path exists, and its type, size and modified time.", permRead,
		func(ctx context.Context, in PathIn) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			st, err := os.Stat(p)
			if err != nil {
				return map[string]any{"path": p, "exists": false}, nil
			}
			t := "file"
			if st.IsDir() {
				t = "dir"
			}
			return map[string]any{"path": p, "exists": true, "type": t, "size": st.Size(), "modified": fileTime(st.ModTime())}, nil
		})
	addTool(a, "read_file", "Read a text file by lines (offset = first line, 0-based; limit = how many).", permRead,
		func(ctx context.Context, in ReadFileIn) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			f, err := os.Open(p)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			limit := in.Limit
			if limit <= 0 {
				limit = 2000
			}
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 1<<20), 16<<20)
			var b strings.Builder
			n := 0
			for sc.Scan() {
				if n >= in.Offset && n < in.Offset+limit {
					b.WriteString(sc.Text())
					b.WriteByte('\n')
				}
				n++
			}
			return map[string]any{"path": p, "total_lines": n, "offset": in.Offset,
				"content": clip(decodeOutput([]byte(b.String())), a.cfg.MaxOutputChars), "more": in.Offset+limit < n}, nil
		})
	addTool(a, "read_file_base64", "Read any file (binary too) as base64. Use to bring a file from the computer.", permRead,
		func(ctx context.Context, in ReadB64In) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			max := in.MaxBytes
			if max <= 0 {
				max = 10 << 20
			}
			st, err := os.Stat(p)
			if err != nil {
				return nil, err
			}
			if st.Size() > max {
				return nil, errf("file is %d bytes, more than max_bytes=%d", st.Size(), max)
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil, err
			}
			return map[string]any{"path": p, "size": len(b), "base64": base64.StdEncoding.EncodeToString(b)}, nil
		})
	addTool(a, "write_file", "Create or replace a text file (append=true adds to the end). Creates missing folders.", permWrite,
		func(ctx context.Context, in WriteFileIn) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
			if in.Append {
				flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
			}
			f, err := os.OpenFile(p, flag, 0o644)
			if err != nil {
				return nil, err
			}
			_, err = f.WriteString(in.Content)
			f.Close()
			if err != nil {
				return nil, err
			}
			st, _ := os.Stat(p)
			return map[string]any{"path": p, "bytes": st.Size()}, nil
		})
	addTool(a, "write_file_base64", "Write binary data (base64) to a file. Use to put a file on the computer.", permWrite,
		func(ctx context.Context, in WriteB64In) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			data, err := base64.StdEncoding.DecodeString(in.Base64Data)
			if err != nil {
				return nil, errf("not valid base64: %v", err)
			}
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			return map[string]any{"path": p, "bytes": len(data)}, os.WriteFile(p, data, 0o644)
		})
	addTool(a, "edit_file", "Replace exact text in a file. old_text must appear once unless replace_all is set.", permWrite,
		func(ctx context.Context, in EditFileIn) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil, err
			}
			s := string(b)
			n := strings.Count(s, in.OldText)
			// Windows files often use CRLF; match them when the caller sent LF.
			if n == 0 && strings.Contains(s, "\r\n") && !strings.Contains(in.OldText, "\r\n") {
				in.OldText = strings.ReplaceAll(in.OldText, "\n", "\r\n")
				in.NewText = strings.ReplaceAll(in.NewText, "\n", "\r\n")
				n = strings.Count(s, in.OldText)
			}
			if n == 0 {
				return nil, errf("old_text was not found in %s", p)
			}
			if n > 1 && !in.ReplaceAll {
				return nil, errf("old_text appears %d times; add more context or set replace_all", n)
			}
			if in.ReplaceAll {
				s = strings.ReplaceAll(s, in.OldText, in.NewText)
			} else {
				s = strings.Replace(s, in.OldText, in.NewText, 1)
				n = 1
			}
			return map[string]any{"path": p, "replacements": n}, os.WriteFile(p, []byte(s), 0o644)
		})
	addTool(a, "make_dir", "Create a folder and any missing parents.", permWrite,
		func(ctx context.Context, in PathIn) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			return map[string]any{"path": p, "created": true}, os.MkdirAll(p, 0o755)
		})
	addTool(a, "copy_path", "Copy a file or a whole folder.", permWrite,
		func(ctx context.Context, in SrcDstIn) (any, error) {
			src, err := a.path(in.Source)
			if err != nil {
				return nil, err
			}
			dst, err := a.path(in.Destination)
			if err != nil {
				return nil, err
			}
			if _, err := os.Stat(dst); err == nil && !in.Overwrite {
				return nil, errf("%s exists; set overwrite", dst)
			}
			return map[string]any{"copied_to": dst}, copyAll(src, dst)
		})
	addTool(a, "move_path", "Move or rename a file or folder.", permWrite,
		func(ctx context.Context, in SrcDstIn) (any, error) {
			src, err := a.path(in.Source)
			if err != nil {
				return nil, err
			}
			dst, err := a.path(in.Destination)
			if err != nil {
				return nil, err
			}
			if _, err := os.Stat(dst); err == nil {
				if !in.Overwrite {
					return nil, errf("%s exists; set overwrite", dst)
				}
				_ = os.RemoveAll(dst)
			}
			if err := os.Rename(src, dst); err != nil { // across drives: copy then delete
				if err := copyAll(src, dst); err != nil {
					return nil, err
				}
				_ = os.RemoveAll(src)
			}
			return map[string]any{"moved_to": dst}, nil
		})
	addTool(a, "delete_path", "Delete a file or folder. It goes to the Recycle Bin unless permanent=true. Folders need recursive=true.", permWrite,
		func(ctx context.Context, in DeleteIn) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			st, err := os.Stat(p)
			if err != nil {
				return nil, err
			}
			if st.IsDir() && !in.Recursive {
				return nil, errf("%s is a folder; set recursive to delete it", p)
			}
			if !in.Permanent {
				if err := moveToTrash(p); err == nil {
					return map[string]any{"recycled": p}, nil
				}
			}
			return map[string]any{"deleted": p}, os.RemoveAll(p)
		})
	addTool(a, "search_files", "Find files under a folder by name glob (e.g. *.pdf), optionally containing some text. Skips node_modules, .git and AppData.", permRead,
		func(ctx context.Context, in SearchIn) (any, error) {
			root, err := a.path(in.Root)
			if err != nil {
				return nil, err
			}
			pattern := strings.ToLower(in.Pattern)
			if pattern == "" {
				pattern = "*"
			}
			max := in.MaxResults
			if max <= 0 {
				max = 200
			}
			depth := in.MaxDepth
			if depth <= 0 {
				depth = 8
			}
			skip := map[string]bool{"node_modules": true, ".git": true, "AppData": true, "$Recycle.Bin": true,
				"__pycache__": true, ".venv": true, "Windows": true}
			base := strings.Count(root, string(filepath.Separator))
			results := []string{}
			truncated := false
			deadline := time.Now().Add(50 * time.Second)
			_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if err != nil || time.Now().After(deadline) || ctx.Err() != nil {
					if d != nil && d.IsDir() {
						return fs.SkipDir
					}
					return nil
				}
				if d.IsDir() {
					if p != root && (skip[d.Name()] || strings.HasPrefix(d.Name(), ".") ||
						strings.Count(p, string(filepath.Separator))-base >= depth) {
						return fs.SkipDir
					}
					return nil
				}
				if ok, _ := filepath.Match(pattern, strings.ToLower(d.Name())); !ok {
					return nil
				}
				if in.Contains != "" {
					info, err := d.Info()
					if err != nil || info.Size() > 20<<20 {
						return nil
					}
					b, err := os.ReadFile(p)
					if err != nil || !strings.Contains(string(b), in.Contains) {
						return nil
					}
				}
				results = append(results, p)
				if len(results) >= max {
					truncated = true
					return fs.SkipAll
				}
				return nil
			})
			return map[string]any{"results": results, "truncated": truncated}, nil
		})
	addTool(a, "download_url", "Download a URL straight to a file on the computer.", permWrite,
		func(ctx context.Context, in DownloadIn) (any, error) {
			dst, err := a.path(in.Destination)
			if err != nil {
				return nil, err
			}
			req, _ := http.NewRequestWithContext(ctx, "GET", in.URL, nil)
			req.Header.Set("User-Agent", "harkmcp/"+version)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			if resp.StatusCode >= 400 {
				return nil, errf("HTTP %d", resp.StatusCode)
			}
			_ = os.MkdirAll(filepath.Dir(dst), 0o755)
			f, err := os.Create(dst)
			if err != nil {
				return nil, err
			}
			n, err := io.Copy(f, resp.Body)
			f.Close()
			return map[string]any{"path": dst, "bytes": n}, err
		})
}

func copyAll(src, dst string) error {
	st, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return copyFile(src, dst, st.Mode())
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return copyFile(p, target, info.Mode())
	})
}

func copyFile(src, dst string, mode fs.FileMode) error {
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm()|0o200)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
