package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

func TestFlowBackendOffSkipsFlowPolls(t *testing.T) {
	var deviceCalls, flowCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/logging/network") {
			flowCalls.Add(1)
			_, _ = w.Write([]byte(`{"logs":[]}`))
			return
		}
		deviceCalls.Add(1)
		_, _ = w.Write([]byte(`{"devices":[]}`))
	}))
	defer server.Close()
	store, err := database.NewSQLiteStore(t.TempDir() + "/poller.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if err := store.Init(ctx); err != nil {
		t.Fatal(err)
	}

	base := DefaultPollerConfig()
	base.PollInterval = 10 * time.Millisecond
	reg, err := NewRegistry(ctx, []config.TailnetSpec{{
		ID: "sandbox", Name: "sandbox.example.com", APIURL: server.URL, APIKey: "key", FlowBackend: config.FlowBackendOff,
	}}, store, base)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := reg.Get("sandbox")
	polled := make(chan struct{}, 1)
	entry.Poller.SetPollObserver(func(time.Duration, error) {
		select {
		case polled <- struct{}{}:
		default:
		}
	})
	if err := reg.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer reg.Stop()
	entry.Poller.TriggerPoll()

	select {
	case <-polled:
		t.Fatal("a tailnet with flow_backend off polled for flows")
	case <-time.After(150 * time.Millisecond):
	}
	if flowCalls.Load() != 0 {
		t.Fatalf("flow log calls = %d, want 0", flowCalls.Load())
	}
	if deviceCalls.Load() == 0 {
		t.Fatal("device cache was not refreshed")
	}
	stats := entry.Poller.Stats()
	if stats["flowBackend"] != "off" || stats["running"] != true || stats["pollErrors"] != int64(0) {
		t.Fatalf("stats = %v", stats)
	}
}

func TestFlowBackendOffWithholdsCursorAndClearsStartError(t *testing.T) {
	store, err := database.NewSQLiteStore(t.TempDir() + "/poller.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if err := store.Init(ctx); err != nil {
		t.Fatal(err)
	}
	saved := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	if err := store.UpdatePollState(ctx, "sandbox", saved); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultPollerConfig()
	cfg.TailnetID = "sandbox"
	cfg.FlowBackend = config.FlowBackendOff
	service := NewTailscaleService(&config.Config{TailscaleAPIURL: "http://127.0.0.1:9", TailscaleTailnet: "example.com"})
	poller := NewPoller(service, store, cfg)

	if _, err := poller.store.GetPollState(ctx, "sandbox"); err != errFlowsOff {
		t.Fatalf("GetPollState error = %v, want errFlowsOff", err)
	}
	if err := poller.cleanup(ctx); err != nil {
		t.Fatalf("cleanup: %v", err)
	}

	poller.lastPollError = "tailnet could not be set up"
	poller.lastPollErrorTime = time.Now()
	if err := poller.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer poller.Stop()
	stats := poller.Stats()
	for _, key := range []string{"lastError", "lastErrorTime", "unfilled", "cursor"} {
		if v, ok := stats[key]; ok {
			t.Errorf("stats[%q] = %v, want it absent", key, v)
		}
	}
	state, err := store.GetPollState(ctx, "sandbox")
	if err != nil || !state.LastPollEnd.Equal(saved) {
		t.Fatalf("saved cursor = %v, %v; want %v", state, err, saved)
	}
}
