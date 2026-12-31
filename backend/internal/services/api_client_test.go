package services

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

func setVar[T any](t *testing.T, v *T, to T) {
	old := *v
	*v = to
	t.Cleanup(func() { *v = old })
}

func TestAPIClientsShareLimits(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/oauth/token") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"access_token":"t","token_type":"Bearer","expires_in":3600}`)
			return
		}
		if r.Header.Get("Authorization") == "" {
			t.Errorf("%s sent without credentials", r.URL.Path)
		}
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(strings.Repeat("x", 4*maxErrorBody)))
	}))
	defer server.Close()
	for _, cfg := range []*config.Config{
		{TailscaleAPIKey: "k"},
		{TailscaleOAuthClientID: "id", TailscaleOAuthClientSecret: "s"},
	} {
		cfg.TailscaleAPIURL, cfg.TailscaleTailnet = server.URL, "example.com"
		ts := NewTailscaleService(cfg)
		if ts.tsClient.HTTP != ts.client || ts.client.Timeout != apiBackstop {
			t.Error("clients differ")
		}
		_, err := ts.GetPolicyWithContext(context.Background())
		if err == nil || len(err.Error()) > maxErrorBody+100 {
			t.Errorf("policy error not capped")
		}
		_, err = ts.GetNetworkLogsWithContext(context.Background(), "2026-01-01T00:00:00Z", "2026-01-01T00:01:00Z")
		if err == nil || len(err.Error()) > maxErrorBody+100 {
			t.Errorf("flow log error not capped")
		}
	}
}

func TestAuditAPIHasDeadline(t *testing.T) {
	setVar(t, &auditAPITimeout, 50*time.Millisecond)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	ts := NewTailscaleService(&config.Config{TailscaleAPIURL: server.URL, TailscaleAPIKey: "k"})
	if _, err := ts.GetConfigurationAuditLogs(context.Background(), time.Now().Add(-time.Hour), time.Now()); !isTimeout(err) {
		t.Errorf("err = %v", err)
	}
}

func TestPollSplitsTimedOutChunks(t *testing.T) {
	setVar(t, &flowLogTimeout, 100*time.Millisecond)
	var mu sync.Mutex
	var covered [][2]time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, _ := time.Parse(time.RFC3339, r.URL.Query().Get("start"))
		e, _ := time.Parse(time.RFC3339, r.URL.Query().Get("end"))
		if e.Sub(s) > 6*time.Minute {
			<-r.Context().Done()
			return
		}
		mu.Lock()
		covered = append(covered, [2]time.Time{s, e})
		mu.Unlock()
		fmt.Fprint(w, `{"logs":[]}`)
	}))
	defer server.Close()
	store := newRegistryStore(t)
	ctx := context.Background()
	from := time.Now().Add(-20 * time.Minute).Truncate(time.Second)
	if err := store.UpdatePollState(ctx, database.DefaultTailnetID, from); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultPollerConfig()
	cfg.PollDelay = 0
	p := NewPoller(NewTailscaleService(&config.Config{TailscaleAPIURL: server.URL, TailscaleAPIKey: "k"}), store, cfg)
	if err := p.poll(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	next := from
	for _, c := range covered {
		if !c[0].Equal(next) {
			t.Fatalf("chunk starts %v, want %v", c[0], next)
		}
		next = c[1]
	}
	state, _ := store.GetPollState(ctx, database.DefaultTailnetID)
	if len(covered) < 4 || !state.LastPollEnd.Equal(next) {
		t.Fatalf("covered %d chunks to %v, cursor %v", len(covered), next, state.LastPollEnd)
	}
}

func TestServicesAndRecordsCached(t *testing.T) {
	var calls atomic.Int32
	var status atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch code := int(status.Load()); code {
		case 0:
		case -1:
			<-r.Context().Done()
			return
		default:
			w.WriteHeader(code)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/services") {
			fmt.Fprint(w, `{"vipServices":[{"name":"svc:web","addrs":["100.64.0.1"]}]}`)
			return
		}
		fmt.Fprint(w, `{"records":{}}`)
	}))
	defer server.Close()
	setVar(t, &namesLookupTimeout, 100*time.Millisecond)
	ts := NewTailscaleService(&config.Config{TailscaleAPIURL: server.URL, TailscaleAPIKey: "k"})
	count := func() int {
		s, _, err := ts.ServicesAndRecords(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return len(s)
	}
	for range 3 {
		if count() != 1 {
			t.Fatal("services missing")
		}
	}
	if calls.Load() != 2 {
		t.Errorf("%d upstream calls, want 2", calls.Load())
	}
	refresh := func(code int32) int {
		status.Store(code)
		ts.names.mu.Lock()
		ts.names.at = time.Now().Add(-2 * namesCacheTTL)
		ts.names.mu.Unlock()
		count()
		ts.names.mu.Lock()
		loading := ts.names.loading
		ts.names.mu.Unlock()
		if loading != nil {
			<-loading
		}
		return count()
	}
	for _, code := range []int32{-1, 500, 429} {
		if refresh(code) != 1 {
			t.Errorf("status %d dropped the cached services", code)
		}
	}
	if refresh(404) != 0 {
		t.Error("404 kept the cached services")
	}
}

func TestPollStopsSplittingWhenEverythingHangs(t *testing.T) {
	setVar(t, &splitTimeout, 30*time.Millisecond)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		<-r.Context().Done()
	}))
	defer server.Close()
	p := NewPoller(NewTailscaleService(&config.Config{TailscaleAPIURL: server.URL, TailscaleAPIKey: "k"}), newRegistryStore(t), DefaultPollerConfig())
	end := time.Now().Truncate(time.Second)
	if err := p.pollAdaptive(context.Background(), end.Add(-30*time.Minute), end); !isTimeout(err) {
		t.Fatalf("err = %v", err)
	}
	if int(calls.Load()) != maxSplitsPerPoll+1 || p.chunkSize() >= maxPollChunk {
		t.Errorf("%d calls, chunk %s", calls.Load(), p.chunkSize())
	}
}
