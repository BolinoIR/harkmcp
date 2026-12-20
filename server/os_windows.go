//go:build windows

package main

import (
	"context"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	pSetCursorPos              = user32.NewProc("SetCursorPos")
	pSendInput                 = user32.NewProc("SendInput")
	pEnumWindows               = user32.NewProc("EnumWindows")
	pGetWindowTextW            = user32.NewProc("GetWindowTextW")
	pGetWindowTextLengthW      = user32.NewProc("GetWindowTextLengthW")
	pIsWindowVisible           = user32.NewProc("IsWindowVisible")
	pIsIconic                  = user32.NewProc("IsIconic")
	pGetWindowRect             = user32.NewProc("GetWindowRect")
	pGetForegroundWindow       = user32.NewProc("GetForegroundWindow")
	pSetForegroundWindow       = user32.NewProc("SetForegroundWindow")
	pShowWindow                = user32.NewProc("ShowWindow")
	pBringWindowToTop          = user32.NewProc("BringWindowToTop")
	pGetWindowThreadProcessId  = user32.NewProc("GetWindowThreadProcessId")
	pSetProcessDpiAwarenessCtx = user32.NewProc("SetProcessDpiAwarenessContext")
	pSetProcessDPIAware        = user32.NewProc("SetProcessDPIAware")
	pGetWindowLongW            = user32.NewProc("GetWindowLongW")
	pShellExecuteW             = shell32.NewProc("ShellExecuteW")
	pSHFileOperationW          = shell32.NewProc("SHFileOperationW")
	pGetConsoleOutputCP        = kernel32.NewProc("GetOEMCP")
)

const createNoWindow = 0x08000000

func init() {
	// Real pixels everywhere, so screenshots and mouse positions line up on scaled displays.
	if pSetProcessDpiAwarenessCtx.Find() == nil {
		pSetProcessDpiAwarenessCtx.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
	} else {
		pSetProcessDPIAware.Call()
	}
}

func hideWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

// detach: a program Hark starts keeps running on its own, with its normal window.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000200 | 0x00000008} // NEW_PROCESS_GROUP | DETACHED_PROCESS
}

func powershellExe() string {
	if p, err := exec.LookPath("powershell.exe"); err == nil {
		return p
	}
	return filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
}

func defaultShell() string { return "powershell" }

func shellCommand(ctx context.Context, command, shell string) *exec.Cmd {
	switch shell {
	case "cmd":
		cmd := exec.CommandContext(ctx, "cmd.exe")
		// cmd.exe parses its own command line; pass it verbatim.
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + command + `"`}
		return cmd
	case "bash", "sh":
		return exec.CommandContext(ctx, firstOnPath("bash", "sh"), "-lc", command)
	case "pwsh":
		return exec.CommandContext(ctx, firstOnPath("pwsh"), "-NoProfile", "-NonInteractive", "-Command", command)
	default:
		prefix := "[Console]::OutputEncoding=[Text.Encoding]::UTF8;$OutputEncoding=[Text.Encoding]::UTF8;$ProgressPreference='SilentlyContinue';"
		return exec.CommandContext(ctx, powershellExe(), "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
			"-Command", prefix+command)
	}
}

func killTree(pid int) error {
	cmd := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	hideWindow(cmd)
	return cmd.Run()
}

// decodeOutput: programs that ignore UTF-8 print in the OEM code page (e.g. 437, 1256).
func decodeOutput(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	cp, _, _ := pGetConsoleOutputCP.Call()
	n, err := windows.MultiByteToWideChar(uint32(cp), 0, &b[0], int32(len(b)), nil, 0)
	if err != nil || n == 0 {
		return strings.ToValidUTF8(string(b), "?")
	}
	w := make([]uint16, n)
	windows.MultiByteToWideChar(uint32(cp), 0, &b[0], int32(len(b)), &w[0], n)
	return string(utf16.Decode(w))
}

type shFileOp struct {
	hwnd                  uintptr
	wFunc                 uint32
	pFrom                 *uint16
	pTo                   *uint16
	fFlags                uint16
	fAnyOperationsAborted int32
	hNameMappings         uintptr
	lpszProgressTitle     *uint16
}

func moveToTrash(path string) error {
	from := utf16.Encode([]rune(path + "\x00\x00"))
	op := shFileOp{wFunc: 3 /* FO_DELETE */, pFrom: &from[0],
		fFlags: 0x0040 | 0x0010 | 0x0004 | 0x0400} // ALLOWUNDO | NOCONFIRMATION | SILENT | NOERRORUI
	r, _, _ := pSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
	if r != 0 {
		return fmt.Errorf("recycle failed (code %d)", r)
	}
	return nil
}

func openDefault(target string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	file, _ := windows.UTF16PtrFromString(target)
	r, _, _ := pShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), 0, 0, 1)
	if r <= 32 {
		return fmt.Errorf("could not open %s (code %d)", target, r)
	}
	return nil
}

func notify(title, message string) error {
	ps := `Add-Type -AssemblyName System.Windows.Forms; $n = New-Object System.Windows.Forms.NotifyIcon;` +
		`$n.Icon = [System.Drawing.SystemIcons]::Information; $n.Visible = $true;` +
		`$n.ShowBalloonTip(8000, $env:HARK_T, $env:HARK_M, 'Info'); Start-Sleep 9; $n.Dispose()`
	cmd := exec.Command(powershellExe(), "-NoProfile", "-WindowStyle", "Hidden", "-Command", ps)
	cmd.Env = append(os.Environ(), "HARK_T="+title, "HARK_M="+message)
	hideWindow(cmd)
	return cmd.Start()
}

// ---------- windows ----------

type rect32 struct{ Left, Top, Right, Bottom int32 }

type winInfo struct {
	hwnd  uintptr
	Title string `json:"title"`
	PID   uint32 `json:"pid"`
	X     int32  `json:"x"`
	Y     int32  `json:"y"`
	W     int32  `json:"width"`
	H     int32  `json:"height"`
	Min   bool   `json:"minimized"`
	Front bool   `json:"focused"`
}

func enumWindows() []winInfo {
	fg, _, _ := pGetForegroundWindow.Call()
	var out []winInfo
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		if v, _, _ := pIsWindowVisible.Call(hwnd); v == 0 {
			return 1
		}
		n, _, _ := pGetWindowTextLengthW.Call(hwnd)
		if n == 0 {
			return 1
		}
		buf := make([]uint16, n+1)
		pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
		title := windows.UTF16ToString(buf)
		if title == "" || title == "Program Manager" {
			return 1
		}
		var r rect32
		pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
		var pid uint32
		pGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		ic, _, _ := pIsIconic.Call(hwnd)
		out = append(out, winInfo{hwnd: hwnd, Title: title, PID: pid, X: r.Left, Y: r.Top, W: r.Right - r.Left,
			H: r.Bottom - r.Top, Min: ic != 0, Front: hwnd == fg})
		return 1
	})
	pEnumWindows.Call(cb, 0)
	return out
}

func findWindow(part string) (winInfo, error) {
	p := strings.ToLower(part)
	for _, w := range enumWindows() {
		if strings.Contains(strings.ToLower(w.Title), p) {
			return w, nil
		}
	}
	return winInfo{}, fmt.Errorf("no open window title contains %q", part)
}

func listWindows() (any, error) { return enumWindows(), nil }

func focusWindow(part string) (string, error) {
	w, err := findWindow(part)
	if err != nil {
		return "", err
	}
	if w.Min {
		pShowWindow.Call(w.hwnd, 9) // SW_RESTORE
	}
	// Windows only lets the app that got the last input take focus; tap Alt first.
	sendKeys([]uint16{0x12}, true)
	sendKeys([]uint16{0x12}, false)
	pSetForegroundWindow.Call(w.hwnd)
	pBringWindowToTop.Call(w.hwnd)
	return w.Title, nil
}

func windowRect(part string) (image.Rectangle, string, error) {
	w, err := findWindow(part)
	if err != nil {
		return image.Rectangle{}, "", err
	}
	if w.Min {
		pShowWindow.Call(w.hwnd, 9)
		time.Sleep(300 * time.Millisecond)
		w, _ = findWindow(part)
	}
	return image.Rect(int(w.X), int(w.Y), int(w.X+w.W), int(w.Y+w.H)), w.Title, nil
}

// ---------- mouse & keyboard (SendInput) ----------

type mouseInput struct {
	dx, dy                   int32
	mouseData, flags, time32 uint32
	extra                    uintptr
}
type keybdInput struct {
	vk, scan      uint16
	flags, time32 uint32
	extra         uintptr
	_             [8]byte
}
type inputMouse struct {
	typ uint32
	_   uint32
	mi  mouseInput
}
type inputKey struct {
	typ uint32
	_   uint32
	ki  keybdInput
}

func sendMouse(flags uint32, data uint32) error {
	in := inputMouse{typ: 0, mi: mouseInput{flags: flags, mouseData: data}}
	n, _, err := pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if n != 1 {
		return fmt.Errorf("SendInput failed: %v (another app with higher privileges may have focus)", err)
	}
	return nil
}

func sendKeyRaw(vk, scan uint16, flags uint32) error {
	in := inputKey{typ: 1, ki: keybdInput{vk: vk, scan: scan, flags: flags}}
	n, _, err := pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if n != 1 {
		return fmt.Errorf("SendInput failed: %v", err)
	}
	return nil
}

var extendedKeys = map[uint16]bool{0x21: true, 0x22: true, 0x23: true, 0x24: true, 0x25: true, 0x26: true, 0x27: true,
	0x28: true, 0x2D: true, 0x2E: true, 0x5B: true, 0x5C: true, 0x5D: true, 0x6F: true, 0x90: true, 0xA3: true, 0xA5: true}

func sendKeys(vks []uint16, down bool) error {
	for _, vk := range vks {
		var flags uint32
		if !down {
			flags |= 0x0002 // KEYUP
		}
		if extendedKeys[vk] {
			flags |= 0x0001
		}
		if err := sendKeyRaw(vk, 0, flags); err != nil {
			return err
		}
	}
	return nil
}

func mouseMove(x, y int) error {
	if r, _, err := pSetCursorPos.Call(uintptr(int32(x)), uintptr(int32(y))); r == 0 {
		return fmt.Errorf("could not move the mouse: %v", err)
	}
	return nil
}

func mouseClick(button string, clicks int) error {
	down, up := uint32(0x0002), uint32(0x0004)
	switch button {
	case "right":
		down, up = 0x0008, 0x0010
	case "middle":
		down, up = 0x0020, 0x0040
	}
	for i := 0; i < clicks; i++ {
		if err := sendMouse(down, 0); err != nil {
			return err
		}
		time.Sleep(20 * time.Millisecond)
		if err := sendMouse(up, 0); err != nil {
			return err
		}
		time.Sleep(70 * time.Millisecond)
	}
	return nil
}

func mouseDrag(x1, y1, x2, y2 int) error {
	if err := mouseMove(x1, y1); err != nil {
		return err
	}
	time.Sleep(50 * time.Millisecond)
	if err := sendMouse(0x0002, 0); err != nil {
		return err
	}
	for i := 1; i <= 20; i++ {
		mouseMove(x1+(x2-x1)*i/20, y1+(y2-y1)*i/20)
		time.Sleep(15 * time.Millisecond)
	}
	return sendMouse(0x0004, 0)
}

func mouseScroll(amount int) error {
	return sendMouse(0x0800, uint32(int32(amount*120)))
}

func typeText(text string) error {
	for _, r := range text {
		if r == '\n' {
			if err := pressKeys([]string{"enter"}); err != nil {
				return err
			}
			continue
		}
		if r == '\r' {
			continue
		}
		if r == '\t' {
			if err := pressKeys([]string{"tab"}); err != nil {
				return err
			}
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			if err := sendKeyRaw(0, u, 0x0004); err != nil { // UNICODE
				return err
			}
			if err := sendKeyRaw(0, u, 0x0004|0x0002); err != nil {
				return err
			}
		}
		time.Sleep(4 * time.Millisecond)
	}
	return nil
}

var vkNames = map[string]uint16{
	"ctrl": 0x11, "control": 0x11, "shift": 0x10, "alt": 0x12, "win": 0x5B, "windows": 0x5B, "cmd": 0x5B, "super": 0x5B,
	"enter": 0x0D, "return": 0x0D, "esc": 0x1B, "escape": 0x1B, "tab": 0x09, "space": 0x20, "backspace": 0x08,
	"delete": 0x2E, "del": 0x2E, "insert": 0x2D, "home": 0x24, "end": 0x23, "pageup": 0x21, "pagedown": 0x22,
	"up": 0x26, "down": 0x28, "left": 0x25, "right": 0x27, "capslock": 0x14, "printscreen": 0x2C, "menu": 0x5D,
	"volumeup": 0xAF, "volumedown": 0xAE, "volumemute": 0xAD, "playpause": 0xB3, "nexttrack": 0xB0, "prevtrack": 0xB1,
	";": 0xBA, "=": 0xBB, ",": 0xBC, "-": 0xBD, ".": 0xBE, "/": 0xBF, "`": 0xC0, "[": 0xDB, "\\": 0xDC, "]": 0xDD, "'": 0xDE,
}

func keyCode(name string) (uint16, error) {
	k := strings.ToLower(strings.TrimSpace(name))
	if v, ok := vkNames[k]; ok {
		return v, nil
	}
	if len(k) == 1 {
		c := k[0]
		if c >= 'a' && c <= 'z' {
			return uint16(c - 'a' + 'A'), nil
		}
		if c >= '0' && c <= '9' {
			return uint16(c), nil
		}
	}
	if len(k) >= 2 && k[0] == 'f' {
		if n, err := strconv.Atoi(k[1:]); err == nil && n >= 1 && n <= 24 {
			return uint16(0x70 + n - 1), nil
		}
	}
	return 0, fmt.Errorf("unknown key %q", name)
}

func pressKeys(keys []string) error {
	var vks []uint16
	for _, k := range keys {
		vk, err := keyCode(k)
		if err != nil {
			return err
		}
		vks = append(vks, vk)
	}
	if err := sendKeys(vks, true); err != nil {
		return err
	}
	time.Sleep(30 * time.Millisecond)
	rev := make([]uint16, len(vks))
	for i, v := range vks {
		rev[len(vks)-1-i] = v
	}
	return sendKeys(rev, false)
}

// ---------- start with Windows ----------

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func setAutostart(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		err := k.DeleteValue("harkmcp")
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue("harkmcp", `"`+exe+`" run --background`)
}

func autostartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue("harkmcp")
	return err == nil
}

// startBackground relaunches this exe detached with no console window.
func startBackground(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow | 0x00000200}
	return cmd.Start()
}

// enableVT turns on ANSI colors in classic Windows consoles (cmd.exe, PowerShell's conhost).
func enableVT() {
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		h := windows.Handle(f.Fd())
		var mode uint32
		if windows.GetConsoleMode(h, &mode) == nil {
			_ = windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
		}
	}
}
