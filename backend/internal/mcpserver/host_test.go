package mcpserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
)

// A proxy on the same host dials loopback with its public Host header.
func TestMCPForwardedHostOverLoopback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		checked bool
		want    int
	}{{false, http.StatusForbidden}, {true, http.StatusOK}} {
		router := gin.New()
		Mount(router, Options{Enabled: true, Handlers: handlers.NewHandlers(nil, nil, nil, "test"), HostChecked: tc.checked})
		server := httptest.NewServer(router)
		defer server.Close()

		body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
		req, _ := http.NewRequest(http.MethodPost, server.URL+"/mcp", strings.NewReader(body))
		req.Host = "tsflow.example.com"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("checked=%v: status = %d, want %d", tc.checked, resp.StatusCode, tc.want)
		}
	}
}
