package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
)

func TestStorageDefaults(t *testing.T) {
	entry := func(id, extra string) string {
		return "- {id: " + id + ", tailnet: " + id + ".example.com, api_key_env: SRC_KEY" + extra + "}\n"
	}
	gcs := env("TSFLOW_FLOW_BACKEND", "gcs")
	shared := with(gcs, "TSFLOW_S3_BUCKET", "example-logs")
	audit := env("TSFLOW_AUDIT_ENABLED", "true", "TSFLOW_AUDIT_VIEWERS", "*", "TSFLOW_AUDIT_BACKEND", "gcs", "TSFLOW_AUDIT_BUCKET", "example-audit")
	static := env("TSFLOW_S3_ENDPOINT", "https://storage.googleapis.com", "TSFLOW_S3_ACCESS_KEY_ID", "a", "TSFLOW_S3_SECRET_ACCESS_KEY", "s")
	aws := env("TSFLOW_S3_AUTH", "aws_default", "AWS_REGION", "us-east-1", "TSFLOW_S3_BUCKET", "example-logs")
	for _, tc := range []struct {
		name string
		env  map[string]string
		file string
		want string
	}{
		{name: "gcs needs bucket", env: gcs, want: "requires TSFLOW_S3_BUCKET"},
		{name: "aws needs bucket", env: env("TSFLOW_S3_AUTH", "aws_default", "AWS_REGION", "us-east-1"), want: "requires TSFLOW_S3_BUCKET"},
		{name: "gcs interop needs bucket", env: static, want: "TSFLOW_S3_BUCKET is required"},
		{name: "static aws needs bucket", env: with(static, "TSFLOW_S3_ENDPOINT", "https://s3.us-east-1.amazonaws.com"), want: "TSFLOW_S3_BUCKET is required"},
		{name: "self-hosted default bucket", env: with(static, "TSFLOW_S3_ENDPOINT", "https://s3.example.com")},
		{name: "entry on aws needs bucket", env: with(static, "TSFLOW_S3_ENDPOINT", "https://s3.example.com"), file: entry("a", ", endpoint: https://s3.amazonaws.com"), want: "requires a bucket"},
		{name: "shared aws source", env: aws, file: entry("a", "") + entry("b", ", endpoint: https://s3.us-east-1.amazonaws.com/"), want: "same bucket and prefix"},
		{name: "shared gcs source", env: audit, file: entry("a", ", audit: {}") + entry("b", ", audit: {backend: s3, endpoint: https://storage.googleapis.com}"), want: "same bucket and prefix"},
		{name: "shared self-hosted source", env: with(static, "TSFLOW_S3_ENDPOINT", "https://s3.example.com"), file: entry("a", "") + entry("b", ", endpoint: https://S3.example.com:443"), want: "same bucket and prefix"},
		{name: "explicit default name", env: with(gcs, "TSFLOW_S3_BUCKET", "tailscale-logs")},
		{name: "entry needs bucket", env: gcs, file: entry("a", ""), want: "needs a bucket"},
		{name: "entry gcs needs bucket", file: entry("a", ", flow_backend: gcs"), want: "requires a bucket"},
		{name: "entry bucket", env: gcs, file: entry("a", ", bucket: example-a")},
		{name: "shared source", env: shared, file: entry("a", "") + entry("b", ", prefix: /network"), want: "same bucket and prefix"},
		{name: "separate prefixes", env: shared, file: entry("a", "") + entry("b", ", prefix: b/")},
		{name: "api entries", file: entry("a", "") + entry("b", "")},
		{name: "shared audit", env: audit, file: entry("a", ", audit: {}") + entry("b", ", audit: {}"), want: "same bucket and prefix"},
		{name: "separate audit", env: audit, file: entry("a", ", audit: {}") + entry("b", ", audit: {prefix: b/}")},
		{name: "short retention", env: env("TSFLOW_RETENTION", "30m"), want: "at least 1h"},
		{name: "short entry retention", file: entry("a", ", retention: 30m"), want: "at least 1h"},
		{name: "day retention", env: env("TSFLOW_RETENTION", "30d", "TSFLOW_INITIAL_BACKFILL", "2d")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearCompatEnv(t)
			t.Setenv("TSFLOW_AUDIT_BACKEND", "")
			t.Setenv("TSFLOW_AUDIT_BUCKET", "")
			if tc.file != "" {
				path := filepath.Join(t.TempDir(), "tailnets.yaml")
				if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("SRC_KEY", "k")
				t.Setenv("TSFLOW_TAILNETS_FILE", path)
			} else {
				t.Setenv("TAILSCALE_API_KEY", "k")
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			err := config.Load().Validate()
			if tc.want == "" && err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	if d, err := config.ParseRetention("30d"); err != nil || d != 720*time.Hour {
		t.Errorf("30d = %v, %v", d, err)
	}
}
