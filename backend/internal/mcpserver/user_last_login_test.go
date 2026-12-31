package mcpserver

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/audit"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

func TestUserLastLogin(t *testing.T) {
	ctx := context.Background()
	store, err := audit.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Init(ctx); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	line := func(action string) string {
		return `{"eventTime":"` + at + `","type":"CONFIG","origin":"NODE","actor":{"id":"u1","type":"USER","loginName":"ada@example.com"},"target":{"id":"nAAA","name":"ada-laptop","type":"NODE"},"action":"` + action + `"}`
	}
	events, err := audit.ParseLine([]byte("[" + line("LOGIN") + "," + line("DELETE") + "]"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Insert(ctx, "default", "test", events, nil); err != nil {
		t.Fatal(err)
	}
	mgr, err := services.NewAuditManager(ctx, config.Audit{Retention: config.DefaultAuditRetention}, nil, nil, store)
	if err != nil {
		t.Fatal(err)
	}
	h := handlers.NewHandlers(nil, nil, nil, "test")
	h.UseAudit(mgr, handlers.NewAuditGate(true, nil))
	s := New(h, "test")

	out, err := s.userLastLogin(ctx, Viewer{}, userLastLoginIn{Login: " ada@example.com "})
	if err != nil {
		t.Fatal(err)
	}
	if out.Tailnet != "default" || out.Login != "ada@example.com" || out.Summary.LastNodeLogin == nil || out.Explanation == "" {
		t.Errorf("out = %+v", out)
	}
	if len(out.RecentLogins) != 1 || out.RecentLogins[0].Event != "NODE.LOGIN" {
		t.Errorf("recent = %+v", out.RecentLogins)
	}
	if out.Live.Error == "" {
		t.Error("live lookup should run by default")
	}
	off := false
	if out, err := s.userLastLogin(ctx, Viewer{}, userLastLoginIn{Login: "ada@example.com", Live: &off}); err != nil || out.Live.Error != "" {
		t.Errorf("live=false = %+v, %v", out.Live, err)
	}
	if _, err := s.userLastLogin(ctx, Viewer{}, userLastLoginIn{Login: " "}); err == nil {
		t.Error("blank login accepted")
	}
	if _, err := s.userLastLogin(ctx, Viewer{}, userLastLoginIn{Login: "ada@example.com", Tailnet: "other"}); err == nil {
		t.Error("unknown tailnet accepted")
	}
}
