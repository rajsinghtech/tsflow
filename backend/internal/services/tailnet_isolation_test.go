package services

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

func isolationPollerConfig() PollerConfig {
	base := DefaultPollerConfig()
	base.PollInterval = time.Hour
	base.InitialBackfill = 20 * time.Minute
	base.Retention = 0
	base.FlowBackend = "api"
	return base
}

func waitForSetup(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestIsolatedTailnetRecovers(t *testing.T) {
	defer func(d time.Duration) { setupRetryInterval = d }(setupRetryInterval)
	setupRetryInterval = 10 * time.Millisecond

	logged := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Minute)
	good := httptest.NewServer(tailscaleAPI(t, "good.example", flowLogBody(logged, "n1", 10), ""))
	defer good.Close()
	var authed atomic.Bool
	labAPI := tailscaleAPI(t, "lab.example", flowLogBody(logged, "n2", 10), "")
	lab := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer lab-key" {
			authed.Store(true)
		}
		labAPI.ServeHTTP(w, r)
	}))
	defer lab.Close()

	store := newRegistryStore(t)
	ctx := context.Background()
	if err := store.UpsertNodeMetadata(ctx, "lab", []database.NodeMetadata{{NodeID: "n2", Name: "web-1.lab.example", Hostname: "web-1"}}); err != nil {
		t.Fatal(err)
	}
	var fixed atomic.Bool
	broken := config.TailnetSpec{ID: "lab", Name: "lab.example", APIURL: lab.URL}
	broken.SetupError = &config.TailnetSetupError{
		Err: errors.New("token file missing"),
		Retry: func() (config.TailnetSpec, error) {
			if !fixed.Load() {
				return config.TailnetSpec{}, errors.New("token file still missing")
			}
			return config.TailnetSpec{ID: "lab", Name: "lab.example", APIURL: lab.URL, APIKey: "lab-key"}, nil
		},
	}
	reg, err := NewIsolatingRegistry(ctx, []config.TailnetSpec{
		{ID: "good", Name: "good.example", APIURL: good.URL, APIKey: "k"}, broken,
	}, store, isolationPollerConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer reg.Stop()

	g, _ := reg.Get("good")
	l, _ := reg.Get("lab")
	waitForSetup(t, "good poll", func() bool { return !g.Poller.MetricsSnapshot().LastSuccessTime.IsZero() })
	waitForSetup(t, "retry", func() bool {
		msg, _ := l.Poller.Stats()["lastError"].(string)
		return strings.Contains(msg, "still missing")
	})
	if l.Poller.Stats()["running"] != false {
		t.Fatal("broken tailnet is polling")
	}
	if l.Poller.GetDeviceCache().GetDevice("n2") == nil {
		t.Error("stored device names were not loaded")
	}
	if _, err := l.Service.GetPolicyWithContext(ctx); !errors.Is(err, errTailnetUnavailable) {
		t.Errorf("policy err = %v", err)
	}
	if _, err := l.Service.GetDevicesWithContext(ctx); err == nil {
		t.Error("devices answered before setup")
	}

	fixed.Store(true)
	waitForSetup(t, "lab poll", func() bool { return !l.Poller.MetricsSnapshot().LastSuccessTime.IsZero() })
	if _, has := l.Poller.Stats()["lastError"]; has || !authed.Load() {
		t.Errorf("after recovery: stats=%v authed=%v", l.Poller.Stats(), authed.Load())
	}
}

func TestIsolatingRegistryObjectStore(t *testing.T) {
	ctx := context.Background()
	good := config.TailnetSpec{ID: "good", Name: "good.example", APIURL: "https://example.test", APIKey: "k"}
	bad := config.TailnetSpec{ID: "bad", Name: "bad.example", APIURL: "https://example.test", APIKey: "k", FlowBackend: "s3"}

	if _, err := NewRegistry(ctx, []config.TailnetSpec{good, bad}, nil, isolationPollerConfig()); err == nil {
		t.Fatal("NewRegistry must stay strict")
	}
	if _, err := NewIsolatingRegistry(ctx, []config.TailnetSpec{bad}, nil, isolationPollerConfig()); err == nil {
		t.Fatal("a registry with no working tailnet was accepted")
	}
	reg, err := NewIsolatingRegistry(ctx, []config.TailnetSpec{good, bad}, nil, isolationPollerConfig())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := reg.Get("bad")
	stats := b.Poller.Stats()
	if msg, _ := stats["lastError"].(string); !strings.Contains(msg, "object store") || stats["flowBackend"] != "s3" {
		t.Errorf("stats = %v", stats)
	}
	if err := reg.Start(ctx); err != nil {
		t.Fatal(err)
	}
	reg.Stop()

	specs := []config.TailnetSpec{good, bad}
	specs[0].Audit = &config.AuditSource{Backend: config.AuditBackendAPI}
	specs[1].Audit = &config.AuditSource{Backend: config.AuditBackendGCS}
	mgr, err := NewAuditManager(ctx, config.Audit{}, specs, reg, newAuditTestStore(t))
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := mgr.Status("bad"); !strings.Contains(st.LastError, "bucket is required") {
		t.Errorf("audit status = %+v", st)
	}
	if !mgr.pollers["good"].enabled() {
		t.Error("healthy audit source was disabled")
	}
}

func TestIsolatedTailnetKeepsRetention(t *testing.T) {
	ctx := context.Background()
	store := newRegistryStore(t)
	now := time.Now().UTC().Truncate(time.Minute)
	seed := func(at time.Time) {
		t.Helper()
		if err := store.UpsertNodePairAggregates(ctx, "lab", []database.NodePairAggregate{{
			Bucket: at.Unix(), SrcNodeID: "a", DstNodeID: "b", TrafficType: "virtual", TxBytes: 1, FlowCount: 1,
		}}); err != nil {
			t.Fatal(err)
		}
	}
	stored := func() int {
		pairs, err := store.GetNodePairAggregates(ctx, "lab", now.Add(-48*time.Hour), now.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return len(pairs)
	}
	seed(now.Add(-24 * time.Hour))
	seed(now.Add(-10 * time.Minute))

	cause := errors.New("token file missing")
	broken := config.TailnetSpec{ID: "lab", Name: "lab.example", APIURL: "https://example.test",
		SetupError: &config.TailnetSetupError{Err: cause, Retry: func() (config.TailnetSpec, error) { return config.TailnetSpec{}, cause }}}
	base := isolationPollerConfig()
	base.Retention = 6 * time.Hour
	base.CleanupInterval = 20 * time.Millisecond
	reg, err := NewIsolatingRegistry(ctx, []config.TailnetSpec{
		{ID: "good", Name: "good.example", APIURL: "http://127.0.0.1:1", APIKey: "k"}, broken,
	}, store, base)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer reg.Stop()

	waitForSetup(t, "first cleanup", func() bool { return stored() == 1 })
	seed(now.Add(-30 * time.Hour))
	waitForSetup(t, "periodic cleanup", func() bool { return stored() == 1 })
}

func TestIsolatedTailnetWithUnknownSettingsIsLeftAlone(t *testing.T) {
	defer func(d time.Duration) { setupRetryInterval = d }(setupRetryInterval)
	setupRetryInterval = 5 * time.Millisecond
	ctx := context.Background()
	store := newRegistryStore(t)
	old := time.Now().UTC().Add(-24 * time.Hour).Truncate(time.Minute)
	if err := store.UpsertNodePairAggregates(ctx, "lab", []database.NodePairAggregate{{
		Bucket: old.Unix(), SrcNodeID: "a", DstNodeID: "b", TrafficType: "virtual", TxBytes: 1, FlowCount: 1,
	}}); err != nil {
		t.Fatal(err)
	}
	var retried atomic.Bool
	broken := config.TailnetSpec{ID: "lab", Name: "lab.example", APIURL: "http://127.0.0.1:1", SetupError: &config.TailnetSetupError{
		Err: errors.New("bad setting"), SettingsUnknown: true,
		Retry: func() (config.TailnetSpec, error) {
			retried.Store(true)
			return config.TailnetSpec{ID: "lab", Name: "lab.example", APIURL: "http://127.0.0.1:1", APIKey: "k"}, nil
		},
	}}
	base := isolationPollerConfig()
	base.Retention = time.Hour
	base.CleanupInterval = 5 * time.Millisecond
	reg, err := NewIsolatingRegistry(ctx, []config.TailnetSpec{
		{ID: "good", Name: "good.example", APIURL: "http://127.0.0.1:1", APIKey: "k"}, broken,
	}, store, base)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Start(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	reg.Stop()
	pairs, err := store.GetNodePairAggregates(ctx, "lab", old.Add(-time.Hour), old.Add(time.Hour))
	if err != nil || len(pairs) != 1 {
		t.Errorf("stored pairs = %d, %v; want 1", len(pairs), err)
	}
	if retried.Load() {
		t.Error("tailnet with unknown settings was retried")
	}
}
