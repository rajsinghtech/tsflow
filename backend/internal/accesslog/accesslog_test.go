package accesslog

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/access"
)

func testRouter(out io.Writer, all bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gin.RecoveryWithWriter(io.Discard), Middleware(out, all))
	ok := func(c *gin.Context) {
		access.SetIdentity(c, access.Identity{Login: "ada@example.com"})
		SetTailnet(c.Request.Context(), "alpha")
		c.Status(http.StatusOK)
	}
	for _, p := range []string{"/health", "/api/health", "/", "/api/devices", "/api/policy", "/api/audit/events", "/api/audit/export", "/api/flows/export"} {
		r.GET(p, ok)
	}
	r.GET("/api/denied", func(c *gin.Context) { c.Status(http.StatusForbidden) })
	r.GET("/api/panic", func(c *gin.Context) { panic("boom") })
	r.POST("/mcp", func(c *gin.Context) {
		rec := From(c.Request.Context())
		if c.Query("none") == "" {
			rec.AddToolCall(ToolCall{Tool: "top_talkers", Tailnet: "alpha", Args: json.RawMessage(`{"limit":5}`)})
			rec.AddToolCall(ToolCall{Tool: "audit_search", Tailnet: "beta", Failed: true, Sensitive: true,
				Args: json.RawMessage(`{"query":"` + strings.Repeat("x", 3000) + `"}`)})
		}
		c.Status(http.StatusOK)
	})
	return r
}

func serve(t *testing.T, all bool, method, target string) []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	testRouter(&buf, all).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(method, target, nil))
	var lines []map[string]any
	dec := json.NewDecoder(&buf)
	for dec.More() {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, m)
	}
	return lines
}

func TestLogsCallerTailnetAndWindow(t *testing.T) {
	lines := serve(t, true, "GET", "/api/devices?start=2026-03-01T00:00:00Z&end=2026-03-01T01:00:00Z")
	if len(lines) != 1 {
		t.Fatalf("lines = %v", lines)
	}
	want := map[string]any{"msg": "access", "method": "GET", "path": "/api/devices", "route": "/api/devices",
		"status": 200.0, "login": "ada@example.com", "tailnet": "alpha",
		"start": "2026-03-01T00:00:00Z", "end": "2026-03-01T01:00:00Z",
		"query": "start=2026-03-01T00:00:00Z&end=2026-03-01T01:00:00Z"}
	for k, v := range want {
		if lines[0][k] != v {
			t.Errorf("%s = %v, want %v", k, lines[0][k], v)
		}
	}
}

func TestSkipsProbesAndPages(t *testing.T) {
	for _, p := range []string{"/health", "/api/health", "/"} {
		if lines := serve(t, true, "GET", p); len(lines) != 0 {
			t.Errorf("%s logged: %v", p, lines)
		}
	}
}

func TestSensitiveMode(t *testing.T) {
	if lines := serve(t, false, "GET", "/api/devices"); len(lines) != 0 {
		t.Errorf("devices logged: %v", lines)
	}
	for _, p := range []string{"/api/policy", "/api/audit/events", "/api/audit/export", "/api/flows/export"} {
		if lines := serve(t, false, "GET", p); len(lines) != 1 {
			t.Errorf("%s not logged", p)
		}
	}
	if lines := serve(t, false, "POST", "/mcp?none=1"); len(lines) != 0 {
		t.Errorf("handshake logged: %v", lines)
	}
	lines := serve(t, false, "POST", "/mcp")
	if len(lines) != 1 || lines[0]["mcp_tool"] != "audit_search" || lines[0]["mcp_failed"] != true {
		t.Fatalf("lines = %v", lines)
	}
	args, _ := lines[0]["mcp_args"].(map[string]any)
	if q, _ := args["query"].(string); len(q) > maxValue+3 || !strings.HasSuffix(q, "...") {
		t.Errorf("long args not clipped: %d", len(q))
	}
}

func TestOneLinePerToolCall(t *testing.T) {
	lines := serve(t, true, "POST", "/mcp")
	if len(lines) != 2 || lines[0]["mcp_tool"] != "top_talkers" || lines[0]["tailnet"] != "alpha" || lines[1]["tailnet"] != "beta" {
		t.Fatalf("lines = %v", lines)
	}
	if args, _ := lines[0]["mcp_args"].(map[string]any); args["limit"] != 5.0 {
		t.Errorf("args = %v", lines[0]["mcp_args"])
	}
	if lines := serve(t, true, "POST", "/mcp?none=1"); len(lines) != 1 {
		t.Errorf("handshake lines = %v", lines)
	}
}

func TestFailuresAreLogged(t *testing.T) {
	lines := serve(t, true, "GET", "/api/denied?tailnet=beta")
	if len(lines) != 1 || lines[0]["status"] != 403.0 || lines[0]["login"] != "" || lines[0]["tailnet"] != "beta" {
		t.Errorf("denied = %v", lines)
	}
	lines = serve(t, true, "GET", "/api/panic")
	if len(lines) != 1 || lines[0]["status"] != 500.0 {
		t.Errorf("panic = %v", lines)
	}
}
