package main

import (
	"regexp"
	"strings"
)

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07`)

// leanOutput trims what a command printed before it reaches Hark, to save usage:
// colour codes go, progress bars keep only their final state, and runs of
// identical lines collapse into one with a count.
func leanOutput(s string) string {
	s = ansiRE.ReplaceAllString(s, "")
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	prev, run := "", 0
	flush := func() {
		if run > 1 {
			out = append(out, "  … (same line ×"+itoa(run)+")")
		}
	}
	for _, l := range lines {
		if i := strings.LastIndex(strings.TrimRight(l, "\r"), "\r"); i >= 0 {
			l = l[i+1:]
		}
		l = strings.TrimRight(l, " \t\r")
		if l == prev && l != "" {
			run++
			continue
		}
		flush()
		out = append(out, l)
		prev, run = l, 1
	}
	flush()
	return strings.Join(out, "\n")
}
