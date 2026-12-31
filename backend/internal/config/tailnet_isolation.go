package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// LoadIsolateTailnetFailures reports whether TSFLOW_ISOLATE_TAILNET_FAILURES
// lets tsflow start when one entry of the tailnets file cannot be set up.
func LoadIsolateTailnetFailures() (bool, error) {
	raw := strings.TrimSpace(os.Getenv("TSFLOW_ISOLATE_TAILNET_FAILURES"))
	if raw == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("TSFLOW_ISOLATE_TAILNET_FAILURES must be true or false, got %q", raw)
	}
	return on, nil
}

// TailnetSetupError is why one entry of the tailnets file could not be
// resolved. Retry resolves the same entry again, rereading its files.
type TailnetSetupError struct {
	Err   error
	Retry func() (TailnetSpec, error)
	// SettingsUnknown means the entry's settings apart from its API
	// credentials did not resolve either, so the spec lacks them.
	SettingsUnknown bool
}

// isolatedSpec stands in for an entry that failed to resolve. It carries no
// credentials. An entry without a usable id cannot be isolated.
func (e tailnetFileEntry) isolatedSpec(index int, global *Config, cause error) (TailnetSpec, bool) {
	id := strings.TrimSpace(e.ID)
	if id == "" || strings.ContainsAny(id, " \t\r\n") {
		return TailnetSpec{}, false
	}
	failure := &TailnetSetupError{
		Err:   cause,
		Retry: func() (TailnetSpec, error) { return e.resolve(index, global) },
	}
	spec, err := e.resolveSettings(index, global)
	if err != nil {
		failure.SettingsUnknown = true
		spec = TailnetSpec{
			ID:          id,
			Name:        strings.TrimSpace(e.Tailnet),
			DisplayName: strings.TrimSpace(e.DisplayName),
			FlowBackend: strings.ToLower(strings.TrimSpace(e.FlowBackend)),
			Audit:       e.Audit,
		}
		if spec.Name == "" {
			spec.Name = id
		}
		if global != nil {
			spec.APIURL = global.TailscaleAPIURL
		}
	}
	spec.SetupError = failure
	spec.APIKey, spec.OAuthClientID, spec.OAuthClientSecret = "", "", ""
	spec.WIFClientID, spec.WIFAudience, spec.WIFIDToken, spec.WIFIDTokenFile = "", "", "", ""
	spec.AuthMode = ""
	if e.Auth != nil {
		spec.AuthMode = strings.ToLower(strings.TrimSpace(e.Auth.Type))
	}
	return spec, true
}

// resolveSettings runs a copy of the entry through the normal resolution
// with stand-in credentials, so every other setting the entry has is copied
// and checked the usual way.
func (e tailnetFileEntry) resolveSettings(index int, global *Config) (TailnetSpec, error) {
	probe := e
	probe.APIKeyEnv, probe.APIKeyFile = "", ""
	probe.OAuthClientIDEnv, probe.OAuthClientIDFile = "", ""
	probe.OAuthClientSecretEnv, probe.OAuthClientSecretFile = "", ""
	// Audience-only workload identity validates without reading anything.
	probe.Auth = &tailnetAuthBlock{Type: TailscaleAuthWIF, ClientID: "unset", Audience: "unset"}
	spec, err := probe.resolve(index, global)
	file := strings.TrimSpace(probe.WebIdentityTokenFile)
	if err == nil || file == "" || readNonEmptyFile("", file) == nil {
		return spec, err
	}
	// An unreadable web identity token file is a missing credential. Probe
	// again without it; only an aws_default source reads that file.
	probe.WebIdentityTokenFile = ""
	waived, waivedErr := probe.resolve(index, global)
	if waivedErr != nil || global == nil {
		return spec, err
	}
	base, baseErr := global.processFlowSource()
	if flow := waived.ResolveFlow(base); baseErr != nil || flow.Backend != FlowBackendS3 || flow.Auth != ObjectStoreAuthAWSDefault {
		return spec, err
	}
	waived.WebIdentityTokenFile = file
	return waived, nil
}
