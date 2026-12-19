//go:build !windows

package main

import (
	"context"
	"errors"
	"image"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf8"
)

var errUnsupported = errors.New("mouse, keyboard and window control are only built for Windows")

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
func detach(cmd *exec.Cmd)     { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func powershellExe() string    { return firstOnPath("pwsh") }
func defaultShell() string     { return "bash" }
func setAutostart(bool) error  { return errors.New("start-with-login is only built for Windows") }
func autostartEnabled() bool   { return false }
func moveToTrash(string) error { return errors.New("no recycle bin on this OS") }

func shellCommand(ctx context.Context, command, shell string) *exec.Cmd {
	switch shell {
	case "sh":
		return exec.CommandContext(ctx, "/bin/sh", "-c", command)
	case "pwsh", "powershell":
		return exec.CommandContext(ctx, firstOnPath("pwsh"), "-NoProfile", "-NonInteractive", "-Command", command)
	default:
		b := firstOnPath("bash", "sh")
		return exec.CommandContext(ctx, b, "-lc", command)
	}
}

func killTree(pid int) error {
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		return syscall.Kill(pid, syscall.SIGKILL)
	}
	return nil
}

func decodeOutput(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	return strings.ToValidUTF8(string(b), "?")
}

func openDefault(target string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	return exec.Command(opener, target).Start()
}

func notify(title, message string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("osascript", "-e", `display notification "`+message+`" with title "`+title+`"`).Run()
	}
	return exec.Command("notify-send", title, message).Run()
}

func listWindows() (any, error)                              { return nil, errUnsupported }
func focusWindow(string) (string, error)                     { return "", errUnsupported }
func windowRect(string) (image.Rectangle, string, error)     { return image.Rectangle{}, "", errUnsupported }
func mouseMove(int, int) error                               { return errUnsupported }
func mouseClick(string, int) error                           { return errUnsupported }
func mouseDrag(int, int, int, int) error                     { return errUnsupported }
func mouseScroll(int) error                                  { return errUnsupported }
func typeText(string) error                                  { return errUnsupported }
func pressKeys([]string) error                               { return errUnsupported }

func startBackground(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
