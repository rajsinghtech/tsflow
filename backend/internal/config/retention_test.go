package config

import (
	"strings"
	"testing"
	"time"
)

func TestTailnetRetentionAndBackfill(t *testing.T) {
	clearSingleTailnetEnv(t)
	t.Setenv("HOME_TAILSCALE_API_KEY", "key")
	entry := "- id: a\n  tailnet: a.example.com\n  api_key_env: HOME_TAILSCALE_API_KEY\n"

	specs, err := resolveFile(t, "t.yaml", entry+"  retention: 30d\n  initial_backfill: 2h\n"+
		"- id: b\n  tailnet: b.example.com\n  auth: {type: api_key, api_key_env: HOME_TAILSCALE_API_KEY}\n  retention: 0\n"+
		"- id: c\n  tailnet: c.example.com\n  api_key_env: HOME_TAILSCALE_API_KEY\n")
	if err != nil {
		t.Fatal(err)
	}
	if a := specs[0]; a.Retention == nil || *a.Retention != 720*time.Hour || a.InitialBackfill == nil || *a.InitialBackfill != 2*time.Hour {
		t.Errorf("a = %v %v", a.Retention, a.InitialBackfill)
	}
	if b := specs[1]; b.Retention == nil || *b.Retention != 0 || b.InitialBackfill != nil {
		t.Errorf("b = %v %v", b.Retention, b.InitialBackfill)
	}
	if c := specs[2]; c.Retention != nil || c.InitialBackfill != nil {
		t.Errorf("c = %v %v, want inherited", c.Retention, c.InitialBackfill)
	}

	specs, err = resolveFile(t, "t.json", `[{"id":"a","tailnet":"a.example.com","api_key_env":"HOME_TAILSCALE_API_KEY","retention":0,"initial_backfill":"1d"}]`)
	if err != nil {
		t.Fatal(err)
	}
	if *specs[0].Retention != 0 || *specs[0].InitialBackfill != 24*time.Hour {
		t.Errorf("json = %v %v", *specs[0].Retention, *specs[0].InitialBackfill)
	}

	for field, want := range map[string]string{
		"retention: soon":          "retention",
		"retention: -1h":           "retention",
		"retention: 96":            "retention",
		"retention: 999999999d":    "retention",
		"initial_backfill: 0":      "initial_backfill",
		"initial_backfill: [1h]":   "initial_backfill",
		"initial_backfill: -2d":    "initial_backfill",
		"initial_backfill: true":   "initial_backfill",
		"retention: {days: three}": "retention",
	} {
		if _, err := resolveFile(t, "t.yaml", entry+"  "+field+"\n"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", field, err)
		}
	}
}
