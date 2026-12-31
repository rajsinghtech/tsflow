package handlers

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/accesslog"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
)

func TestAccessLogNamesResolvedTailnet(t *testing.T) {
	h := registryHandlers(t, newAPIStore(t), []config.TailnetSpec{
		{ID: "home", Name: "home.example.com", APIURL: "http://127.0.0.1:1", APIKey: "k"},
	})
	var buf bytes.Buffer
	r := gin.New()
	r.Use(accesslog.Middleware(&buf, true))
	r.GET("/api/poller/status", h.GetPollerStatus)
	if code, body := serve(r, http.MethodGet, "/api/poller/status"); code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	if !strings.Contains(buf.String(), `"tailnet":"home"`) {
		t.Errorf("log = %s", buf.String())
	}
}
