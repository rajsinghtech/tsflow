package metrics

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/audit"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

func startTestAudit(t *testing.T, m *Metrics, registry *services.Registry, specs ...config.TailnetSpec) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.db")
	store, err := audit.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	if err := store.Init(ctx); err != nil {
		t.Fatal(err)
	}
	for i := range specs {
		if specs[i].ID != "off" {
			specs[i].Audit = &config.AuditSource{Backend: config.AuditBackendAPI}
		}
	}
	mgr, err := services.NewAuditManager(ctx, config.Audit{Enabled: true, PollInterval: time.Hour, Backfill: time.Hour}, specs, registry, store)
	if err != nil {
		t.Fatal(err)
	}
	mgr.Start(ctx)
	t.Cleanup(mgr.Stop)
	m.InstrumentAudit(mgr, path)
}

func gauge(t *testing.T, m *Metrics, name string, labels ...string) float64 {
	t.Helper()
	v, ok := value(t, gather(t, m), name, labels...)
	if !ok {
		t.Fatalf("%s%v missing", name, labels)
	}
	return v.GetGauge().GetValue() + v.GetCounter().GetValue()
}

func TestBacklogAndAuditMetrics(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/tailnet/broken.example.com/") {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"logs":[],"devices":[]}`)
	}))
	t.Cleanup(api.Close)
	store := newStore(t)
	ctx := context.Background()
	if err := store.UpdatePollState(ctx, "broken", time.Now().Add(-5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	specs := []config.TailnetSpec{
		{ID: "good", Name: "example.com", APIURL: api.URL, APIKey: "k"},
		{ID: "broken", Name: "broken.example.com", APIURL: api.URL, APIKey: "k"},
		{ID: "off", Name: "example.com", APIURL: api.URL, APIKey: "k"},
	}
	base := services.DefaultPollerConfig()
	base.PollInterval = time.Hour
	base.InitialBackfill = 20 * time.Minute
	registry, err := services.NewRegistry(ctx, specs, store, base)
	if err != nil {
		t.Fatal(err)
	}
	m := New(Options{Registry: registry, Store: SQLiteStore(store)})
	if _, ok := value(t, gather(t, m), "tsflow_audit_up"); ok {
		t.Fatal("audit metrics served with audit off")
	}
	if err := registry.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(registry.Stop)
	startTestAudit(t, m, registry, specs...)

	deadline := time.Now().Add(10 * time.Second)
	for gauge(t, m, "tsflow_audit_poller_last_success_timestamp_seconds", "tailnet", "good") == 0 ||
		gauge(t, m, "tsflow_audit_poller_errors_total", "tailnet", "broken") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("audit polls did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if age := gauge(t, m, "tsflow_poller_backlog_age_seconds", "tailnet", "broken"); age < 5*3600-5 || age > 5*3600+60 {
		t.Errorf("backlog age = %v, want about 5h", age)
	}
	for _, c := range []struct {
		name   string
		labels []string
		want   float64
	}{
		{"tsflow_poller_backlog_age_seconds", []string{"tailnet", "good"}, 0},
		{"tsflow_poller_pending_objects", []string{"tailnet", "good"}, 0},
		{"tsflow_audit_up", nil, 1},
		{"tsflow_audit_poller_up", []string{"tailnet", "good", "backend", "api"}, 1},
		{"tsflow_audit_poller_errors_total", []string{"tailnet", "good"}, 0},
		{"tsflow_audit_poller_last_success_timestamp_seconds", []string{"tailnet", "broken"}, 0},
	} {
		if got := gauge(t, m, c.name, c.labels...); got != c.want {
			t.Errorf("%s%v = %v, want %v", c.name, c.labels, got, c.want)
		}
	}
	if _, ok := value(t, gather(t, m), "tsflow_audit_poller_up", "tailnet", "off"); ok {
		t.Error("tailnet without an audit source is reported")
	}
	if gauge(t, m, "tsflow_audit_db_size_bytes") <= 0 {
		t.Error("audit db size is not positive")
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		free, total := gauge(t, m, "tsflow_db_disk_free_bytes"), gauge(t, m, "tsflow_db_disk_size_bytes")
		if total <= 0 || free > total {
			t.Errorf("disk free %v of %v", free, total)
		}
	}
}

func TestAuditStartupFailureIsReported(t *testing.T) {
	m := New(Options{})
	m.InstrumentAudit(nil, "")
	if got := gauge(t, m, "tsflow_audit_up"); got != 0 {
		t.Fatalf("audit up = %v after a failed start", got)
	}
}
