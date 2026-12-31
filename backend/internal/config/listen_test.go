package config

import (
	"strings"
	"testing"
)

func TestListenHost(t *testing.T) {
	header := func(proxies string) Access {
		return Access{Mode: AccessModeHeader, TrustedProxies: proxies, Capability: "example.com/cap/tsflow"}
	}
	for _, tc := range []struct {
		name    string
		addr    string
		access  Access
		hosts   string
		want    string
		exposed bool
		checks  bool
	}{
		{name: "default", want: "127.0.0.1:8080", checks: true},
		{name: "explicit", addr: "0.0.0.0", want: "0.0.0.0:8080", exposed: true, checks: true},
		{name: "localhost", addr: "localhost", want: "127.0.0.1:8080", checks: true},
		{name: "ipv6", addr: "[::1]", want: "[::1]:8080", checks: true},
		{name: "local proxy", access: header("127.0.0.1/32,::1"), want: "127.0.0.1:8080"},
		{name: "local ipv6 proxy", access: header("::1/128"), want: "[::1]:8080"},
		{name: "remote proxy", access: header("100.64.0.5"), want: "0.0.0.0:8080"},
		{name: "remote proxy overridden", addr: "100.64.0.6", access: header("100.64.0.5"), hosts: "tsflow.example.com", want: "100.64.0.6:8080", checks: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := keyedConfig()
			cfg.Port, cfg.ListenAddr, cfg.Access, cfg.AllowedHostsRaw = "8080", tc.addr, tc.access, tc.hosts
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			if got := cfg.ListenAddress(cfg.Port); got != tc.want {
				t.Errorf("listen = %s, want %s", got, tc.want)
			}
			if cfg.ExposedWithoutAuth() != tc.exposed || cfg.ChecksHost() != tc.checks {
				t.Errorf("exposed=%v checks=%v", cfg.ExposedWithoutAuth(), cfg.ChecksHost())
			}
		})
	}
	if cfg := (&Config{TsnetServe: true}); !cfg.ExposedWithoutAuth() {
		t.Error("tsnet without access control not reported as exposed")
	}
}

func TestListenValidation(t *testing.T) {
	for want, edit := range map[string]func(*Config){
		"TSFLOW_LISTEN_ADDR":   func(c *Config) { c.ListenAddr = "127.0.0.1:9000" },
		"TSFLOW_ALLOWED_HOSTS": func(c *Config) { c.AllowedHostsRaw = "https://tsflow.example.com" },
		"ALLOWED_CORS_ORIGINS": func(c *Config) { c.AllowedCORSOrigins = []string{"*"} },
	} {
		cfg := keyedConfig()
		edit(cfg)
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", want, err)
		}
	}
}

func keyedConfig() *Config {
	cfg := validConfig()
	cfg.TailscaleAPIKey = "key"
	return cfg
}

func TestListenExtras(t *testing.T) {
	cfg := keyedConfig()
	cfg.Port = "8080"
	cfg.Access = Access{Mode: AccessModeHeader, TrustedProxies: "127.0.0.1,::1", Capability: "example.com/cap/tsflow"}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.ExtraListenAddress("8080"); got != "[::1]:8080" {
		t.Errorf("extra = %q", got)
	}
	cfg.ListenAddr = "127.0.0.1"
	if got := cfg.ExtraListenAddress("8080"); got != "" {
		t.Errorf("extra with explicit address = %q", got)
	}

	if w := (&Config{TsnetServe: true}).ExposureWarning(); !strings.Contains(w, "TSFLOW_ACCESS_CAPABILITY") {
		t.Errorf("tsnet warning = %q", w)
	}
	if w := (&Config{ListenAddr: "0.0.0.0", Port: "8080"}).ExposureWarning(); !strings.Contains(w, "0.0.0.0:8080") || !strings.Contains(w, "TSFLOW_ACCESS_MODE=header") {
		t.Errorf("warning = %q", w)
	}
	if w := (&Config{}).ExposureWarning(); w != "" {
		t.Errorf("loopback warning = %q", w)
	}
}

func TestExactOrigin(t *testing.T) {
	for origin, want := range map[string]bool{
		"https://app.example.com":      true,
		"http://localhost:3000":        true,
		"http://[::1]:3000":            true,
		"*":                            false,
		"https://*.example.com":        false,
		"/https?://.+/":                false,
		"/https://app.example.com/i":   false,
		"https://app.example.com/":     false,
		"https://app.example.com/path": false,
		"app.example.com":              false,
		"https://":                     false,
	} {
		if exactOrigin(origin) != want {
			t.Errorf("exactOrigin(%q) != %v", origin, want)
		}
	}
}
