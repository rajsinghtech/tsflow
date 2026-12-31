package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func isolationConfig(t *testing.T, body string) *Config {
	t.Helper()
	clearAuthEnv(t)
	t.Setenv("GOOD_KEY", "good")
	path := filepath.Join(t.TempDir(), "tailnets.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := validConfig()
	cfg.TailnetsFile = path
	return cfg
}

const goodEntry = "- {id: good, tailnet: good.example, api_key_env: GOOD_KEY}\n"

func wifEntry(id, file string) string {
	return "- {id: " + id + ", tailnet: " + id + ".example, display_name: Lab, auth: {type: wif, client_id: c1, audience: aud1, id_token_file: " + file + "}}\n"
}

func TestIsolatedTailnetKeepsOthers(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	cfg := isolationConfig(t, goodEntry+wifEntry("lab", token))

	t.Setenv("TSFLOW_ISOLATE_TAILNET_FAILURES", "")
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "ID token file") {
		t.Fatalf("default must stay fatal, got %v", err)
	}

	t.Setenv("TSFLOW_ISOLATE_TAILNET_FAILURES", "true")
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	specs, err := cfg.ResolveTailnets()
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 2 || specs[0].SetupError != nil || specs[0].APIKey != "good" {
		t.Fatalf("specs = %+v", specs)
	}
	lab := specs[1]
	if lab.ID != "lab" || lab.Name != "lab.example" || lab.DisplayName != "Lab" || lab.AuthMode != TailscaleAuthWIF || lab.APIURL != cfg.TailscaleAPIURL {
		t.Fatalf("lab = %+v", lab)
	}
	if lab.SetupError == nil || !strings.Contains(lab.SetupError.Err.Error(), "ID token file") {
		t.Fatalf("setup error = %+v", lab.SetupError)
	}
	if _, err := lab.SetupError.Retry(); err == nil {
		t.Fatal("retry succeeded without the token")
	}
	if err := os.WriteFile(token, []byte(testJWT(time.Now().Add(time.Hour).Unix(), "aud1")), 0o600); err != nil {
		t.Fatal(err)
	}
	fixed, err := lab.SetupError.Retry()
	if err != nil || fixed.WIFIDTokenFile != token || fixed.SetupError != nil {
		t.Fatalf("retry = %+v, %v", fixed, err)
	}
}

func TestIsolationKeepsSharedErrorsFatal(t *testing.T) {
	t.Setenv("TSFLOW_ISOLATE_TAILNET_FAILURES", "true")
	missing := filepath.Join(t.TempDir(), "missing")
	for name, tc := range map[string]struct{ body, want string }{
		"all broken":    {wifEntry("a", missing) + wifEntry("b", missing), "no tailnet could be set up"},
		"missing id":    {goodEntry + "- {tailnet: x.example}\n", "missing id"},
		"duplicate id":  {goodEntry + wifEntry("good", missing), "duplicate tailnet id"},
		"unknown field": {goodEntry + "- {id: x, tailnet: x, nope: 1}\n", "unknown field"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := isolationConfig(t, tc.body).ResolveTailnets(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	cfg := isolationConfig(t, goodEntry)
	t.Setenv("TSFLOW_ISOLATE_TAILNET_FAILURES", "maybe")
	if err := cfg.Validate(); err == nil {
		t.Fatal("invalid flag accepted")
	}
}
