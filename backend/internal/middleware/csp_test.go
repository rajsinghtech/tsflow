package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCSPMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(CSPMiddleware())
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, GetCSPNonce(c)) })
	get := func() (string, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		return w.Body.String(), w.Header().Get("Content-Security-Policy")
	}
	nonce, csp := get()
	if nonce == "" {
		t.Fatal("no nonce")
	}
	for _, want := range []string{"default-src 'self'", "object-src 'none'", "frame-ancestors 'none'", "script-src 'self' 'nonce-" + nonce + "'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q lacks %q", csp, want)
		}
	}
	if again, _ := get(); again == nonce {
		t.Error("nonce reused across requests")
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	if GetCSPNonce(c) != "" {
		t.Error("nonce without the middleware")
	}
}

func TestSecurityHeaders(t *testing.T) {
	r := gin.New()
	r.Use(CSPMiddleware())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Referrer-Policy") != "same-origin" {
		t.Errorf("headers = %v", w.Header())
	}
	if csp := w.Header().Get("Content-Security-Policy"); strings.Contains(csp, "https:") {
		t.Errorf("CSP allows outside sources: %q", csp)
	}
}
