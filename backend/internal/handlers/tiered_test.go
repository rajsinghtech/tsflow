package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

func TestRoutesReportHourlyOnlyWindows(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := setupHandlerTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Hour)
	var res database.PollResults
	for at := now.Add(-24 * time.Hour); at.Before(now); at = at.Add(10 * time.Minute) {
		res.NodePairs = append(res.NodePairs, database.NodePairAggregate{Bucket: at.Unix(), SrcNodeID: "a", DstNodeID: "b", TrafficType: "virtual",
			TxBytes: 10, FlowCount: 1, Protocols: "[6]", ProtocolBytes: `{"6":10}`, Ports: "[]"})
		res.Bandwidth = append(res.Bandwidth, database.BandwidthBucket{Time: at, TxBytes: 10})
		res.TrafficStats = append(res.TrafficStats, database.TrafficStats{Bucket: at.Unix(), TCPBytes: 10, VirtualBytes: 10, TotalFlows: 1, UniquePairs: 1, TopPorts: "[]"})
	}
	res.PollEnd = now
	if err := store.UpsertNodeMetadata(ctx, database.DefaultTailnetID, []database.NodeMetadata{{NodeID: "a", Hostname: "alpha", Owner: "ada@example.com"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.CommitPollResults(ctx, database.DefaultTailnetID, res); err != nil {
		t.Fatal(err)
	}
	router := dataRouter(NewHandlers(nil, store, nil, "test"), asViewer("ada@example.com"))
	old := now.Add(-12 * time.Hour)
	oldWindow := rankWindow(old.Add(15*time.Minute), old.Add(45*time.Minute))
	newWindow := rankWindow(now.Add(-2*time.Hour+5*time.Minute), now.Add(-time.Hour))

	if _, body := serve(router, http.MethodGet, "/api/flow-logs/range"); strings.Contains(string(body), "hourlyUntil") {
		t.Fatalf("range without tiers = %s", body)
	}
	if _, body := serve(router, http.MethodGet, "/api/stats/top-pairs"+oldWindow); strings.Contains(string(body), "hourlyOnly") {
		t.Fatalf("response without tiers = %s", body)
	}
	if _, err := store.CompactMinutes(ctx, database.DefaultTailnetID, 6*time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, body := serve(router, http.MethodGet, "/api/flow-logs/range"); !strings.Contains(string(body), "hourlyUntil") {
		t.Fatalf("range = %s", body)
	}

	type meta struct {
		Start         time.Time   `json:"start"`
		End           time.Time   `json:"end"`
		BucketSeconds int64       `json:"bucketSeconds"`
		HourlyOnly    *HourlyOnly `json:"hourlyOnly"`
	}
	get := func(path string) meta {
		t.Helper()
		code, body := serve(router, http.MethodGet, path)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, code, body)
		}
		var out struct {
			meta
			Metadata meta `json:"metadata"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(path, "/api/stats/node/") {
			if out.HourlyOnly != nil {
				out.Start, out.End = out.HourlyOnly.Start, out.HourlyOnly.End
			}
			return out.meta
		}
		return out.Metadata
	}
	for _, r := range [][2]string{
		{"/api/flow-logs/aggregated", ""},
		{"/api/bandwidth", ""},
		{"/api/bandwidth", "&trafficTypes=virtual"},
		{"/api/bandwidth", "&nodeId=a"},
		{"/api/stats/overview", ""},
		{"/api/stats/overview", "&trafficTypes=virtual"},
		{"/api/stats/top-talkers", ""},
		{"/api/stats/top-pairs", ""},
		{"/api/stats/node/a", ""},
		{"/api/analytics/talkers", ""},
		{"/api/analytics/pairs", ""},
		{"/api/analytics/new-pairs", "&lookback=4h"},
		{"/api/analytics/device-timeline", "&node=a"},
		{"/api/analytics/me", ""},
	} {
		m := get(r[0] + oldWindow + r[1])
		if m.HourlyOnly == nil || !m.Start.Equal(old) || !m.End.Equal(old.Add(time.Hour)) ||
			!m.HourlyOnly.RequestedStart.Equal(old.Add(15*time.Minute)) || !strings.Contains(m.HourlyOnly.Note, "Only hourly data") {
			t.Errorf("%s%s: %+v", r[0], r[1], m)
		}
		if m.BucketSeconds != 0 && m.BucketSeconds != 3600 {
			t.Errorf("%s%s: bucketSeconds = %d", r[0], r[1], m.BucketSeconds)
		}
		if m := get(r[0] + newWindow + r[1]); m.HourlyOnly != nil {
			t.Errorf("%s%s: recent window marked hourly only", r[0], r[1])
		}
	}
	_, body := serve(router, http.MethodGet, "/api/bandwidth"+oldWindow+"&trafficTypes=virtual")
	if !strings.Contains(string(body), `"txBytes":60`) || !strings.Contains(string(body), `"seconds":3600`) {
		t.Errorf("bandwidth = %s", body)
	}
}
