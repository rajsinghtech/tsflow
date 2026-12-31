package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

func TestWindowedToolsReportCoverage(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)
	oldest, cursor := now.Add(-48*time.Hour), now.Add(-6*time.Hour)
	seedPair(t, store, database.DefaultTailnetID, oldest, "ada", "bob", "virtual", 10)
	seedPair(t, store, database.DefaultTailnetID, now.Add(-12*time.Hour), "ada", "bob", "virtual", 10)
	seedPair(t, store, database.DefaultTailnetID, now.Add(-10*time.Minute), "ada", "bob", "virtual", 10)
	if err := store.UpdatePollState(ctx, database.DefaultTailnetID, cursor); err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusBadRequest)
	}))
	defer api.Close()
	poller := services.NewPoller(services.NewTailscaleService(&config.Config{TailscaleAPIURL: api.URL, TailscaleTailnet: "example.com"}), store, services.DefaultPollerConfig())
	poller.GetDeviceCache().Update([]services.Device{
		{ID: "ada", Hostname: "ada-laptop", Addresses: []string{"100.64.0.8"}},
		{ID: "bob", Hostname: "bob-phone", Addresses: []string{"100.64.0.9"}},
	})
	if err := poller.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer poller.Stop()

	router := gin.New()
	Mount(router, Options{Enabled: true, Handlers: handlers.NewHandlers(nil, store, poller, "test")})
	server := httptest.NewServer(router)
	defer server.Close()
	session := connectMCP(t, server, nil)
	defer session.Close()

	extra := map[string]map[string]any{
		"top_talkers": {}, "top_pairs": {}, "stats_overview": {}, "new_connections": {},
		"flows_between":   {"a": "ada", "b": "bob"},
		"device_peers":    {"device": "ada"},
		"device_timeline": {"device": "ada"},
	}
	type result struct {
		handlers.DataCoverage
		LookbackComplete bool `json:"lookbackComplete"`
	}
	call := func(tool string, start time.Time) result {
		t.Helper()
		args := map[string]any{"start": start.Format(time.RFC3339), "end": start.Add(time.Hour).Format(time.RFC3339)}
		for k, v := range extra[tool] {
			args[k] = v
		}
		var out result
		callTool(t, session, tool, args, &out)
		return out
	}
	for tool := range extra {
		if got := call(tool, now.Add(-12*time.Hour)); !got.Complete || got.IncompleteReason != "" ||
			got.DataStart == nil || !got.DataStart.Equal(oldest) || got.DataEnd == nil || !got.DataEnd.Equal(now.Add(-9*time.Minute)) {
			t.Errorf("%s over stored data = %+v", tool, got)
		}
		if got := call(tool, now.Add(-4*time.Hour)); got.Complete || !strings.Contains(got.IncompleteReason, "not all been ingested") {
			t.Errorf("%s inside the unfilled span = %+v", tool, got)
		}
		if got := call(tool, now.Add(-120*time.Hour)); got.Complete || !strings.Contains(got.IncompleteReason, "Stored data starts") {
			t.Errorf("%s before stored data = %+v", tool, got)
		}
	}
	if got := call("new_connections", now.Add(-4*time.Hour)); got.LookbackComplete {
		t.Error("lookback over the unfilled span reported complete")
	}
	if got := call("new_connections", now.Add(-12*time.Hour)); !got.LookbackComplete {
		t.Error("lookback over stored data reported incomplete")
	}

	var listed listTailnetsOut
	callTool(t, session, "list_tailnets", nil, &listed)
	if st := listed.Tailnets[0].Poller; !st.Cursor.Equal(cursor) || st.Unfilled == nil || !st.Unfilled.Start.Equal(cursor) {
		t.Errorf("list_tailnets status = %+v", st)
	}

	// Every flow tool that takes a window advertises the fields.
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if strings.Contains(tool.Name, "audit") {
			continue
		}
		in, _ := json.Marshal(tool.InputSchema)
		out, _ := json.Marshal(tool.OutputSchema)
		if strings.Contains(string(in), `"start"`) && !strings.Contains(string(out), `"complete"`) {
			t.Errorf("%s takes a window but does not report complete; register it with addWindowedTool", tool.Name)
		}
	}
}
