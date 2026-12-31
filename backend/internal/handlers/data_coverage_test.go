package handlers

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
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

// stalledPoller starts a poller whose cursor is stuck at cursor.
func stalledPoller(t *testing.T, store database.Store, cursor time.Time) *services.Poller {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	ctx := context.Background()
	if err := store.UpdatePollState(ctx, database.DefaultTailnetID, cursor); err != nil {
		t.Fatal(err)
	}
	poller := services.NewPoller(services.NewTailscaleService(&config.Config{TailscaleAPIURL: server.URL, TailscaleTailnet: "example.com"}), store, services.DefaultPollerConfig())
	if err := poller.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(poller.Stop)
	return poller
}

func TestWindowCoverage(t *testing.T) {
	base := time.Date(2026, 5, 8, 0, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return base.Add(time.Duration(h) * time.Hour) }
	stored := &database.DataRange{Earliest: at(0), Latest: at(24), Count: 10}
	gap := services.IngestProgress{Unfilled: &services.TimeSpan{Start: at(10), End: at(20)}}
	none := services.IngestProgress{}

	for _, tc := range []struct {
		name          string
		data          *database.DataRange
		before, after services.IngestProgress
		from, to      int
		reason        string
	}{
		{"covered", stored, gap, gap, 2, 8, ""},
		{"touches gap", stored, gap, gap, 20, 22, ""},
		{"inside gap", stored, gap, gap, 12, 14, "not all been ingested"},
		{"gap filled during read", stored, gap, none, 12, 14, "not all been ingested"},
		{"gap found during read", stored, none, gap, 12, 14, "not all been ingested"},
		{"before data", stored, none, none, -48, -24, "Stored data starts"},
		{"nothing stored", &database.DataRange{}, none, none, 2, 8, "No flow data"},
	} {
		got := windowCoverage(tc.data, tc.before, tc.after, at(tc.from), at(tc.to))
		if got.Complete != (tc.reason == "") || !strings.Contains(got.IncompleteReason, tc.reason) {
			t.Errorf("%s: %+v, want reason %q", tc.name, got, tc.reason)
		}
		if tc.data.Count > 0 && (got.DataStart == nil || !got.DataStart.Equal(at(0)) || got.DataEnd == nil || !got.DataEnd.Equal(at(24))) {
			t.Errorf("%s: range %v to %v", tc.name, got.DataStart, got.DataEnd)
		}
	}
}

func TestLookbackOverUnfilledSpanIsIncomplete(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := setupHandlerTestDB(t)
	now := time.Now().UTC().Truncate(time.Minute)
	cursor := now.Add(-6 * time.Hour)
	var rows []database.NodePairAggregate
	for _, at := range []time.Time{now.Add(-48 * time.Hour), now.Add(-30 * time.Minute)} {
		rows = append(rows, database.NodePairAggregate{Bucket: at.Unix(), SrcNodeID: "a", DstNodeID: "b", TrafficType: "virtual", TxBytes: 1, FlowCount: 1, Protocols: "[6]", ProtocolBytes: `{"6":1}`, Ports: "[]"})
	}
	if err := store.UpsertNodePairAggregates(context.Background(), database.DefaultTailnetID, rows); err != nil {
		t.Fatal(err)
	}
	h := NewHandlers(nil, store, stalledPoller(t, store, cursor), "test")

	complete := func(start time.Time) bool {
		t.Helper()
		code, body := serve(dataRouter(h), http.MethodGet, "/api/analytics/new-pairs"+rankWindow(start, start.Add(time.Hour))+"&lookback=12h")
		if code != http.StatusOK {
			t.Fatalf("%d %s", code, body)
		}
		var out struct {
			Metadata newPairMetadata `json:"metadata"`
		}
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out.Metadata.LookbackComplete
	}
	if complete(now.Add(-time.Hour)) {
		t.Error("lookback over the unfilled span reported complete")
	}
	if !complete(cursor) {
		t.Error("lookback before the unfilled span reported incomplete")
	}

	status := pollerStatus(h.poller)
	if !status.Cursor.Equal(cursor) || status.Unfilled == nil || !status.Unfilled.Start.Equal(cursor) {
		t.Fatalf("tailnet status = %+v", status)
	}
	if got := h.WindowCoverage(context.Background(), h.IngestSnapshot(), database.DefaultTailnetID, now.Add(-3*time.Hour), now.Add(-2*time.Hour)); got.Complete {
		t.Fatalf("coverage inside the unfilled span = %+v", got)
	}
}

func TestSkipCacheWhileUnfilled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := setupHandlerTestDB(t)
	cursor := time.Now().UTC().Add(-6 * time.Hour).Truncate(time.Minute)
	h := NewHandlers(nil, store, stalledPoller(t, store, cursor), "test")
	cache := func(c *gin.Context) {
		c.Header("Cache-Control", "max-age=300")
		c.Next()
	}
	router := gin.New()
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }
	router.GET("/window", h.SkipCacheWhileUnfilled(cache, false), ok)
	router.GET("/lookback", h.SkipCacheWhileUnfilled(cache, true), ok)
	for _, tc := range []struct {
		path  string
		start time.Time
		want  string
	}{
		{"/window", cursor.Add(time.Hour), "no-store"},
		{"/window", cursor.Add(-3 * time.Hour), "max-age=300"},
		{"/lookback", cursor.Add(time.Hour), "no-store"},
		{"/lookback", cursor.Add(-3 * time.Hour), "max-age=300"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path+rankWindow(tc.start, tc.start.Add(time.Hour)), nil))
		if got := rec.Header().Get("Cache-Control"); got != tc.want || rec.Code != http.StatusOK {
			t.Errorf("%s at %v: %d Cache-Control %q, want %q", tc.path, tc.start, rec.Code, got, tc.want)
		}
	}
}
