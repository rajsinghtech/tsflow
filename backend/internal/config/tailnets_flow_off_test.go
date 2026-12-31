package config

import (
	"strings"
	"testing"
)

func TestTailnetFlowBackendOff(t *testing.T) {
	clearSingleTailnetEnv(t)
	t.Setenv("HOME_TAILSCALE_API_KEY", "key")

	specs, err := resolveFile(t, "tailnets.yaml", `
tailnets:
  - id: prod
    tailnet: prod.example.com
    api_key_env: HOME_TAILSCALE_API_KEY
  - id: sandbox
    tailnet: sandbox.example.com
    api_key_env: HOME_TAILSCALE_API_KEY
    flow_backend: "OFF"
    audit:
      backend: api
`)
	if err != nil {
		t.Fatal(err)
	}
	if specs[0].FlowBackend != "" || specs[1].FlowBackend != FlowBackendOff {
		t.Fatalf("flow backends = %q, %q", specs[0].FlowBackend, specs[1].FlowBackend)
	}
	// An object-store process default does not turn flows back on.
	if got := specs[1].ResolveFlow(FlowSource{Backend: FlowBackendGCS, Bucket: "flows"}).Backend; got != FlowBackendOff {
		t.Fatalf("resolved backend = %q, want off", got)
	}

	_, err = resolveFile(t, "bad.yaml", "tailnets:\n- {id: a, tailnet: a.example, api_key_env: HOME_TAILSCALE_API_KEY, flow_backend: off, bucket: flows}\n")
	if err == nil || !strings.Contains(err.Error(), "flow_backend off does not use") {
		t.Fatalf("error = %v, want the bucket rejected", err)
	}
}
