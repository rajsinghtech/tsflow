package middleware

import (
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

// CheckHost refuses requests whose Host header names a site tsflow does not
// expect. Without it, a web page can point its own DNS name at tsflow's
// address and read the API as same-origin (DNS rebinding).
//
// Accepted are localhost and *.localhost, IP addresses, single-label names,
// *.ts.net, *.svc.cluster.local and the names in allowed. Health checks are
// exempt because they expose no data. With enabled false every request
// passes.
func CheckHost(enabled bool, allowed []string) gin.HandlerFunc {
	if !enabled {
		return func(c *gin.Context) { c.Next() }
	}
	extra := make(map[string]bool, len(allowed))
	for _, h := range allowed {
		extra[h] = true
	}
	var lastLog atomic.Int64
	return func(c *gin.Context) {
		r := c.Request
		if hostAccepted(r.Host, extra) || isProbe(r) {
			c.Next()
			return
		}
		if now, last := time.Now().Unix(), lastLog.Load(); now-last >= 60 && lastLog.CompareAndSwap(last, now) {
			log.Printf("Refused request for host %.256q. If tsflow is meant to be reached by that name, add it to TSFLOW_ALLOWED_HOSTS.", r.Host)
		}
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(http.StatusMisdirectedRequest, gin.H{
			"error": "host not allowed",
			"hint":  "Add this hostname to TSFLOW_ALLOWED_HOSTS to serve tsflow under it.",
		})
	}
}

func isProbe(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	switch r.URL.Path {
	case "/health", "/ready", "/api/health":
		return true
	}
	return false
}

func hostAccepted(hostport string, extra map[string]bool) bool {
	if hostport == "" {
		// HTTP/1.0 without Host. Browsers always send one.
		return true
	}
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	host = strings.TrimSuffix(asciiLower(host), ".")
	if host == "" || !plainHostname(host) {
		return false
	}
	if extra[host] || !strings.Contains(host, ".") {
		return true
	}
	for _, suffix := range []string{".localhost", ".ts.net", ".svc.cluster.local"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func plainHostname(host string) bool {
	for i := 0; i < len(host); i++ {
		ch := host[i]
		if !('a' <= ch && ch <= 'z' || '0' <= ch && ch <= '9' || ch == '-' || ch == '_' || ch == '.') {
			return false
		}
	}
	return true
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, ch := range b {
		if 'A' <= ch && ch <= 'Z' {
			b[i] = ch + 'a' - 'A'
		}
	}
	return string(b)
}
