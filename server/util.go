package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

func errf(format string, a ...any) error { return fmt.Errorf(format, a...) }

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// clip keeps the end of long output (where errors usually are) and the start.
func clip(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	head := limit / 4
	tail := limit - head
	return s[:head] + fmt.Sprintf("\n… [%d characters cut] …\n", len(s)-limit) + s[len(s)-tail:]
}

// policy enforcement for paths
type PolicyError struct{ msg string }

func (e *PolicyError) Error() string { return e.msg }

func (s *App) path(p string) (string, error) {
	if p == "" {
		p = "~"
	}
	p = os.ExpandEnv(p)
	home, _ := os.UserHomeDir()
	if p == "~" {
		p = home
	} else if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		p = filepath.Join(home, p[2:])
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(home, p)
	}
	p = filepath.Clean(p)
	if len(s.cfg.AllowedRoots) == 0 {
		return p, nil
	}
	for _, r := range s.cfg.AllowedRoots {
		r = filepath.Clean(os.ExpandEnv(r))
		rel, err := filepath.Rel(r, p)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return p, nil
		}
	}
	return "", &PolicyError{fmt.Sprintf("%s is outside the allowed folders (%s)", p, strings.Join(s.cfg.AllowedRoots, ", "))}
}

func (s *App) audit(tool string, args any, status string) {
	f, err := os.OpenFile(auditPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	a, _ := json.Marshal(args)
	line, _ := json.Marshal(map[string]any{"t": time.Now().Format(time.RFC3339), "tool": tool,
		"status": status, "args": truncate(string(a), 400)})
	f.Write(append(line, '\n'))
}

func ptr[T any](v T) *T { return &v }
