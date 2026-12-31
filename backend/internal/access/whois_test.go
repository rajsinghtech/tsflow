package access

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"tailscale.com/client/tailscale/apitype"
)

func TestLazyWhoIs(t *testing.T) {
	ctx := context.Background()
	var none *LazyWhoIs
	none.Set(&stubWhoIs{})
	if _, err := none.WhoIs(ctx, "100.64.0.1:1"); err == nil {
		t.Error("nil client answered")
	}
	lazy := NewLazyWhoIs()
	if _, err := lazy.WhoIs(ctx, "100.64.0.1:1"); err == nil {
		t.Error("unset client answered")
	}
	stub := &stubWhoIs{fn: func(string) (*apitype.WhoIsResponse, error) { return &apitype.WhoIsResponse{}, nil }}
	lazy.Set(stub)
	if _, err := lazy.WhoIs(ctx, "100.64.0.1:1"); err != nil || len(stub.calls) != 1 || stub.calls[0] != "100.64.0.1:1" {
		t.Errorf("calls=%v err=%v", stub.calls, err)
	}
}

func TestOpenLocalWhoIs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix sockets")
	}
	// Unix socket paths are short, so avoid a long t.TempDir.
	dir, err := os.MkdirTemp("", "whois")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	for _, cfg := range []config.Access{
		{},
		{Enabled: true, Mode: config.AccessModeTsnet},
		{Enabled: true, Mode: config.AccessModeHeader, LocalWhoIs: "off"},
	} {
		if c, err := OpenLocalWhoIs(cfg); c != nil || err != nil {
			t.Errorf("%+v = %v, %v", cfg, c, err)
		}
	}

	cfg := config.Access{Enabled: true, Mode: config.AccessModeHeader, LocalWhoIs: "auto", TailscaledSocket: filepath.Join(dir, "missing")}
	if c, err := OpenLocalWhoIs(cfg); c != nil || err == nil {
		t.Errorf("missing explicit socket = %v, %v", c, err)
	}

	cfg.TailscaledSocket = filepath.Join(dir, "s")
	ln, err := net.Listen("unix", cfg.TailscaledSocket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"BackendState":"Running"}`))
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	if c, err := OpenLocalWhoIs(cfg); c == nil || err != nil {
		t.Errorf("reachable socket = %v, %v", c, err)
	}
}
