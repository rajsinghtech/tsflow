package access

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"tailscale.com/client/tailscale/apitype"
)

func grantConfig(t *testing.T, grants, planeHeader string) config.Access {
	t.Helper()
	cfg := &config.Config{
		TailscaleAPIKey: "key",
		TailscaleAPIURL: "https://api.tailscale.com",
		Port:            "8080",
		PollInterval:    "5m",
		InitialBackfill: "6h",
		Access: config.Access{
			Mode:           config.AccessModeHeader,
			TrustedProxies: "10.0.0.0/8",
			UserHeader:     "X-Tailscale-User",
			GroupsHeader:   "X-Tsflow-Groups",
			GroupGrantsRaw: grants,
			PlaneHeader:    planeHeader,
			ExtGrantsRaw:   "true",
			LocalWhoIs:     "off",
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	return cfg.Access
}

func grantRequest(headers map[string]string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

type grantCase struct {
	name    string
	headers map[string]string
	want    string // comma-joined tailnets, empty when denied
}

func runGrantCases(t *testing.T, cfg config.Access, cases []grantCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ident, err := Resolve(grantRequest(tc.headers), cfg, nil)
			if tc.want == "" {
				if err == nil {
					t.Fatalf("allowed %v, want denied", ident.Allow.TailnetIDs())
				}
				return
			}
			if err != nil {
				t.Fatalf("denied: %v", err)
			}
			if got := strings.Join(ident.Allow.TailnetIDs(), ","); got != tc.want {
				t.Fatalf("tailnets = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestLoginAndTagGrantKeys(t *testing.T) {
	cfg := grantConfig(t, `{
		"tag:bot": {"tailnets": ["alpha"]},
		"ada@example.com": {"tailnets": ["beta"]},
		"group:eng": {"tailnets": ["gamma"]},
		"staff": {"tailnets": ["gamma"]},
		"group:ops@example.com": {"tailnets": ["delta"]}
	}`, "")
	runGrantCases(t, cfg, []grantCase{
		{"tag without groups", map[string]string{"X-Tailscale-User": "tag:bot"}, "alpha"},
		{"other tag", map[string]string{"X-Tailscale-User": "tag:other"}, ""},
		{"login", map[string]string{"X-Tailscale-User": "ada@example.com"}, "beta"},
		{"login case", map[string]string{"X-Tailscale-User": "Ada@Example.com"}, "beta"},
		{"login and group union", map[string]string{"X-Tailscale-User": "ada@example.com", "X-Tsflow-Groups": "group:eng"}, "beta,gamma"},
		{"group only", map[string]string{"X-Tailscale-User": "bob@example.com", "X-Tsflow-Groups": "group:eng"}, "gamma"},
		{"bare login is not a group", map[string]string{"X-Tailscale-User": "staff"}, ""},
		{"group key is not a login", map[string]string{"X-Tailscale-User": "group:ops@example.com"}, ""},
		{"no login", map[string]string{}, ""},
	})

	untrusted := grantRequest(map[string]string{"X-Tailscale-User": "tag:bot"})
	untrusted.RemoteAddr = "203.0.113.1:1234"
	if _, err := Resolve(untrusted, cfg, nil); err == nil {
		t.Fatal("login from an untrusted peer was accepted")
	}
}

func TestLoginGrantKeyFromWhoIs(t *testing.T) {
	cfg := config.Access{
		Enabled:     true,
		ExtGrants:   true,
		Mode:        config.AccessModeTsnet,
		Autoscope:   config.AccessAutoscopeGroups,
		GroupGrants: map[string]config.Grant{"ada@example.com": {Tailnets: []string{"alpha"}}},
	}
	whois := &stubWhoIs{fn: func(string) (*apitype.WhoIsResponse, error) {
		return who("ada@example.com", "Ada", "ada.example.ts.net.", nil, nil), nil
	}}
	ident, err := Resolve(grantRequest(nil), cfg, whois)
	if err != nil || !ident.Allow.Permits("alpha") {
		t.Fatalf("ident = %+v, err = %v", ident, err)
	}
	if ident.DeviceScope == nil || strings.Join(ident.DeviceScope.Owners, ",") != "ada@example.com" {
		t.Fatalf("scope = %+v", ident.DeviceScope)
	}
	if len(ident.Groups) != 0 {
		t.Fatalf("login leaked into groups: %v", ident.Groups)
	}
}

func TestPlaneScopedGrants(t *testing.T) {
	cfg := grantConfig(t, `{
		"group:admins": {"tailnets": ["alpha", "beta"]},
		"ada@example.com": {"tailnets": ["alpha", "beta"]},
		"group:partners": {"tailnets": ["gamma"], "plane": "partner"}
	}`, "X-Plane")
	runGrantCases(t, cfg, []grantCase{
		{"default plane", map[string]string{"X-Tailscale-User": "ada@example.com"}, "alpha,beta"},
		{"partner group", map[string]string{"X-Plane": "partner", "X-Tailscale-User": "eve@example.org", "X-Tsflow-Groups": "group:partners"}, "gamma"},
		{"partner login collision", map[string]string{"X-Plane": "partner", "X-Tailscale-User": "ada@example.com"}, ""},
		{"partner group collision", map[string]string{"X-Plane": "partner", "X-Tailscale-User": "ada@example.com", "X-Tsflow-Groups": "group:admins,group:partners"}, "gamma"},
		{"partner grant on default plane", map[string]string{"X-Tailscale-User": "bob@example.com", "X-Tsflow-Groups": "group:partners"}, ""},
		{"unknown plane", map[string]string{"X-Plane": "other", "X-Tailscale-User": "ada@example.com"}, ""},
	})

	r := grantRequest(map[string]string{"X-Plane": "partner", "X-Tailscale-User": "eve@example.org", "X-Tsflow-Groups": "group:partners"})
	ident, err := Resolve(r, cfg, nil)
	if err != nil || ident.Plane != "partner" {
		t.Fatalf("plane = %q, err = %v", ident.Plane, err)
	}
	r.Header.Add("X-Plane", "partner")
	if _, err := Resolve(r, cfg, nil); err == nil {
		t.Fatal("two plane headers were accepted")
	}
}

func TestDefaultGrant(t *testing.T) {
	cfg := grantConfig(t, `{
		"*": {"tailnets": ["alpha"]},
		"group:admins": {"tailnets": ["beta"]},
		"tag:bot": {"tailnets": ["gamma"]},
		"group:partners": {"tailnets": ["delta"], "plane": "partner"}
	}`, "X-Plane")
	runGrantCases(t, cfg, []grantCase{
		{"person", map[string]string{"X-Tailscale-User": "bob@example.com"}, "alpha"},
		{"union with group", map[string]string{"X-Tailscale-User": "bob@example.com", "X-Tsflow-Groups": "group:admins"}, "alpha,beta"},
		{"granted tag gets only its own", map[string]string{"X-Tailscale-User": "tag:bot"}, "gamma"},
		{"other tag", map[string]string{"X-Tailscale-User": "tag:other"}, ""},
		{"tag naming the default key", map[string]string{"X-Tailscale-User": "tag:other", "X-Tsflow-Groups": "*"}, ""},
		{"bare login", map[string]string{"X-Tailscale-User": "tagged-devices"}, ""},
		{"no login", map[string]string{}, ""},
		{"partner person", map[string]string{"X-Plane": "partner", "X-Tailscale-User": "bob@example.com"}, ""},
		{"partner group gets only its own", map[string]string{"X-Plane": "partner", "X-Tailscale-User": "bob@example.com", "X-Tsflow-Groups": "group:partners"}, "delta"},
	})
}

func TestDefaultGrantFromWhoIs(t *testing.T) {
	cfg := config.Access{
		Enabled:     true,
		ExtGrants:   true,
		Mode:        config.AccessModeTsnet,
		Autoscope:   config.AccessAutoscopeGroups,
		GroupGrants: map[string]config.Grant{"*": {Tailnets: []string{"alpha"}}},
	}
	resp := who("bob@example.com", "Bob", "bob.example.ts.net.", nil, nil)
	whois := &stubWhoIs{fn: func(string) (*apitype.WhoIsResponse, error) { return resp, nil }}
	ident, err := Resolve(grantRequest(nil), cfg, whois)
	if err != nil || !ident.Allow.Permits("alpha") {
		t.Fatalf("ident = %+v, err = %v", ident, err)
	}
	if len(ident.DeviceScope.Tags) != 0 {
		t.Fatalf("default grant became a device tag: %v", ident.DeviceScope.Tags)
	}
	resp.Node.Tags = []string{"tag:bot"}
	if _, err := Resolve(grantRequest(nil), cfg, whois); err == nil {
		t.Fatal("tagged node got the default grant")
	}
}

func TestTagGrantKeyFromWhoIs(t *testing.T) {
	cfg := config.Access{
		Enabled:     true,
		ExtGrants:   true,
		Mode:        config.AccessModeTsnet,
		Autoscope:   config.AccessAutoscopeGroups,
		GroupGrants: map[string]config.Grant{"tag:bot": {Tailnets: []string{"alpha"}}, "group:eng": {Tailnets: []string{"beta"}}},
	}
	resp := who("tagged-devices", "Tagged Devices", "bot.example.ts.net.", nil, nil)
	resp.Node.Tags = []string{"tag:bot"}
	whois := &stubWhoIs{fn: func(string) (*apitype.WhoIsResponse, error) { return resp, nil }}
	ident, err := Resolve(grantRequest(nil), cfg, whois)
	if err != nil || strings.Join(ident.Allow.TailnetIDs(), ",") != "alpha" {
		t.Fatalf("ident = %+v, err = %v", ident, err)
	}
	if strings.Join(ident.DeviceScope.Tags, ",") != "tag:bot" {
		t.Fatalf("scope = %+v", ident.DeviceScope)
	}
	resp.Node.Tags = []string{"tag:other", "group:eng"}
	if _, err := Resolve(grantRequest(nil), cfg, whois); err == nil {
		t.Fatal("unmapped tag was allowed")
	}
}

func TestExtendedGrantsOffKeepsGroupMatching(t *testing.T) {
	cfg := grantConfig(t, `{
		"*": {"tailnets": ["alpha"]},
		"tag:bot": {"tailnets": ["beta"]},
		"ada@example.com": {"tailnets": ["gamma"]}
	}`, "")
	cfg.ExtGrants = false
	runGrantCases(t, cfg, []grantCase{
		{"login key", map[string]string{"X-Tailscale-User": "ada@example.com"}, ""},
		{"tag key", map[string]string{"X-Tailscale-User": "tag:bot"}, ""},
		{"default key", map[string]string{"X-Tailscale-User": "bob@example.com"}, ""},
		{"login key as a group", map[string]string{"X-Tailscale-User": "bob@example.com", "X-Tsflow-Groups": "ada@example.com"}, "gamma"},
		{"star as a group", map[string]string{"X-Tailscale-User": "tag:other", "X-Tsflow-Groups": "*"}, "alpha"},
	})

	cfg.Mode = config.AccessModeTsnet
	resp := who("tagged-devices", "Tagged Devices", "bot.example.ts.net.", nil, nil)
	resp.Node.Tags = []string{"tag:bot"}
	whois := &stubWhoIs{fn: func(string) (*apitype.WhoIsResponse, error) { return resp, nil }}
	if _, err := Resolve(grantRequest(nil), cfg, whois); err == nil {
		t.Fatal("node tag matched with extended grants off")
	}
	resp = who("ada@example.com", "Ada", "ada.example.ts.net.", nil, nil)
	if _, err := Resolve(grantRequest(nil), cfg, whois); err == nil {
		t.Fatal("login matched with extended grants off")
	}
	resp = who("ada@example.com", "Ada", "ada.example.ts.net.", []string{"*"}, nil)
	cfg.Autoscope = config.AccessAutoscopeGroups
	ident, err := Resolve(grantRequest(nil), cfg, whois)
	if err != nil || ident.ExtendedGrants || len(ident.DeviceScope.Owners) != 0 {
		t.Fatalf("ident = %+v, err = %v", ident, err)
	}
}
