package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atotto/clipboard"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/process"
)

// ---------- system_info ----------

func (a *App) addSystemTools() {
	addTool(a, "system_info", "OS, computer name, user, home folder, CPU, memory, disks, uptime, whether VS Code is connected, and what this server allows.", permRead,
		func(ctx context.Context, in NoArgs) (any, error) {
			hi, _ := host.Info()
			vm, _ := mem.VirtualMemory()
			pct, _ := cpu.Percent(300*time.Millisecond, false)
			u, _ := user.Current()
			home, _ := os.UserHomeDir()
			disks := []map[string]any{}
			if parts, err := disk.Partitions(false); err == nil {
				for _, p := range parts {
					if us, err := disk.Usage(p.Mountpoint); err == nil && us.Total > 0 {
						disks = append(disks, map[string]any{"mount": p.Mountpoint, "total_gb": round1(float64(us.Total) / 1e9),
							"free_gb": round1(float64(us.Free) / 1e9)})
					}
				}
			}
			out := map[string]any{
				"harkmcp_version": version, "os": runtime.GOOS, "arch": runtime.GOARCH,
				"home": home, "local_time": time.Now().Format(time.RFC3339),
				"vscode": map[string]any{"connected": a.bridge.ExtensionConnected(), "workspace": a.bridge.ExtInfo("workspace")},
				"disks":  disks,
				"policy": map[string]any{"read_only": a.cfg.ReadOnly, "allowed_folders": a.cfg.AllowedRoots,
					"shell": a.cfg.AllowShell, "input_control": a.cfg.AllowInputControl, "screenshots": a.cfg.AllowScreenshots},
			}
			if u != nil {
				out["user"] = u.Username
			}
			if hi != nil {
				out["hostname"] = hi.Hostname
				out["platform"] = strings.TrimSpace(hi.Platform + " " + hi.PlatformVersion)
				out["uptime_hours"] = round1(float64(hi.Uptime) / 3600)
			}
			if vm != nil {
				out["memory_gb"] = map[string]any{"total": round1(float64(vm.Total) / 1e9), "available": round1(float64(vm.Available) / 1e9)}
			}
			if len(pct) > 0 {
				out["cpu_percent"] = round1(pct[0])
				out["cpu_count"] = runtime.NumCPU()
			}
			return out, nil
		})

	// ---------- shell ----------
	addTool(a, "run_command", "Run a shell command and wait for it. PowerShell on Windows by default (shell: powershell, pwsh, cmd, bash). "+
		"cwd defaults to the home folder. The command and its live output show up in the user's VS Code Hark chat. Returns exit_code, output.", permShell,
		func(ctx context.Context, in RunCommandIn) (any, error) { return a.runCommand(ctx, in) })
	addTool(a, "run_script", "Save a multi-line script to a temp file and run it: python, powershell, cmd (batch), bash or node. "+
		"Use for anything longer than one line.", permShell,
		func(ctx context.Context, in RunScriptIn) (any, error) { return a.runScript(ctx, in) })
	addTool(a, "start_process", "Launch a program or app without waiting for it (an app, a dev server). Returns its pid.", permShell,
		func(ctx context.Context, in StartProcessIn) (any, error) {
			cwd, err := a.path(in.Cwd)
			if err != nil {
				return nil, err
			}
			cmd := shellCommand(context.Background(), in.Command, "")
			cmd.Dir = cwd
			detach(cmd)
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			pid := cmd.Process.Pid
			go cmd.Wait()
			return map[string]any{"pid": pid, "started": in.Command}, nil
		})

	// ---------- processes ----------
	addTool(a, "list_processes", "Running processes with pid, name, CPU % and memory MB, biggest first.", permRead,
		func(ctx context.Context, in ListProcIn) (any, error) {
			procs, err := process.Processes()
			if err != nil {
				return nil, err
			}
			type row struct {
				PID    int32   `json:"pid"`
				Name   string  `json:"name"`
				CPU    float64 `json:"cpu"`
				MemMB  float64 `json:"memory_mb"`
				Status string  `json:"user,omitempty"`
			}
			rows := []row{}
			for _, p := range procs {
				name, _ := p.Name()
				if in.NameContains != "" && !strings.Contains(strings.ToLower(name), strings.ToLower(in.NameContains)) {
					continue
				}
				r := row{PID: p.Pid, Name: name}
				if mi, err := p.MemoryInfo(); err == nil && mi != nil {
					r.MemMB = round1(float64(mi.RSS) / 1e6)
				}
				if c, err := p.CPUPercent(); err == nil {
					r.CPU = round1(c)
				}
				rows = append(rows, r)
			}
			sort.Slice(rows, func(i, j int) bool {
				switch in.SortBy {
				case "cpu":
					return rows[i].CPU > rows[j].CPU
				case "name":
					return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name)
				}
				return rows[i].MemMB > rows[j].MemMB
			})
			limit := in.Limit
			if limit <= 0 {
				limit = 40
			}
			total := len(rows)
			if len(rows) > limit {
				rows = rows[:limit]
			}
			return map[string]any{"count": total, "processes": rows}, nil
		})
	addTool(a, "kill_process", "End a process by pid (and its children).", permWrite,
		func(ctx context.Context, in KillIn) (any, error) {
			p, err := process.NewProcess(int32(in.PID))
			if err != nil {
				return nil, err
			}
			name, _ := p.Name()
			if err := killTree(in.PID); err != nil {
				return nil, err
			}
			return map[string]any{"ended": in.PID, "name": name}, nil
		})

	// ---------- clipboard / open / notify ----------
	addTool(a, "clipboard_get", "Read the text on the clipboard.", permRead,
		func(ctx context.Context, in NoArgs) (any, error) {
			s, err := clipboard.ReadAll()
			if err != nil {
				return nil, err
			}
			return map[string]any{"text": clip(s, a.cfg.MaxOutputChars)}, nil
		})
	addTool(a, "clipboard_set", "Put text on the clipboard.", permWrite,
		func(ctx context.Context, in TextIn) (any, error) {
			return map[string]any{"chars": len([]rune(in.Text))}, clipboard.WriteAll(in.Text)
		})
	addTool(a, "open_path", "Open a file or folder with its default app, like double-clicking it.", permWrite,
		func(ctx context.Context, in PathIn) (any, error) {
			p, err := a.path(in.Path)
			if err != nil {
				return nil, err
			}
			return map[string]any{"opened": p}, openDefault(p)
		})
	addTool(a, "open_url", "Open a web page in the default browser.", permWrite,
		func(ctx context.Context, in URLIn) (any, error) {
			return map[string]any{"opened": in.URL}, openDefault(in.URL)
		})
	addTool(a, "notify", "Show a desktop notification on the computer.", permRead,
		func(ctx context.Context, in NotifyIn) (any, error) {
			return map[string]any{"shown": true}, notify(in.Title, in.Message)
		})
}

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }

type RunCommandIn struct {
	Command        string `json:"command" jsonschema:"the command line"`
	Shell          string `json:"shell,omitempty" jsonschema:"powershell (Windows default), pwsh, cmd, bash or sh"`
	Cwd            string `json:"cwd,omitempty" jsonschema:"working folder (default: home)"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"kill it after this many seconds (default 120, max 3600)"`
	Stdin          string `json:"stdin,omitempty" jsonschema:"text to feed to the command's input"`
	ShowInTerminal bool   `json:"show_in_terminal,omitempty" jsonschema:"also mirror it into a VS Code terminal"`
}
type RunScriptIn struct {
	Code           string `json:"code" jsonschema:"the script"`
	Language       string `json:"language,omitempty" jsonschema:"python (default), powershell, cmd, bash or node"`
	Cwd            string `json:"cwd,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"default 300"`
}
type StartProcessIn struct {
	Command string `json:"command" jsonschema:"what to launch, e.g. notepad.exe C:\\notes.txt or code ."`
	Cwd     string `json:"cwd,omitempty"`
}
type ListProcIn struct {
	NameContains string `json:"name_contains,omitempty"`
	SortBy       string `json:"sort_by,omitempty" jsonschema:"memory (default), cpu or name"`
	Limit        int    `json:"limit,omitempty" jsonschema:"default 40"`
}
type KillIn struct {
	PID int `json:"pid"`
}
type TextIn struct {
	Text string `json:"text"`
}
type URLIn struct {
	URL string `json:"url"`
}
type NotifyIn struct {
	Title   string `json:"title"`
	Message string `json:"message"`
}

// ---------- running commands with live output ----------

type liveBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	n   int
}

func (l *liveBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.n++
	if l.buf.Len() > 8<<20 { // keep memory bounded on chatty commands
		b := l.buf.Bytes()
		keep := append([]byte(nil), b[len(b)-4<<20:]...)
		l.buf.Reset()
		l.buf.Write(keep)
	}
	return l.buf.Write(p)
}

func (l *liveBuffer) snapshot() (string, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return decodeOutput(l.buf.Bytes()), l.n
}

type CmdResult struct {
	ExitCode *int    `json:"exit_code"`
	Output   string  `json:"output"`
	TimedOut bool    `json:"timed_out,omitempty"`
	Seconds  float64 `json:"seconds"`
	Cwd      string  `json:"cwd"`
}

// execLogged runs cmd, streams its output into a chat event, and returns the result.
func (a *App) execLogged(ctx context.Context, display, shellName, cwd string, build func(ctx context.Context) *exec.Cmd,
	stdin string, timeout time.Duration, mirror bool) (*CmdResult, error) {
	if a.bridge.ExtensionConnected() {
		if confirm, _ := a.bridge.ExtInfo("confirm_commands").(bool); confirm {
			r, err := a.bridge.AskExtension("confirm", map[string]any{"command": display, "cwd": cwd}, 5*time.Minute)
			if err != nil || r["approved"] != true {
				a.bridge.Add(Event{Role: "command", Text: display, Cwd: cwd, Shell: shellName, Status: "declined"})
				return nil, &PolicyError{"the user declined to run this command"}
			}
		}
	}
	ev := a.bridge.Add(Event{Role: "command", Text: display, Cwd: cwd, Shell: shellName, Status: "running"})
	if mirror && a.bridge.ExtensionConnected() {
		go a.bridge.AskExtension("terminal_mirror", map[string]any{"event_id": ev.ID, "command": display, "cwd": cwd}, 5*time.Second)
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := build(context.Background())
	cmd.Dir = cwd
	hideWindow(cmd)
	var out liveBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		a.bridge.Update(ev.ID, true, func(e *Event) { e.Status = "error"; e.Output = err.Error() })
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()
	lastN := 0
	timedOut := false
	var waitErr error
loop:
	for {
		select {
		case waitErr = <-done:
			break loop
		case <-runCtx.Done():
			timedOut = ctx.Err() == nil // ctx canceled = Hark gave up; else our timeout
			_ = killTree(cmd.Process.Pid)
			waitErr = <-done
			break loop
		case <-tick.C:
			if s, n := out.snapshot(); n != lastN {
				lastN = n
				a.bridge.Update(ev.ID, false, func(e *Event) { e.Output = tail(s, 20000) })
			}
		}
	}
	secs := float64(time.Since(start).Milliseconds()) / 1000
	text, _ := out.snapshot()
	res := &CmdResult{Output: clip(leanOutput(text), a.cfg.MaxOutputChars), Seconds: secs, Cwd: cwd, TimedOut: timedOut}
	if !timedOut {
		code := 0
		if ee, ok := waitErr.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if waitErr != nil {
			code = -1
			res.Output += "\n" + waitErr.Error()
		}
		res.ExitCode = &code
	}
	a.bridge.Update(ev.ID, true, func(e *Event) {
		e.Output = tail(text, 20000)
		e.Seconds = secs
		e.ExitCode = res.ExitCode
		switch {
		case timedOut:
			e.Status = "timeout"
		case ctx.Err() != nil:
			e.Status = "error"
			e.Output += "\n[stopped: Hark stopped waiting]"
		default:
			e.Status = "done"
		}
	})
	return res, nil
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

func (a *App) runCommand(ctx context.Context, in RunCommandIn) (any, error) {
	cwd, err := a.path(in.Cwd)
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return nil, errf("folder not found: %s", cwd)
	}
	t := in.TimeoutSeconds
	if t <= 0 {
		t = 120
	}
	if t > 3600 {
		t = 3600
	}
	shell := in.Shell
	if shell == "" {
		shell = defaultShell()
	}
	return a.execLogged(ctx, in.Command, shell, cwd, func(c context.Context) *exec.Cmd {
		return shellCommand(c, in.Command, shell)
	}, in.Stdin, time.Duration(t)*time.Second, in.ShowInTerminal)
}

func (a *App) runScript(ctx context.Context, in RunScriptIn) (any, error) {
	cwd, err := a.path(in.Cwd)
	if err != nil {
		return nil, err
	}
	lang := in.Language
	if lang == "" {
		lang = "python"
	}
	ext := map[string]string{"python": ".py", "powershell": ".ps1", "cmd": ".bat", "bash": ".sh", "node": ".js"}[lang]
	if ext == "" {
		return nil, errf("unknown language %q", lang)
	}
	f, err := os.CreateTemp("", "hark-*"+ext)
	if err != nil {
		return nil, err
	}
	code := in.Code
	if lang == "powershell" {
		code = "\ufeff" + code // BOM so Windows PowerShell reads UTF-8
	}
	_, _ = io.WriteString(f, code)
	f.Close()
	defer os.Remove(f.Name())
	var argv []string
	switch lang {
	case "python":
		py := firstOnPath("python", "py", "python3")
		if py == "" {
			return nil, errf("Python is not installed on this computer")
		}
		argv = []string{py, f.Name()}
	case "powershell":
		argv = []string{powershellExe(), "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", f.Name()}
	case "cmd":
		argv = []string{"cmd.exe", "/d", "/c", f.Name()}
	case "bash":
		argv = []string{firstOnPath("bash", "sh"), f.Name()}
	case "node":
		argv = []string{firstOnPath("node"), f.Name()}
	}
	if argv[0] == "" {
		return nil, errf("%s is not installed on this computer", lang)
	}
	t := in.TimeoutSeconds
	if t <= 0 {
		t = 300
	}
	lines := strings.Split(strings.TrimSpace(in.Code), "\n")
	display := lang + " script (" + itoa(len(lines)) + " lines): " + truncate(strings.TrimSpace(lines[0]), 100)
	return a.execLogged(ctx, display, lang, cwd, func(c context.Context) *exec.Cmd {
		return exec.CommandContext(c, argv[0], argv[1:]...)
	}, "", time.Duration(t)*time.Second, false)
}

func firstOnPath(names ...string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			// The Microsoft Store "python.exe" alias only opens the Store.
			if strings.Contains(strings.ToLower(p), filepath.Join("microsoft", "windowsapps")) && strings.HasPrefix(n, "python") {
				continue
			}
			return p
		}
	}
	return ""
}

func itoa(i int) string { return strconv.Itoa(i) }
