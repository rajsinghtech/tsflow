package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/audit"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

func auditRecord(t *testing.T, at time.Time, action, targetType, id, name, property string, old, next any) audit.Event {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"eventTime": at.UTC().Format(time.RFC3339Nano), "type": "CONFIG", "origin": "ADMIN_CONSOLE",
		"actor":  map[string]any{"id": "u1", "type": "USER", "loginName": "ada@example.com"},
		"target": map[string]any{"id": id, "name": name, "type": targetType, "property": property},
		"action": action, "old": old, "new": next,
	})
	if err != nil {
		t.Fatal(err)
	}
	e, err := audit.ParseRecord(raw)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// setupAuditMCP has audit collection on for alpha and off for beta and gamma.
func setupAuditMCP(t *testing.T) (*Service, *audit.Store) {
	t.Helper()
	ctx := context.Background()
	flows := newStore(t)
	specs := []config.TailnetSpec{
		{ID: "alpha", Name: "alpha", APIURL: "https://example.test", APIKey: "k", Audit: &config.AuditSource{Backend: config.AuditBackendAPI}},
		{ID: "beta", Name: "beta", APIURL: "https://example.test", APIKey: "k"},
		{ID: "gamma", Name: "gamma", APIURL: "https://example.test", APIKey: "k"},
	}
	reg, err := services.NewRegistry(ctx, specs, flows, services.DefaultPollerConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range specs {
		entry, _ := reg.Get(spec.ID)
		entry.Poller.GetDeviceCache().Update([]services.Device{
			{ID: "nWEB0001CNTRL", NodeID: "nWEB0001CNTRL", LegacyID: "1001", Hostname: "web-1", Name: "web-1.example.ts.net", Addresses: []string{"100.64.0.1"}},
			{ID: "nQUIET01CNTRL", NodeID: "nQUIET01CNTRL", Hostname: "quiet", Name: "quiet.example.ts.net", Addresses: []string{"100.64.0.2"}},
		})
	}
	store, err := audit.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Init(ctx); err != nil {
		t.Fatal(err)
	}
	mgr, err := services.NewAuditManager(ctx, config.Audit{Retention: config.DefaultAuditRetention}, specs, reg, store)
	if err != nil {
		t.Fatal(err)
	}
	h := handlers.NewHandlers(nil, flows, nil, "test")
	h.UseRegistry(reg)
	h.UseAudit(mgr, handlers.NewAuditGate(true, nil))
	return New(h, "test"), store
}

func insertAudit(t *testing.T, store *audit.Store, tailnet string, events ...audit.Event) {
	t.Helper()
	if _, err := store.Insert(context.Background(), tailnet, "test", events, nil); err != nil {
		t.Fatal(err)
	}
}

func largePolicy(extra string) string {
	var b strings.Builder
	b.WriteString("{\n  \"grants\": [\n")
	for i := 0; i < 150; i++ {
		fmt.Fprintf(&b, "    {\"src\": [\"group:team-%d\"], \"dst\": [\"tag:app-%d\"], \"ip\": [\"443\"]},\n", i, i)
	}
	b.WriteString(extra)
	b.WriteString("  ],\n}\n")
	return b.String()
}

func TestAuditSearchDiffsPolicyEdits(t *testing.T) {
	svc, store := setupAuditMCP(t)
	at := time.Now().Add(-time.Hour)
	rule := `    {"src": ["*"], "dst": ["*"], "ip": ["*"]},` + "\n"
	insertAudit(t, store, "alpha",
		auditRecord(t, at, "UPDATE", "TAILNET", "t1", "example.com", "ACL", largePolicy(""), largePolicy(rule)),
		auditRecord(t, at.Add(-time.Minute), "UPDATE", "NODE", "nWEB0001CNTRL", "web-1", "ACL_TAGS", []string{}, []string{"tag:web"}),
	)
	router := gin.New()
	Mount(router, Options{Enabled: true, Handlers: svc.h})
	server := httptest.NewServer(router)
	defer server.Close()
	session := connectMCP(t, server, nil)
	defer session.Close()

	var out auditSearchOut
	callTool(t, session, "audit_search", map[string]any{"tailnet": "alpha"}, &out)
	if len(out.Events) != 2 || out.Warning != "" {
		t.Fatalf("audit_search = %+v", out)
	}
	e := out.Events[0]
	if !strings.Contains(e.Diff, "+"+rule) || e.LinesAdded != 1 || e.LinesRemoved != 0 || e.DiffTruncated {
		t.Fatalf("policy diff = %+v", e)
	}
	if !strings.Contains(e.Old, "more bytes") || !strings.Contains(e.New, "more bytes") {
		t.Fatal("old and new lost their clipped values")
	}
	if out.Events[1].Diff != "" {
		t.Fatalf("short change got a diff: %q", out.Events[1].Diff)
	}
	if _, isErr, text := callToolRaw(t, session, "audit_search", map[string]any{"tailnet": "alpha", "category": []string{"polcy"}}); !isErr || !strings.Contains(text, `unknown category "polcy"`) {
		t.Fatalf("unknown category: err=%v %q", isErr, text)
	}
	for _, ok := range []string{"Policy", "policy,keys", ""} {
		if _, err := svc.auditSearch(context.Background(), Viewer{}, auditSearchIn{Tailnet: "alpha", Category: []string{ok}}); err != nil {
			t.Fatalf("category %q: %v", ok, err)
		}
	}
}

func TestAuditSearchPagesLongDiffs(t *testing.T) {
	svc, store := setupAuditMCP(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour)
	var extra strings.Builder
	for i := 0; i < 900; i++ {
		fmt.Fprintf(&extra, "    {\"src\": [\"group:new-%d\"], \"dst\": [\"*\"], \"ip\": [\"22\"]},\n", i)
	}
	before, after := largePolicy(""), largePolicy(extra.String())
	for i := 0; i < 12; i++ {
		insertAudit(t, store, "alpha", auditRecord(t, at.Add(time.Duration(i)*time.Second), "UPDATE", "TAILNET", "t1", "example.com", "ACL", before, after))
	}
	first, err := svc.auditSearch(ctx, Viewer{}, auditSearchIn{Tailnet: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Events) == 0 || len(first.Events) == 12 || first.NextCursor == "" {
		t.Fatalf("first page has %d events, cursor %q", len(first.Events), first.NextCursor)
	}
	second, err := svc.auditSearch(ctx, Viewer{}, auditSearchIn{Tailnet: "alpha", Cursor: first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Events)+len(second.Events) != 12 {
		t.Fatalf("pages hold %d + %d events, want 12", len(first.Events), len(second.Events))
	}

	e := first.Events[0]
	if !e.DiffTruncated || e.NextDiffOffset == 0 || e.LinesAdded != 900 {
		t.Fatalf("long diff: truncated=%v next=%d added=%d", e.DiffTruncated, e.NextDiffOffset, e.LinesAdded)
	}
	text := e.Diff
	for e.DiffTruncated {
		more, err := svc.auditSearch(ctx, Viewer{}, auditSearchIn{Tailnet: "alpha", EventID: e.ID, DiffOffset: e.NextDiffOffset})
		if err != nil {
			t.Fatal(err)
		}
		e = more.Events[0]
		text += e.Diff
	}
	if text != audit.UnifiedDiff(before, after).Text {
		t.Fatal("paged diff does not match the full diff")
	}
	for _, bad := range []auditSearchIn{
		{Tailnet: "alpha", DiffOffset: 10},
		{Tailnet: "alpha", EventID: e.ID, DiffOffset: len(text)},
		{Tailnet: "alpha", EventID: e.ID, Query: "x"},
		{Tailnet: "alpha", EventID: 9999},
	} {
		if _, err := svc.auditSearch(ctx, Viewer{}, bad); err == nil {
			t.Fatalf("%+v was accepted", bad)
		}
	}
}

func TestAuditToolsReportDisabledSource(t *testing.T) {
	svc, store := setupAuditMCP(t)
	ctx := context.Background()
	for _, tn := range []string{"alpha", "gamma"} {
		insertAudit(t, store, tn, auditRecord(t, time.Now().Add(-time.Hour), "LOGIN", "NODE", "nWEB0001CNTRL", "web-1", "", nil, nil))
	}
	no := false
	calls := map[string]func(string) (string, error){
		"audit_search": func(tn string) (string, error) {
			out, err := svc.auditSearch(ctx, Viewer{}, auditSearchIn{Tailnet: tn})
			return out.Warning, err
		},
		"audit_overview": func(tn string) (string, error) {
			out, err := svc.auditOverview(ctx, Viewer{}, auditOverviewIn{Tailnet: tn})
			return out.Warning, err
		},
		"device_audit": func(tn string) (string, error) {
			out, err := svc.deviceAudit(ctx, Viewer{}, deviceAuditIn{Tailnet: tn, NodeID: "web-1"})
			return out.Warning, err
		},
		"user_last_login": func(tn string) (string, error) {
			out, err := svc.userLastLogin(ctx, Viewer{}, userLastLoginIn{Tailnet: tn, Login: "ada@example.com", Live: &no})
			return out.Warning, err
		},
	}
	for name, call := range calls {
		if w, err := call("alpha"); err != nil || w != "" {
			t.Errorf("%s on alpha: warning %q err %v", name, w, err)
		}
		if _, err := call("beta"); err == nil || !strings.Contains(err.Error(), "not collected") {
			t.Errorf("%s on beta: err %v", name, err)
		}
		if w, err := call("gamma"); err != nil || !strings.Contains(w, "no longer collected") {
			t.Errorf("%s on gamma: warning %q err %v", name, w, err)
		}
	}
}

func TestDeviceAuditResolvesNames(t *testing.T) {
	svc, store := setupAuditMCP(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour)
	insertAudit(t, store, "alpha",
		auditRecord(t, at, "LOGIN", "NODE", "nWEB0001CNTRL", "web-1.example.ts.net", "", nil, nil),
		auditRecord(t, at, "DELETE", "NODE", "nGONE001CNTRL", "gone.example.ts.net", "", nil, nil),
		auditRecord(t, at, "DELETE", "NODE", "nTWIN001CNTRL", "twin.example.ts.net", "", nil, nil),
		auditRecord(t, at, "DELETE", "NODE", "nTWIN002CNTRL", "twin.example.ts.net", "", nil, nil),
		auditRecord(t, at, "DELETE", "NODE", "nOLD0001CNTRL", "quiet.example.ts.net", "", nil, nil),
	)
	for in, want := range map[string]string{
		"nWEB0001CNTRL": "nWEB0001CNTRL", "web-1": "nWEB0001CNTRL", "WEB-1.example.ts.net.": "nWEB0001CNTRL",
		"100.64.0.1": "nWEB0001CNTRL", "1001": "nWEB0001CNTRL", "gone": "nGONE001CNTRL",
	} {
		out, err := svc.deviceAudit(ctx, Viewer{}, deviceAuditIn{Tailnet: "alpha", NodeID: in})
		if err != nil || out.Summary == nil || out.Summary.ID != want || len(out.Events) != 1 {
			t.Errorf("device_audit %q = %+v err %v", in, out, err)
		}
	}
	if _, err := svc.deviceAudit(ctx, Viewer{}, deviceAuditIn{Tailnet: "alpha", NodeID: "twin"}); err == nil || !strings.Contains(err.Error(), "nTWIN002CNTRL") {
		t.Errorf("ambiguous name err = %v", err)
	}
	if _, err := svc.deviceAudit(ctx, Viewer{}, deviceAuditIn{Tailnet: "alpha", NodeID: "nope"}); err == nil || !strings.Contains(err.Error(), "no device or audit history") {
		t.Errorf("unknown name err = %v", err)
	}
	out, err := svc.deviceAudit(ctx, Viewer{}, deviceAuditIn{Tailnet: "alpha", NodeID: "quiet"})
	if err != nil || out.Summary != nil || len(out.Events) != 0 || !strings.Contains(out.Warning, "nOLD0001CNTRL") {
		t.Errorf("device without history = %+v err %v", out, err)
	}
}

func TestDeviceAuditPrefersCurrentDevice(t *testing.T) {
	svc, store := setupAuditMCP(t)
	ctx := context.Background()
	binding, err := svc.bind(Viewer{}, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	cache := binding.Poller.GetDeviceCache()
	cache.UpsertNodeMetadata([]database.NodeMetadata{
		{NodeID: "nOLDWEB1CNTRL", Name: "web-1.example.ts.net", Hostname: "web-1", IPs: []string{"100.64.0.1"}, Updated: time.Now()},
		{NodeID: "nPAST001CNTRL", Name: "past.example.ts.net", Hostname: "past", IPs: []string{"100.64.0.8"}, Updated: time.Now()},
		{NodeID: "nPAST002CNTRL", Name: "past.example.ts.net", Hostname: "past", IPs: []string{"100.64.0.9"}, Updated: time.Now()},
	})
	at := time.Now().Add(-time.Hour)
	insertAudit(t, store, "alpha",
		auditRecord(t, at.Add(-time.Hour), "DELETE", "NODE", "nOLDWEB1CNTRL", "web-1.example.ts.net", "", nil, nil),
		auditRecord(t, at, "CREATE", "NODE", "nWEB0001CNTRL", "web-1.example.ts.net", "", nil, nil),
	)
	for _, in := range []string{"100.64.0.1", "web-1"} {
		for i := 0; i < 20; i++ {
			out, err := svc.deviceAudit(ctx, Viewer{}, deviceAuditIn{Tailnet: "alpha", NodeID: in})
			if err != nil || out.Summary == nil || out.Summary.ID != "nWEB0001CNTRL" || !strings.Contains(out.Warning, "nOLDWEB1CNTRL") {
				t.Fatalf("device_audit %q = %+v err %v", in, out, err)
			}
		}
	}
	out, err := svc.deviceAudit(ctx, Viewer{}, deviceAuditIn{Tailnet: "alpha", NodeID: "nOLDWEB1CNTRL"})
	if err != nil || out.Summary == nil || out.Summary.ID != "nOLDWEB1CNTRL" || out.Warning != "" {
		t.Fatalf("by old id = %+v err %v", out, err)
	}
	_, err = svc.deviceAudit(ctx, Viewer{}, deviceAuditIn{Tailnet: "alpha", NodeID: "past"})
	if err == nil || !strings.Contains(err.Error(), "nPAST001CNTRL") || !strings.Contains(err.Error(), "nPAST002CNTRL") {
		t.Fatalf("ambiguous err = %v", err)
	}
}

func TestAuditDiffCoversLongOneSidedValues(t *testing.T) {
	svc, store := setupAuditMCP(t)
	var tags []string
	for i := 0; i < 300; i++ {
		tags = append(tags, fmt.Sprintf("tag:service-%03d", i))
	}
	at := time.Now().Add(-time.Hour)
	insertAudit(t, store, "alpha",
		auditRecord(t, at, "CREATE", "API_KEY", "k1", "key", "", nil, map[string]any{"tags": tags}),
		auditRecord(t, at.Add(-time.Minute), "REVOKE", "API_KEY", "k1", "key", "", map[string]any{"tags": tags}, nil),
	)
	out, err := svc.auditSearch(context.Background(), Viewer{}, auditSearchIn{Tailnet: "alpha"})
	if err != nil || len(out.Events) != 2 {
		t.Fatalf("out = %+v err %v", out, err)
	}
	if !strings.Contains(out.Events[0].Diff, `+    "tag:service-299"`) || !strings.Contains(out.Events[1].Diff, `-    "tag:service-299"`) {
		t.Fatalf("one-sided diffs missing the tail")
	}
}

func TestUserLastLoginKeepsLiveDataWithoutAuditSource(t *testing.T) {
	svc, _ := setupAuditMCP(t)
	ctx := context.Background()
	healthy := true
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy {
			http.Error(w, "nope", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/users") {
			fmt.Fprint(w, `{"users":[{"id":"u1","loginName":"ada@example.com","lastSeen":"2026-03-01T00:00:00Z"}]}`)
			return
		}
		fmt.Fprint(w, `{"devices":[]}`)
	}))
	defer api.Close()
	specs := []config.TailnetSpec{{ID: "beta", Name: "beta", APIURL: api.URL, APIKey: "k"}, {ID: "gamma", Name: "gamma", APIURL: api.URL, APIKey: "k"}}
	flows := newStore(t)
	reg, err := services.NewRegistry(ctx, specs, flows, services.DefaultPollerConfig())
	if err != nil {
		t.Fatal(err)
	}
	svc.h.UseRegistry(reg)

	out, err := svc.userLastLogin(ctx, Viewer{}, userLastLoginIn{Tailnet: "beta", Login: "ada@example.com"})
	if err != nil || out.Live.User == nil || out.Live.User.LastSeen == "" || !strings.Contains(out.Warning, "not collected") {
		t.Fatalf("live only = %+v err %v", out, err)
	}
	healthy = false
	if _, err := svc.userLastLogin(ctx, Viewer{}, userLastLoginIn{Tailnet: "beta", Login: "ada@example.com"}); err == nil || !strings.Contains(err.Error(), "not collected") {
		t.Fatalf("no live data err = %v", err)
	}
}
