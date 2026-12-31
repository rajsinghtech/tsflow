package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/access"
	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
	"github.com/rajsinghtech/tsflow/backend/internal/metrics"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"
)

const (
	proxyAddr = "100.64.1.10:4000"
	userHdr   = "X-Test-User"
)

type routerFixture struct {
	cfg      *config.Config
	handlers *handlers.Handlers
	registry *services.Registry
	store    *database.SQLiteStore
}

// proxiedEnv is a multi-tailnet deployment behind an identity proxy, with
// MCP and audit on.
func proxiedEnv() map[string]string {
	return map[string]string{
		"ENVIRONMENT":                   "production",
		"TSFLOW_MCP_ENABLED":            "true",
		"TSFLOW_ACCESS_MODE":            "header",
		"TSFLOW_ACCESS_GRANTS":          "identity",
		"TSFLOW_ACCESS_TRUSTED_PROXIES": "100.64.1.0/24",
		"TSFLOW_ACCESS_USER_HEADER":     userHdr,
		"TSFLOW_ACCESS_LOCAL_WHOIS":     "off",
		"TSFLOW_AUDIT_ENABLED":          "true",
		"TSFLOW_AUDIT_VIEWERS":          "auditor@example.com",
	}
}

func quietLogs(t *testing.T) {
	t.Helper()
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	stdout, logOut, ginOut, mode := os.Stdout, log.Writer(), gin.DefaultWriter, gin.Mode()
	os.Stdout, gin.DefaultWriter = null, io.Discard
	log.SetOutput(io.Discard)
	t.Cleanup(func() {
		os.Stdout, gin.DefaultWriter = stdout, ginOut
		log.SetOutput(logOut)
		gin.SetMode(mode)
		null.Close()
	})
}

// newRouterFixture wires config, storage and handlers the way main does.
func newRouterFixture(t *testing.T, env map[string]string) *routerFixture {
	t.Helper()
	quietLogs(t)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/devices"):
			fmt.Fprint(w, `{"devices":[{"id":"1","nodeId":"nWEB1","name":"web-1.example.ts.net","hostname":"web-1","user":"ada@example.com","addresses":["100.64.0.1"],"authorized":true}]}`)
		case strings.HasSuffix(r.URL.Path, "/acl"):
			fmt.Fprint(w, `{"acls":[]}`)
		case strings.HasSuffix(r.URL.Path, "/users"):
			fmt.Fprint(w, `{"users":[]}`)
		case strings.Contains(r.URL.Path, "/logging/"):
			fmt.Fprint(w, `{"logs":[]}`)
		default:
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
		}
	}))
	t.Cleanup(api.Close)

	dir := t.TempDir()
	file := filepath.Join(dir, "tailnets.yaml")
	if err := os.WriteFile(file, []byte(`tailnets:
  - {id: alpha, tailnet: alpha.example.com, api_key_env: ROUTER_TEST_KEY}
  - {id: beta, tailnet: beta.example.com, api_key_env: ROUTER_TEST_KEY}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "TSFLOW_") || strings.HasPrefix(k, "TAILSCALE_") || strings.HasPrefix(k, "VITE_") ||
			strings.HasPrefix(k, "TS_") || strings.HasPrefix(k, "AWS_") {
			t.Setenv(k, "")
		}
	}
	base := map[string]string{
		"ROUTER_TEST_KEY": "test-key", "TSFLOW_TAILNETS_FILE": file, "TAILSCALE_API_URL": api.URL,
		"PORT": "8080", "ENVIRONMENT": "development", "ALLOWED_CORS_ORIGINS": "",
	}
	for k, v := range env {
		base[k] = v
	}
	for k, v := range base {
		t.Setenv(k, v)
	}
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	dbPath := filepath.Join(dir, "tsflow.db")
	store, err := database.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.Init(ctx); err != nil {
		t.Fatal(err)
	}
	bucket := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Minute)
	if err := store.UpsertNodePairAggregates(ctx, "alpha", []database.NodePairAggregate{{
		Bucket: bucket.Unix(), SrcNodeID: "nWEB1", DstNodeID: "nDB1", TrafficType: "virtual",
		TxBytes: 100, FlowCount: 1, Protocols: "[6]", ProtocolBytes: `{"6":100}`,
	}}); err != nil {
		t.Fatal(err)
	}
	specs, err := cfg.ResolveTailnets()
	if err != nil {
		t.Fatal(err)
	}
	pc, err := services.PollerConfigFrom(cfg)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := services.NewRegistry(ctx, specs, store, pc)
	if err != nil {
		t.Fatal(err)
	}
	h := handlers.NewHandlers(nil, store, nil, "test")
	h.UseRegistry(reg)
	auditCfg, err := config.LoadAudit(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	mgr := startAudit(ctx, ctx, auditCfg, specs, reg)
	if auditCfg.Enabled {
		if mgr == nil {
			t.Fatal("audit did not start")
		}
		t.Cleanup(func() { mgr.Stop(); mgr.Store().Close() })
	}
	h.UseAudit(mgr, handlers.NewAuditGate(mgr != nil, auditCfg.Viewers))
	return &routerFixture{cfg: cfg, handlers: h, registry: reg, store: store}
}

func (f *routerFixture) router(t *testing.T, who access.WhoIsClient) *gin.Engine {
	t.Helper()
	r, err := newRouter(f.cfg, f.handlers, who, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type call struct {
	method, path, user, from, body string
	headers                        map[string]string
}

func do(h http.Handler, c call) *httptest.ResponseRecorder {
	if c.method == "" {
		c.method = http.MethodGet
	}
	if c.from == "" {
		c.from = proxyAddr
	}
	req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
	req.RemoteAddr = c.from
	req.Host = "localhost:8080"
	if c.user != "" {
		req.Header.Set(userHdr, c.user)
	}
	for k, v := range c.headers {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func mcpCall(tool, args, user string) call {
	return call{
		method: http.MethodPost, path: "/mcp", user: user,
		body:    fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tool, args),
		headers: map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream"},
	}
}

func wantStatus(t *testing.T, h http.Handler, c call, want int) *httptest.ResponseRecorder {
	t.Helper()
	w := do(h, c)
	if w.Code != want {
		t.Errorf("%s %s as %q = %d, want %d: %s", c.method, c.path, c.user, w.Code, want, w.Body)
	}
	return w
}

func hasRoute(r *gin.Engine, method, path string) bool {
	for _, rt := range r.Routes() {
		if rt.Method == method && rt.Path == path {
			return true
		}
	}
	return false
}

// Every data route the router registers must sit behind access control, so
// a route added above the middleware fails here.
func TestRouterGuardsEveryDataRoute(t *testing.T) {
	r := newRouterFixture(t, proxiedEnv()).router(t, nil)
	for _, p := range []string{"/health", "/ready", "/api/health"} {
		wantStatus(t, r, call{path: p}, http.StatusOK)
	}
	checked := 0
	for i, rt := range r.Routes() {
		if rt.Path == "/health" || rt.Path == "/ready" || rt.Path == "/api/health" {
			continue
		}
		parts := strings.Split(rt.Path, "/")
		for j, p := range parts {
			if strings.HasPrefix(p, ":") || strings.HasPrefix(p, "*") {
				parts[j] = "1"
			}
		}
		path := strings.Join(parts, "/") + "?tailnet=alpha"
		// A client address per route keeps the rate limit out of the way.
		fwd := map[string]string{"X-Forwarded-For": fmt.Sprintf("100.64.2.%d", i%250+1)}
		wantStatus(t, r, call{method: rt.Method, path: path, headers: fwd}, http.StatusForbidden)
		wantStatus(t, r, call{method: rt.Method, path: path, user: "ada@example.com", from: "100.64.3.5:4000", headers: fwd}, http.StatusForbidden)
		checked++
	}
	if checked < 30 {
		t.Errorf("only %d guarded routes found", checked)
	}
}

func TestRouterServesIdentifiedCallers(t *testing.T) {
	r := newRouterFixture(t, proxiedEnv()).router(t, nil)
	const ada = "ada@example.com"
	w := wantStatus(t, r, call{path: "/api/whoami", user: ada}, http.StatusOK)
	if !strings.Contains(w.Body.String(), `"login":"ada@example.com"`) {
		t.Errorf("whoami = %s", w.Body)
	}
	for _, p := range []string{
		"/api/tailnets", "/api/devices?tailnet=alpha", "/api/policy?tailnet=alpha", "/api/users?tailnet=alpha",
		"/api/poller/status?tailnet=alpha", "/api/flow-logs/range?tailnet=alpha", "/api/bandwidth?tailnet=alpha",
		"/api/stats/overview?tailnet=alpha", "/api/analytics/talkers?tailnet=alpha", "/api/analytics/pairs?tailnet=alpha",
		"/api/analytics/new-pairs?tailnet=alpha", "/api/analytics/me?tailnet=alpha",
	} {
		wantStatus(t, r, call{path: p, user: ada}, http.StatusOK)
	}
	w = wantStatus(t, r, call{path: "/api/flow-logs/aggregated?tailnet=alpha", user: ada}, http.StatusOK)
	if !strings.Contains(w.Body.String(), "nDB1") {
		t.Errorf("alpha flows missing: %s", w.Body)
	}
	w = wantStatus(t, r, call{path: "/api/flow-logs/aggregated?tailnet=beta", user: ada}, http.StatusOK)
	if strings.Contains(w.Body.String(), "nDB1") {
		t.Errorf("alpha flows leaked into beta: %s", w.Body)
	}
	wantStatus(t, r, call{path: "/api/devices", user: ada}, http.StatusBadRequest)
	wantStatus(t, r, call{path: "/api/devices?tailnet=nope", user: ada}, http.StatusNotFound)
	wantStatus(t, r, call{method: http.MethodDelete, path: "/api/devices", user: ada}, http.StatusMethodNotAllowed)
}

func TestRouterAuditGate(t *testing.T) {
	r := newRouterFixture(t, proxiedEnv()).router(t, nil)
	for _, p := range []string{"/api/audit/events?tailnet=alpha", "/api/audit/export?tailnet=alpha", "/api/audit/catalog"} {
		wantStatus(t, r, call{path: p, user: "ada@example.com"}, http.StatusForbidden)
		wantStatus(t, r, call{path: p, user: "auditor@example.com"}, http.StatusOK)
	}
	args := `{"tailnet":"alpha"}`
	if w := do(r, mcpCall("audit_search", args, "ada@example.com")); !strings.Contains(w.Body.String(), `"error"`) {
		t.Errorf("audit_search answered a non-viewer: %s", w.Body)
	}
	if w := wantStatus(t, r, mcpCall("audit_search", args, "auditor@example.com"), http.StatusOK); !strings.Contains(w.Body.String(), `"result"`) {
		t.Errorf("audit_search = %s", w.Body)
	}
}

func TestRouterMCP(t *testing.T) {
	r := newRouterFixture(t, proxiedEnv()).router(t, nil)
	c := mcpCall("whoami", `{}`, "ada@example.com")
	c.headers["Accept-Encoding"] = "gzip"
	w := wantStatus(t, r, c, http.StatusOK)
	if !strings.Contains(w.Body.String(), "ada@example.com") {
		t.Errorf("mcp whoami = %s", w.Body)
	}
	if enc := w.Header().Get("Content-Encoding"); enc != "" {
		t.Errorf("/mcp was compressed with %s", enc)
	}
	w = wantStatus(t, r, mcpCall("whoami", `{}`, ""), http.StatusForbidden)
	var rpc struct {
		JSONRPC string `json:"jsonrpc"`
	}
	if json.Unmarshal(w.Body.Bytes(), &rpc) != nil || rpc.JSONRPC != "2.0" {
		t.Errorf("mcp denial is not JSON-RPC: %s", w.Body)
	}
}

func TestRouterGroupGrants(t *testing.T) {
	env := proxiedEnv()
	env["TSFLOW_ACCESS_GRANTS"] = "required"
	env["TSFLOW_ACCESS_GROUPS_HEADER"] = "X-Test-Groups"
	env["TSFLOW_ACCESS_GROUP_GRANTS"] = `{"group:eng":{"tailnets":["alpha"]}}`
	r := newRouterFixture(t, env).router(t, nil)
	eng := map[string]string{"X-Test-Groups": "group:eng"}
	wantStatus(t, r, call{path: "/api/devices?tailnet=alpha", user: "ada@example.com", headers: eng}, http.StatusOK)
	wantStatus(t, r, call{path: "/api/devices?tailnet=beta", user: "ada@example.com", headers: eng}, http.StatusForbidden)
	wantStatus(t, r, call{path: "/api/devices?tailnet=alpha", user: "ada@example.com"}, http.StatusForbidden)

	c := mcpCall("top_talkers", `{"tailnet":"beta"}`, "ada@example.com")
	c.headers["X-Test-Groups"] = "group:eng"
	if w := do(r, c); !strings.Contains(w.Body.String(), "not permitted") {
		t.Errorf("mcp ignored the grant: %s", w.Body)
	}
}

type fakeWhoIs struct{}

func (fakeWhoIs) WhoIs(context.Context, string) (*apitype.WhoIsResponse, error) {
	return &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{Name: "laptop.example.ts.net."},
		UserProfile: &tailcfg.UserProfile{LoginName: "grace@example.com"},
	}, nil
}

func TestRouterPassesWhoIsToAPIAndMCP(t *testing.T) {
	f := newRouterFixture(t, proxiedEnv())
	r := f.router(t, fakeWhoIs{})
	w := wantStatus(t, r, call{path: "/api/whoami", headers: map[string]string{"X-Forwarded-For": "100.64.0.9"}}, http.StatusOK)
	if !strings.Contains(w.Body.String(), "grace@example.com") {
		t.Errorf("whoami = %s", w.Body)
	}
	c := mcpCall("whoami", `{}`, "")
	c.headers["X-Forwarded-For"] = "100.64.0.9"
	if w := wantStatus(t, r, c, http.StatusOK); !strings.Contains(w.Body.String(), "grace@example.com") {
		t.Errorf("mcp whoami = %s", w.Body)
	}
}

func TestRouterMiddleware(t *testing.T) {
	r := newRouterFixture(t, proxiedEnv()).router(t, nil)
	w := wantStatus(t, r, call{path: "/api/devices?tailnet=alpha", user: "ada@example.com", headers: map[string]string{"Accept-Encoding": "gzip"}}, http.StatusOK)
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Error("/api response not compressed")
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Error("CSP header missing")
	}
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "private") {
		t.Errorf("Cache-Control = %q", cc)
	}
	w = wantStatus(t, r, call{path: "/api/tailnets", user: "ada@example.com"}, http.StatusOK)
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Errorf("Cache-Control = %q", cc)
	}
	wantStatus(t, r, call{path: "/api/tailnets", user: "ada@example.com", headers: map[string]string{"Origin": "https://evil.example.com"}}, http.StatusForbidden)
}

func TestRouterRateLimitsPerForwardedClient(t *testing.T) {
	r := newRouterFixture(t, proxiedEnv()).router(t, nil)
	one := map[string]string{"X-Forwarded-For": "100.64.2.1"}
	limited := false
	for range 150 {
		// Anonymous requests count too: the limit runs before access checks.
		if do(r, call{path: "/api/whoami", headers: one}).Code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("/api is not rate limited")
	}
	wantStatus(t, r, call{path: "/api/whoami", user: "ada@example.com", headers: map[string]string{"X-Forwarded-For": "100.64.2.2"}}, http.StatusOK)
	wantStatus(t, r, call{path: "/health", headers: one}, http.StatusOK)
	c := mcpCall("whoami", `{}`, "ada@example.com")
	c.headers["X-Forwarded-For"] = "100.64.2.1"
	wantStatus(t, r, c, http.StatusOK) // separate budget
}

func TestRouterDefaults(t *testing.T) {
	r := newRouterFixture(t, nil).router(t, nil)
	wantStatus(t, r, call{path: "/api/devices?tailnet=alpha"}, http.StatusOK)
	wantStatus(t, r, call{path: "/api/audit/events?tailnet=alpha"}, http.StatusNotFound)
	if hasRoute(r, http.MethodPost, "/mcp") || hasRoute(r, http.MethodGet, "/metrics") {
		t.Error("/mcp or /metrics served by default")
	}
}

func TestRouterMetrics(t *testing.T) {
	env := proxiedEnv()
	env["TSFLOW_METRICS_ADDR"] = ":9090"
	f := newRouterFixture(t, env)
	m := metrics.New(metrics.Options{Version: "test", Registry: f.registry, Store: metrics.SQLiteStore(f.store)})
	side := newHandoff(newStartupGate("test"))
	r, err := newRouter(f.cfg, f.handlers, nil, m, side)
	if err != nil {
		t.Fatal(err)
	}
	if hasRoute(r, http.MethodGet, "/metrics") {
		t.Error("/metrics on the main port with a separate listener")
	}
	wantStatus(t, r, call{path: "/api/tailnets", user: "ada@example.com"}, http.StatusOK)
	wantStatus(t, r, mcpCall("whoami", `{}`, "ada@example.com"), http.StatusOK)
	body := wantStatus(t, side, call{path: "/metrics"}, http.StatusOK).Body.String()
	for _, want := range []string{`route="/api/tailnets"`, `tool="whoami"`} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %s", want)
		}
	}

	f.cfg.MetricsAddr = ":8080"
	r, err = newRouter(f.cfg, f.handlers, nil, m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := wantStatus(t, r, call{path: "/metrics"}, http.StatusOK); !strings.Contains(w.Body.String(), "tsflow_build_info") {
		t.Error("/metrics on the main port served no metrics")
	}
}

func TestRouterRejectsBadTrustedProxies(t *testing.T) {
	f := newRouterFixture(t, nil)
	f.cfg.TrustedProxies = "not-an-ip"
	if _, err := newRouter(f.cfg, f.handlers, nil, nil, nil); err == nil || !strings.HasPrefix(err.Error(), "Invalid trusted proxies: ") {
		t.Errorf("err = %v", err)
	}
}

func TestHealthRouterServesOnlyProbes(t *testing.T) {
	r := newHealthRouter(handlers.NewHandlers(nil, nil, nil, "test"))
	wantStatus(t, r, call{path: "/health"}, http.StatusOK)
	wantStatus(t, r, call{path: "/ready"}, http.StatusOK)
	wantStatus(t, r, call{path: "/api/tailnets"}, http.StatusNotFound)
}

func TestOpenAccessWhoIs(t *testing.T) {
	quietLogs(t)
	if who, lazy := openAccessWhoIs(&config.Config{}); who != nil || lazy != nil {
		t.Error("whois client with access off")
	}
	cfg := &config.Config{Access: config.Access{Enabled: true, Mode: config.AccessModeHeader, LocalWhoIs: "off"}}
	if who, lazy := openAccessWhoIs(cfg); who != nil || lazy != nil {
		t.Error("whois client with local whois off")
	}
	cfg.Access.Mode = config.AccessModeTsnet
	who, lazy := openAccessWhoIs(cfg)
	if who == nil || lazy == nil {
		t.Fatal("tsnet mode has no whois client")
	}
	if _, err := who.WhoIs(context.Background(), "100.64.0.9:1"); err == nil {
		t.Error("whois answered before tsnet was up")
	}
	lazy.Set(fakeWhoIs{})
	if resp, err := who.WhoIs(context.Background(), "100.64.0.9:1"); err != nil || resp.UserProfile.LoginName != "grace@example.com" {
		t.Errorf("whois = %v, %v", resp, err)
	}
}

func TestRouterChecksHost(t *testing.T) {
	foreign := map[string]string{"Host": "rebind.example.com"}
	r := newRouterFixture(t, map[string]string{"TSFLOW_MCP_ENABLED": "true"}).router(t, nil)
	wantStatus(t, r, call{path: "/api/tailnets", headers: foreign}, http.StatusMisdirectedRequest)
	wantStatus(t, r, call{path: "/", headers: foreign}, http.StatusMisdirectedRequest)
	for _, p := range []string{"/health", "/ready", "/api/health"} {
		wantStatus(t, r, call{path: p, headers: foreign}, http.StatusOK)
	}
	c := mcpCall("whoami", `{}`, "")
	c.headers["Host"] = "rebind.example.com"
	wantStatus(t, r, c, http.StatusMisdirectedRequest)

	// Over a real loopback connection the SDK's own check would refuse
	// this name.
	server := httptest.NewServer(r)
	defer server.Close()
	c = mcpCall("whoami", `{}`, "")
	req, _ := http.NewRequest(c.method, server.URL+c.path, strings.NewReader(c.body))
	req.Host = "tsflow.example.ts.net"
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("/mcp for a tailnet name over loopback = %d", resp.StatusCode)
	}

	r = newRouterFixture(t, map[string]string{"TSFLOW_ALLOWED_HOSTS": "rebind.example.com"}).router(t, nil)
	wantStatus(t, r, call{path: "/api/tailnets", headers: foreign}, http.StatusOK)

	env := proxiedEnv()
	r = newRouterFixture(t, env).router(t, nil)
	wantStatus(t, r, call{path: "/api/tailnets", user: "ada@example.com", headers: foreign}, http.StatusOK)
	env["TSFLOW_ALLOWED_HOSTS"] = "tsflow.example.com"
	r = newRouterFixture(t, env).router(t, nil)
	wantStatus(t, r, call{path: "/api/tailnets", user: "ada@example.com", headers: foreign}, http.StatusMisdirectedRequest)
	wantStatus(t, r, call{path: "/api/tailnets", user: "ada@example.com", headers: map[string]string{"Host": "tsflow.example.com"}}, http.StatusOK)
}

func TestRouterNoStoreOnIdentityAndRange(t *testing.T) {
	r := newRouterFixture(t, nil).router(t, nil)
	for _, p := range []string{"/api/whoami", "/api/flow-logs/range?tailnet=alpha"} {
		w := wantStatus(t, r, call{path: p}, http.StatusOK)
		if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
			t.Errorf("%s Cache-Control = %q", p, cc)
		}
	}
}

func TestRouterAuditWildcardViewer(t *testing.T) {
	env := proxiedEnv()
	env["TSFLOW_AUDIT_VIEWERS"] = "*"
	r := newRouterFixture(t, env).router(t, nil)
	wantStatus(t, r, call{path: "/api/audit/events?tailnet=alpha", user: "ada@example.com"}, http.StatusOK)
	wantStatus(t, r, call{path: "/api/audit/events?tailnet=alpha"}, http.StatusForbidden)
}
