package config_test

import (
	"strings"
	"testing"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
)

func TestStrictConfig(t *testing.T) {
	header := env("TSFLOW_ACCESS_MODE", "header", "TSFLOW_ACCESS_TRUSTED_PROXIES", "127.0.0.1", "TSFLOW_ACCESS_CAPABILITY", "example.com/cap/tsflow")
	oauth := env("TAILSCALE_OAUTH_CLIENT_ID", "id", "TAILSCALE_OAUTH_CLIENT_SECRET", "secret", "TSFLOW_SERVE", "true")
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"viewers without access", env("TSFLOW_AUDIT_ENABLED", "true", "TSFLOW_AUDIT_VIEWERS", "ada@example.com"), "needs access control"},
		{"audit open by accident", env("TSFLOW_AUDIT_ENABLED", "true"), "TSFLOW_AUDIT_VIEWERS=*"},
		{"audit open on purpose", env("TSFLOW_AUDIT_ENABLED", "true", "TSFLOW_AUDIT_VIEWERS", "*"), ""},
		{"mixed wildcard", env("TSFLOW_AUDIT_VIEWERS", "*,ada@example.com"), "cannot be combined"},
		{"audit with access", with(header, "TSFLOW_AUDIT_ENABLED", "true", "TSFLOW_AUDIT_VIEWERS", "ada@example.com"), ""},
		{"audit off", env("TSFLOW_AUDIT_ENABLED", "false"), ""},
		{"bad audit value", env("TSFLOW_AUDIT_ENABLED", "maybe"), "TSFLOW_AUDIT_ENABLED"},
		{"bad access log", env("TSFLOW_ACCESS_LOG", "yes"), "TSFLOW_ACCESS_LOG"},
		{"required alone", env("TSFLOW_ACCESS_GRANTS", "required"), "access control requires"},
		{"bad bool", env("TSFLOW_SERVE", "yes"), "TSFLOW_SERVE must be true or false"},
		{"bad mcp bool", env("TSFLOW_MCP_ENABLED", "on"), "TSFLOW_MCP_ENABLED"},
		{"everyone trusted", with(header, "TSFLOW_ACCESS_TRUSTED_PROXIES", "0.0.0.0/0"), "trusts every address"},
		{"everyone trusted v6", with(header, "TSFLOW_ACCESS_TRUSTED_PROXIES", "::/0"), "trusts every address"},
		{"shared metrics with access", with(header, "TSFLOW_METRICS_ADDR", ":8080"), "cannot share PORT"},
		{"bare shared metrics with access", with(header, "TSFLOW_METRICS_ADDR", "8080"), "cannot share PORT"},
		{"plain http api", env("TAILSCALE_API_URL", "http://api.example.com"), "must use https"},
		{"plain http localhost", env("TAILSCALE_API_URL", "http://localhost:9000"), ""},
		{"tsnet oauth without tags", oauth, "TSFLOW_TAGS"},
		{"tsnet auth key", env("TSFLOW_SERVE", "true", "TS_AUTHKEY", "tskey-auth-x"), ""},
		{"tsnet secret as auth key", env("TSFLOW_SERVE", "true", "TS_AUTHKEY", "tskey-client-x"), "TSFLOW_TAGS"},
		{"tsnet separate secret", env("TSFLOW_SERVE", "true", "TS_CLIENT_SECRET", "s", "TSFLOW_TAGS", "tag:tsflow"), ""},
		{"tsnet two credentials", env("TSFLOW_SERVE", "true", "TS_AUTHKEY", "k", "TS_CLIENT_SECRET", "s"), "only one of"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearCompatEnv(t)
			t.Setenv("TAILSCALE_API_KEY", "k")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			cfg := config.Load()
			err := cfg.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				if err := cfg.Validate(); err != nil {
					t.Fatalf("second Validate: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestConfigWarnings(t *testing.T) {
	clearCompatEnv(t)
	for k, v := range env("TAILSCALE_API_KEY", "k", "TSFLOW_ACCESS_MODE", "header", "TSFLOW_ACCESS_TRUSTED_PROXIES", "100.64.0.0/10,100.64.0.1", "TSFLOW_ACCESS_CAPABILITY", "example.com/cap/tsflow") {
		t.Setenv(k, v)
	}
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	got := cfg.Warnings([]string{"TSFLOW_RETENTION=1h", "TSFLOW_ACESS_MODE=header", "TSFLOW_SERVICE_HOST=x", "TSFLOW_PORT_80_TCP=x", "TSFLOW_WEB_SERVICE_HOST=x", "TSFLOW_WEB_PORT=x", "HOME=/x"})
	if len(got) != 2 || !strings.Contains(got[0], "TSFLOW_ACESS_MODE") || !strings.Contains(got[1], "100.64.0.0/10") {
		t.Fatalf("warnings = %q", got)
	}
}
