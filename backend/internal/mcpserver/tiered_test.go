package mcpserver

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

func TestWindowedToolsReportHourlyOnly(t *testing.T) {
	svc, store, _ := setupMCP(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Hour)
	for _, age := range []time.Duration{200 * time.Hour, 100 * time.Hour, 20*time.Hour + 10*time.Minute, 20 * time.Hour, 90 * time.Minute} {
		seedPair(t, store, database.DefaultTailnetID, now.Add(-age), "ada", "bob", "virtual", 10)
	}
	seedPair(t, store, database.DefaultTailnetID, now.Add(-20*time.Hour+5*time.Minute), "ada", "carol", "virtual", 10)
	if _, err := store.CompactMinutes(ctx, database.DefaultTailnetID, 6*time.Hour); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	Mount(router, Options{Enabled: true, Handlers: svc.h})
	server := httptest.NewServer(router)
	defer server.Close()
	session := connectMCP(t, server, nil)
	defer session.Close()

	type result struct {
		Start            time.Time `json:"start"`
		End              time.Time `json:"end"`
		Complete         bool      `json:"complete"`
		LookbackComplete bool      `json:"lookbackComplete"`
		Count            int       `json:"count"`
		HourlyOnly       *struct {
			Until, RequestedStart, Start, End time.Time
			Note                              string
		} `json:"hourlyOnly"`
	}
	hour := now.Add(-20 * time.Hour)
	asked := hour.Add(30 * time.Minute)
	for tool, extra := range map[string]map[string]any{
		"top_talkers": {}, "top_pairs": {}, "stats_overview": {}, "new_connections": {},
		"flows_between":   {"a": "ada", "b": "bob"},
		"device_peers":    {"device": "ada"},
		"device_timeline": {"device": "ada"},
	} {
		args := map[string]any{"start": asked.Format(time.RFC3339), "end": asked.Add(10 * time.Minute).Format(time.RFC3339)}
		for k, v := range extra {
			args[k] = v
		}
		var out result
		callTool(t, session, tool, args, &out)
		if out.HourlyOnly == nil || !out.Start.Equal(hour) || !out.End.Equal(hour.Add(time.Hour)) ||
			!out.HourlyOnly.RequestedStart.Equal(asked) || !out.Complete || !strings.Contains(out.HourlyOnly.Note, "hourly") {
			t.Errorf("%s = %+v", tool, out)
		}
		if tool == "new_connections" && (out.Count != 1 || !out.LookbackComplete) {
			t.Errorf("new_connections = %+v, want only the pair first seen in that hour", out)
		}
		if tool == "flows_between" && out.Count != 1 {
			t.Errorf("flows_between = %+v", out)
		}
	}

	// The longest window still works once widened.
	var week result
	callTool(t, session, "top_pairs", map[string]any{"start": "7d"}, &week)
	if week.HourlyOnly == nil || week.Count == 0 {
		t.Errorf("7d window = %+v", week)
	}
	var recent result
	callTool(t, session, "top_pairs", map[string]any{"start": "2h"}, &recent)
	if recent.HourlyOnly != nil {
		t.Errorf("recent window = %+v", recent)
	}
	if _, failed, _ := callToolRaw(t, session, "top_pairs", map[string]any{"start": "widened-x:" + now.Add(-169*time.Hour).Format(time.RFC3339)}); !failed {
		t.Error("forged widened window accepted")
	}
}
