package main

import "testing"

func TestLeanOutput(t *testing.T) {
	in := "\x1b[32mok\x1b[0m\n10%\r50%\r100%\nx\nx\nx\ny"
	want := "ok\n100%\nx\n  … (same line ×3)\ny"
	if got := leanOutput(in); got != want {
		t.Fatalf("got %q", got)
	}
}
