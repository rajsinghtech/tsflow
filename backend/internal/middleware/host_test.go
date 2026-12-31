package middleware

import "testing"

func TestHostAccepted(t *testing.T) {
	extra := map[string]bool{"tsflow.example.com": true}
	for host, want := range map[string]bool{
		"":                            true,
		"localhost":                   true,
		"localhost:8080":              true,
		"app.localhost:3000":          true,
		"127.0.0.1:8080":              true,
		"100.64.0.1":                  true,
		"[::1]:8080":                  true,
		"[fd7a:115c:a1e0::1]":         true,
		"tsflow:8080":                 true,
		"tsflow.example.ts.net":       true,
		"TSFlow.Example.TS.NET.:443":  true,
		"tsflow.ns.svc.cluster.local": true,
		"tsflow.example.com:443":      true,
		"rebind.example.com":          false,
		"rebind.example.com.":         false,
		"localhost.example.com":       false,
		"notts.example.org":           false,
		"ts.net.example.com":          false,
		"sub.tsflow.example.com":      false,
		"a@b":                         false,
		".":                           false,
		"rebind.example.com:8080:1":   false,
	} {
		if got := hostAccepted(host, extra); got != want {
			t.Errorf("hostAccepted(%q) = %v, want %v", host, got, want)
		}
	}
}
