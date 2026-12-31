package config

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

func TestGrantMapUseValidation(t *testing.T) {
	const limited = `{"group:eng":{"tailnets":["lab"]}}`
	const planed = `{"group:eng":{"tailnets":["lab"]},"group:partners":{"tailnets":["lab"],"plane":"partner"}}`
	tests := []struct {
		name   string
		mutate func(*Access)
		want   string
	}{
		{"identity with limited map", func(a *Access) { a.Grants = "identity" }, "would ignore the tailnet limit for group:eng"},
		{"identity with unlimited map", func(a *Access) { a.Grants = "identity"; a.GroupGrantsRaw = `{"group:eng":{}}` }, ""},
		{"plane without header", func(a *Access) { a.GroupGrantsRaw = planed }, "requires TSFLOW_ACCESS_PLANE_HEADER"},
		{"empty plane", func(a *Access) { a.GroupGrantsRaw = `{"group:eng":{"plane":" "}}` }, "plane must be non-empty"},
		{"plane ok", func(a *Access) { a.GroupGrantsRaw = planed; a.PlaneHeader = "X-Plane" }, ""},
		{"plane with auto whois", func(a *Access) { a.PlaneHeader = "X-Plane"; a.LocalWhoIs = "" }, "LOCAL_WHOIS=off"},
		{"plane with capability", func(a *Access) { a.PlaneHeader = "X-Plane"; a.Capability = "example.com/cap/tsflow" }, "cannot be combined"},
		{"plane with identity", func(a *Access) { a.PlaneHeader = "X-Plane"; a.Grants = "identity" }, "TSFLOW_ACCESS_GRANTS=required"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := accessBase()
			cfg.Access = Access{Mode: "header", TrustedProxies: "10.0.0.0/8", GroupsHeader: "X-Groups", GroupGrantsRaw: limited, LocalWhoIs: "off", ExtGrantsRaw: "true"}
			tc.mutate(&cfg.Access)
			err := cfg.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want mention %q", err, tc.want)
			}
		})
	}
}

func TestPlaneOnlyInGrantMap(t *testing.T) {
	if _, err := ParseGrant([]byte(`{"plane":"partner"}`)); err == nil {
		t.Fatal("capability grant accepted a plane")
	}
	grants, err := ParseGrantMap([]byte(`{"a":{"tailnets":["*"],"plane":"partner"},"b":{"plane":"partner"}}`))
	if err != nil {
		t.Fatal(err)
	}
	for key, g := range grants {
		if !g.All || g.Plane != "partner" {
			t.Fatalf("%s = %+v", key, g)
		}
	}
}

func TestLoadPlaneHeaderFromEnv(t *testing.T) {
	t.Setenv("TSFLOW_ACCESS_EXTENDED_GRANTS", " true ")
	if got := (&Config{}).loadAccess().ExtGrantsRaw; got != "true" {
		t.Fatalf("ExtGrantsRaw = %q", got)
	}
	t.Setenv("TSFLOW_ACCESS_PLANE_HEADER", " X-Plane ")
	if got := (&Config{}).loadAccess().PlaneHeader; got != "X-Plane" {
		t.Fatalf("PlaneHeader = %q", got)
	}
}

func TestDefaultGrantRejectsPlane(t *testing.T) {
	cfg := accessBase()
	cfg.Access = Access{Mode: "header", TrustedProxies: "10.0.0.0/8", GroupsHeader: "X-Groups", PlaneHeader: "X-Plane", LocalWhoIs: "off", ExtGrantsRaw: "true",
		GroupGrantsRaw: `{"*":{"tailnets":["lab"],"plane":"partner"}}`}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "default plane only") {
		t.Fatalf("Validate() = %v", err)
	}
}

func TestExtendedGrantsOff(t *testing.T) {
	var buf bytes.Buffer
	original := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(original) })

	base := Access{Mode: "header", TrustedProxies: "10.0.0.0/8", GroupsHeader: "X-Groups", LocalWhoIs: "off",
		GroupGrantsRaw: `{"group:eng":{"tailnets":["lab"]}}`}
	validate := func(mutate func(*Access)) error {
		buf.Reset()
		cfg := accessBase()
		cfg.Access = base
		mutate(&cfg.Access)
		return cfg.Validate()
	}

	if err := validate(func(*Access) {}); err != nil || buf.Len() != 0 {
		t.Fatalf("plain map: err = %v, log = %q", err, buf.String())
	}
	if err := validate(func(a *Access) { a.Grants = "identity" }); err != nil || !strings.Contains(buf.String(), "ignores the tailnet limits") {
		t.Fatalf("identity with limited map: err = %v, log = %q", err, buf.String())
	}
	if err := validate(func(a *Access) { a.GroupGrantsRaw = `{"ada@example.com":{}}` }); err != nil || !strings.Contains(buf.String(), "TSFLOW_ACCESS_EXTENDED_GRANTS=true") {
		t.Fatalf("login key: err = %v, log = %q", err, buf.String())
	}
	for want, mutate := range map[string]func(*Access){
		"requires TSFLOW_ACCESS_EXTENDED_GRANTS=true": func(a *Access) { a.PlaneHeader = "X-Plane" },
		"must be true or false":                       func(a *Access) { a.ExtGrantsRaw = "maybe" },
		"requires a group grant map": func(a *Access) {
			a.ExtGrantsRaw, a.GroupsHeader, a.GroupGrantsRaw, a.Grants = "true", "", "", "identity"
		},
	} {
		if err := validate(mutate); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("Validate() = %v, want mention %q", err, want)
		}
	}
}
