//go:build android || linux

package main

import (
	"context"
	"net"
	"os"
	"time"
)

// Termux and other Android shells have no /etc/resolv.conf, so Go's own DNS
// resolver finds no server. Fall back to public resolvers there.
func init() {
	if _, err := os.Stat("/etc/resolv.conf"); err == nil {
		return
	}
	servers := []string{"1.1.1.1:53", "8.8.8.8:53"}
	if p := os.Getenv("PREFIX"); p != "" {
		if b, err := os.ReadFile(p + "/etc/resolv.conf"); err == nil {
			if s := firstNameserver(string(b)); s != "" {
				servers = append([]string{net.JoinHostPort(s, "53")}, servers...)
			}
		}
	}
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: 4 * time.Second}
		var last error
		for _, s := range servers {
			c, err := d.DialContext(ctx, network, s)
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}}
}

func firstNameserver(conf string) string {
	for _, l := range splitLines(conf) {
		var ns string
		if n, _ := sscanNameserver(l, &ns); n == 1 {
			return ns
		}
	}
	return ""
}

func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func sscanNameserver(l string, ns *string) (int, error) {
	const k = "nameserver"
	i := 0
	for i < len(l) && (l[i] == ' ' || l[i] == '\t') {
		i++
	}
	if len(l)-i <= len(k) || l[i:i+len(k)] != k {
		return 0, nil
	}
	f := l[i+len(k):]
	j := 0
	for j < len(f) && (f[j] == ' ' || f[j] == '\t') {
		j++
	}
	e := j
	for e < len(f) && f[e] != ' ' && f[e] != '\t' && f[e] != '\r' {
		e++
	}
	if e == j {
		return 0, nil
	}
	*ns = f[j:e]
	return 1, nil
}
