package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rajsinghtech/tsflow/backend/internal/accesslog"
	"github.com/rajsinghtech/tsflow/backend/internal/audit"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// toolLine waits for the line of a tool call, which is written after the
// response.
func (b *syncBuffer) toolLine(t *testing.T, tool string) map[string]any {
	t.Helper()
	for range 200 {
		b.mu.Lock()
		raw := bytes.Clone(b.buf.Bytes())
		b.mu.Unlock()
		dec := json.NewDecoder(bytes.NewReader(raw))
		for dec.More() {
			var m map[string]any
			if err := dec.Decode(&m); err != nil {
				t.Fatal(err)
			}
			if m["mcp_tool"] == tool {
				return m
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no access log line for %s", tool)
	return nil
}

func TestAccessLogRecordsToolCalls(t *testing.T) {
	store := newStore(t)
	specs := []config.TailnetSpec{
		{ID: "alpha", Name: "Alpha", APIURL: "https://example.test", APIKey: "k", Audit: &config.AuditSource{Backend: config.AuditBackendAPI}},
	}
	reg, err := services.NewRegistry(context.Background(), specs, store, services.DefaultPollerConfig())
	if err != nil {
		t.Fatal(err)
	}
	h := handlers.NewHandlers(nil, store, nil, "test")
	h.UseRegistry(reg)
	auditStore, err := audit.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { auditStore.Close() })
	if err := auditStore.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	mgr, err := services.NewAuditManager(context.Background(), config.Audit{Retention: config.DefaultAuditRetention}, specs, reg, auditStore)
	if err != nil {
		t.Fatal(err)
	}
	h.UseAudit(mgr, handlers.NewAuditGate(true, []string{"ada@example.com"}))

	buf := &syncBuffer{}
	router := gin.New()
	router.Use(accesslog.Middleware(buf, true))
	Mount(router, Options{Enabled: true, Handlers: h, Access: config.Access{
		Enabled:         true,
		Mode:            config.AccessModeHeader,
		Grants:          config.AccessGrantsRequired,
		TrustedPrefixes: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("::1/128")},
		GroupsHeader:    "X-Tsflow-Groups",
		GroupGrants:     map[string]config.Grant{"group:eng": {Tailnets: []string{"alpha"}}},
	}})
	server := httptest.NewServer(router)
	defer server.Close()
	session := connectMCP(t, server, map[string]string{"Tailscale-User-Login": "ada@example.com", "X-Tsflow-Groups": "group:eng"})
	defer session.Close()

	var out talkersOut
	callTool(t, session, "top_talkers", map[string]any{"start": "2026-03-01T12:00:00Z", "end": "2026-03-01T13:00:00Z"}, &out)
	line := buf.toolLine(t, "top_talkers")
	for k, want := range map[string]any{"login": "ada@example.com", "tailnet": "alpha", "start": "2026-03-01T12:00:00Z", "end": "2026-03-01T13:00:00Z"} {
		if line[k] != want {
			t.Errorf("%s = %v, want %v", k, line[k], want)
		}
	}

	var found auditSearchOut
	callTool(t, session, "audit_search", nil, &found)
	line = buf.toolLine(t, "audit_search")
	if line["tailnet"] != "alpha" || line["start"] != found.Start || line["end"] != found.End {
		t.Errorf("default window not resolved: %v", line)
	}

	callToolRaw(t, session, "top_pairs", map[string]any{"tailnet": "beta", "start": "2h"})
	line = buf.toolLine(t, "top_pairs")
	if line["tailnet"] != "beta" || line["start"] != "2h" || line["mcp_failed"] != true {
		t.Errorf("failed call = %v", line)
	}

	callToolRaw(t, session, "device_peers", map[string]any{"aaa": "filler", "device": "web-1"})
	line = buf.toolLine(t, "device_peers")
	if args, _ := line["mcp_args"].(map[string]any); len(args) != 1 || args["device"] != "web-1" || line["mcp_args_omitted"] != 1.0 {
		t.Errorf("unknown argument of a failed call = %v", line)
	}

	other := connectMCP(t, server, map[string]string{"Tailscale-User-Login": "eve@example.com", "X-Tsflow-Groups": "group:eng"})
	defer other.Close()
	if _, err := other.CallTool(context.Background(), &mcp.CallToolParams{Name: "user_last_login", Arguments: map[string]any{"login": "ada@example.com"}}); err == nil {
		t.Fatal("hidden tool answered")
	}
	if line = buf.toolLine(t, "user_last_login"); line["login"] != "eve@example.com" || line["mcp_failed"] != true {
		t.Errorf("hidden tool attempt = %v", line)
	}

	// Exactly the tools that audit access adds must count as sensitive.
	open := auditToolNames(t, handlers.NewHandlers(nil, nil, nil, "test"))
	h.UseAudit(mgr, handlers.NewAuditGate(true, nil))
	for name := range auditToolNames(t, h) {
		if sensitiveTool(name) == open[name] {
			t.Errorf("sensitiveTool(%s) = %v", name, sensitiveTool(name))
		}
	}
}
