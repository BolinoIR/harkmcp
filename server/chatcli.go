package main

// harkmcp chat: the Hark chat in a terminal, for machines without VS Code
// (Termux on Android, servers over SSH). It talks to the running server through
// the same local bridge the VS Code extension uses.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	cReset = "\x1b[0m"
	cDim   = "\x1b[2m"
	cBold  = "\x1b[1m"
	cCyan  = "\x1b[36m"
	cGreen = "\x1b[32m"
	cRed   = "\x1b[31m"
	cYel   = "\x1b[33m"
)

func chatCLI(cfg *Config) {
	port := cfg.Port
	if b, err := os.ReadFile(statusPath()); err == nil {
		var st struct {
			Port int `json:"port"`
		}
		if json.Unmarshal(b, &st) == nil && st.Port > 0 {
			port = st.Port
		}
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: 40 * time.Second}
	call := func(method, path string, body any) (map[string]any, error) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, base+path, rd)
		req.Header.Set("X-Harkmcp-Bridge", cfg.BridgeKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		if resp.StatusCode >= 300 {
			return out, fmt.Errorf("%v", out["error"])
		}
		return out, nil
	}
	enableVT()
	if _, err := call("GET", "/bridge/status", nil); err != nil {
		fmt.Println(cDim + "Starting the harkmcp server in the background…" + cReset)
		if err := startBackground([]string{"run", "--background"}); err != nil {
			fatal("couldn't start harkmcp: %v", err)
		}
		ok := false
		for i := 0; i < 40 && !ok; i++ {
			time.Sleep(500 * time.Millisecond)
			_, err := call("GET", "/bridge/status", nil)
			ok = err == nil
		}
		if !ok {
			fatal("harkmcp didn't start. See %s", logPath())
		}
		fmt.Println(cDim + "Started. Run `harkmcp connect` for the URL and token to give Hark." + cReset)
	}
	fmt.Println(cBold + "Hark chat" + cReset + cDim + " · type to reply · /file <path> attaches · /help · Ctrl+C to quit" + cReset)

	printed := map[string]string{} // event id -> what was shown (status)
	show := func(e Event, history bool) {
		key := e.Status + "|" + e.Kind
		if old, ok := printed[e.ID]; ok && old == key {
			return
		}
		first := printed[e.ID] == ""
		printed[e.ID] = key
		t := ""
		if ts, err := time.Parse(time.RFC3339Nano, e.T); err == nil {
			t = ts.Local().Format("15:04")
		}
		switch e.Role {
		case "hark":
			if !first {
				return
			}
			tag := ""
			if e.Kind == "question" {
				tag = cYel + " (asking you)" + cReset
			}
			if e.Account != "" {
				tag = cDim + " [" + e.Account + "]" + cReset + tag
			}
			fmt.Printf("\n%s%sHark%s%s %s%s\n%s\n", cBold, cCyan, cReset, tag, cDim+t, cReset, e.Text)
		case "user":
			if !first || !history {
				return
			}
			to := ""
			if e.Account != "" {
				to = "→ " + e.Account + " "
			}
			fmt.Printf("\n%sYou %s%s%s\n%s\n", cBold+cGreen, cDim+to, t, cReset, e.Text)
			for _, f := range e.Files {
				fmt.Printf("%s  📎 %s%s\n", cDim, f.Name, cReset)
			}
		case "command":
			if first {
				fmt.Printf("%s$ %s%s\n", cDim, clip(e.Text, 300), cReset)
			}
			if e.Status != "" && e.Status != "running" {
				code := ""
				if e.ExitCode != nil {
					code = fmt.Sprintf(" (exit %d)", *e.ExitCode)
				}
				col := cDim
				if e.Status != "done" || (e.ExitCode != nil && *e.ExitCode != 0) {
					col = cRed
				}
				fmt.Printf("%s  └ %s%s, %.1fs%s\n", col, e.Status, code, e.Seconds, cReset)
			}
		case "activity":
			if e.Tool == "hark_live" {
				if e.Status == "running" && !history {
					fmt.Printf("%s  … %s%s\n", cDim, clip(e.Text, 160), cReset)
				}
				return
			}
			if first && !history {
				fmt.Printf("%s  · %s%s\n", cDim, clip(e.Text, 160), cReset)
			}
		case "image":
			if first {
				fmt.Printf("%s  🖼 %s%s\n", cDim, e.Text, cReset)
			}
		default:
			if !first {
				return
			}
			col := cDim
			if e.Kind == "usage_guard" || e.Kind == "warning" || e.Kind == "hark_form" {
				col = cYel
			}
			fmt.Printf("%s— %s%s\n", col, e.Text, cReset)
			if e.Kind == "usage_guard" {
				fmt.Printf("%s  Type /accounts to switch to another account when you're ready.%s\n", cDim, cReset)
			}
			if e.Kind == "hark_form" {
				fmt.Printf("%s  Your harkmcp token: run `harkmcp token` in another session and paste it into Hark's form.%s\n", cDim, cReset)
			}
		}
	}

	go func() {
		var cursor int64
		epoch := ""
		history := true
		for {
			r, err := call("GET", fmt.Sprintf("/bridge/events?after=%d&epoch=%s", cursor, epoch), nil)
			if err != nil {
				fmt.Printf("%s— lost the server, retrying… (%v)%s\n", cRed, err, cReset)
				time.Sleep(3 * time.Second)
				continue
			}
			if ep, _ := r["epoch"].(string); epoch != "" && ep != epoch {
				history = true
				printed = map[string]string{}
			}
			var evs []Event
			b, _ := json.Marshal(r["events"])
			_ = json.Unmarshal(b, &evs)
			for _, e := range evs {
				show(e, history)
			}
			history = false
			if c, ok := r["cursor"].(float64); ok {
				cursor = int64(c)
			}
			epoch, _ = r["epoch"].(string)
		}
	}()

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	var files []attachmentIn
	for in.Scan() {
		line := strings.TrimSpace(in.Text())
		switch {
		case line == "":
			continue
		case line == "/help":
			fmt.Println(cDim + "/file <path>  attach a file to your next message\n/accounts     list Hark accounts\n/use <n>      switch to account n (from /accounts)\n/handoff      ask the active account's Hark to connect and catch up on the project\n/new          start a new conversation\n/history      list conversations, /resume <n> continues one\n/quit" + cReset)
			continue
		case line == "/quit" || line == "/exit":
			return
		case strings.HasPrefix(line, "/file "):
			p := strings.TrimSpace(strings.TrimPrefix(line, "/file "))
			if abs, err := filepath.Abs(p); err == nil {
				p = abs
			}
			if st, err := os.Stat(p); err != nil || st.IsDir() {
				fmt.Println(cRed + "— no such file: " + p + cReset)
				continue
			}
			files = append(files, attachmentIn{Name: filepath.Base(p), Path: p})
			fmt.Printf("%s— attached %s (sent with your next message)%s\n", cDim, filepath.Base(p), cReset)
			continue
		case line == "/history" || strings.HasPrefix(line, "/resume "):
			r, err := call("GET", "/bridge/conversations", nil)
			if err != nil {
				fmt.Println(cRed + "— " + err.Error() + cReset)
				continue
			}
			list, _ := r["conversations"].([]any)
			if strings.HasPrefix(line, "/resume ") {
				var n int
				fmt.Sscan(strings.TrimPrefix(line, "/resume "), &n)
				if n < 1 || n > len(list) {
					fmt.Println(cRed + "— pick a number from /history" + cReset)
					continue
				}
				name, _ := list[n-1].(map[string]any)["name"].(string)
				if _, err := call("POST", "/bridge/resume", map[string]any{"name": name}); err != nil {
					fmt.Println(cRed + "— " + err.Error() + cReset)
					continue
				}
				fmt.Println(cDim + "— resumed. Earlier messages follow." + cReset)
				continue
			}
			for i, x := range list {
				c, _ := x.(map[string]any)
				link := ""
				if ls, ok := c["links"].([]any); ok {
					for _, x := range ls {
						if l, ok := x.(map[string]any); ok && l["title"] != nil && l["title"] != "" {
							link += fmt.Sprintf(" ↔ %v (%v)", l["title"], l["account_label"])
						}
					}
				}
				fmt.Printf("%2d. %v%s · %v msgs%s\n", i+1, c["preview"], cDim, c["messages"], link+cReset)
			}
			if len(list) == 0 {
				fmt.Println(cDim + "— no other conversations yet" + cReset)
			}
			continue
		case line == "/new":
			if _, err := call("POST", "/bridge/new", map[string]any{}); err != nil {
				fmt.Println(cRed + "— " + err.Error() + cReset)
			}
			continue
		case line == "/accounts" || strings.HasPrefix(line, "/use ") || line == "/handoff":
			r, err := call("GET", "/bridge/hark/accounts", nil)
			if err != nil {
				fmt.Println(cRed + "— " + err.Error() + cReset)
				continue
			}
			accs, _ := r["accounts"].([]any)
			if strings.HasPrefix(line, "/use ") {
				var n int
				fmt.Sscan(strings.TrimPrefix(line, "/use "), &n)
				if n < 1 || n > len(accs) {
					fmt.Println(cRed + "— pick a number from /accounts" + cReset)
					continue
				}
				id, _ := accs[n-1].(map[string]any)["id"].(string)
				if _, err := call("POST", "/bridge/hark/link", map[string]any{"account": id, "enabled": true}); err != nil {
					fmt.Println(cRed + "— " + err.Error() + cReset)
					continue
				}
				fmt.Println(cDim + "— switched. Type /handoff to have Hark there catch up on the project." + cReset)
				continue
			}
			if line == "/handoff" {
				if _, err := call("POST", "/bridge/hark/handoff", map[string]any{}); err != nil {
					fmt.Println(cRed + "— " + err.Error() + cReset)
				}
				continue
			}
			for i, x := range accs {
				a, _ := x.(map[string]any)
				mark := " "
				if a["active"] == true {
					mark = "●"
				}
				usage := ""
				if d, ok := a["daily"].(map[string]any); ok {
					usage = fmt.Sprintf(" · %v%% left today", d["remaining_percent"])
				}
				fmt.Printf("%s %d. %v%s%s\n", mark, i+1, firstNonEmpty(fmt.Sprint(a["email"]), fmt.Sprint(a["id"])), cDim+usage, cReset)
			}
			continue
		}
		body := map[string]any{"text": line, "files": files}
		if _, err := call("POST", "/bridge/reply", body); err != nil {
			fmt.Println(cRed + "— couldn't send: " + err.Error() + cReset)
			continue
		}
		files = nil
	}
}
