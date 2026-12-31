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
}

// isolatedSpec stands in for an entry that failed to resolve. It carries no
// credentials. An entry without a usable id cannot be isolated.
func (e tailnetFileEntry) isolatedSpec(index int, global *Config, cause error) (TailnetSpec, bool) {
	id := strings.TrimSpace(e.ID)
	if id == "" || strings.ContainsAny(id, " \t\r\n") {
		return TailnetSpec{}, false
	}
	name := strings.TrimSpace(e.Tailnet)
	if name == "" {
		name = id
	}
	apiURL := strings.TrimSpace(e.APIURL)
	if apiURL == "" && global != nil {
		apiURL = global.TailscaleAPIURL
	}
	spec := TailnetSpec{ID: id, Name: name, APIURL: apiURL}
	if e.Auth != nil {
		spec.AuthMode = strings.ToLower(strings.TrimSpace(e.Auth.Type))
	}
	// Keep the flow fields so status names the intended backend. finish
	// returns nothing on error, so fill them in here.
	where := fmt.Sprintf("tailnet %q", id)
	spec.S3Prefix, _ = e.resolvedPrefix(where)
	spec.DisplayName = strings.TrimSpace(e.DisplayName)
	spec.FlowBackend = strings.ToLower(strings.TrimSpace(e.FlowBackend))
	spec.Bucket = strings.TrimSpace(e.Bucket)
	spec.Region = strings.TrimSpace(e.Region)
	spec.Endpoint = strings.TrimSpace(e.Endpoint)
	spec.ObjectStoreAuth = strings.ToLower(strings.TrimSpace(e.ObjectStoreAuth))
	spec.RoleARN = strings.TrimSpace(e.RoleARN)
	spec.WebIdentityTokenFile = strings.TrimSpace(e.WebIdentityTokenFile)
	spec.Audit = e.Audit
	spec.SetupError = &TailnetSetupError{
		Err:   cause,
		Retry: func() (TailnetSpec, error) { return e.resolve(index, global) },
	}
	return spec, true
}
