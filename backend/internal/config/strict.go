package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
)

// AuditViewersAll in TSFLOW_AUDIT_VIEWERS lets every caller read audit data.
const AuditViewersAll = "*"

// validateAuditAccess refuses audit settings whose viewer list would be
// ignored, and audit data served openly without saying so.
func (c *Config) validateAuditAccess(tailnets []TailnetSpec) error {
	a, err := LoadAudit("")
	if err != nil {
		return err
	}
	if a.Enabled {
		if err := CheckDistinctAuditSources(tailnets, a.Default); err != nil {
			return err
		}
	}
	all := false
	for _, v := range a.Viewers {
		all = all || v == AuditViewersAll
	}
	switch {
	case all && len(a.Viewers) > 1:
		return errors.New(`TSFLOW_AUDIT_VIEWERS: "*" allows everyone and cannot be combined with other viewers`)
	case c.Access.Enabled || all:
		return nil
	case len(a.Viewers) > 0:
		return errors.New("TSFLOW_AUDIT_VIEWERS needs access control to identify viewers; turn it on with TSFLOW_ACCESS_CAPABILITY or TSFLOW_ACCESS_MODE")
	case a.Enabled:
		return errors.New(`TSFLOW_AUDIT_ENABLED needs access control; turn it on and list TSFLOW_AUDIT_VIEWERS, or set TSFLOW_AUDIT_VIEWERS=* to let everyone who can reach tsflow read audit logs`)
	}
	return nil
}

// requireSecureAPIURL keeps API credentials off plain HTTP, except to a
// stub on this machine.
func requireSecureAPIURL(name string, u *url.URL) error {
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return fmt.Errorf("%s must use https; http is allowed only for localhost", name)
	}
	return nil
}

func (c *Config) validateTsnetCredential(hasOAuth, hasWIF bool) error {
	own := 0
	for _, v := range []string{c.TsnetAuthKey, c.TsnetClientSecret, c.TsnetClientID} {
		if v != "" {
			own++
		}
	}
	if own > 1 {
		return errors.New("set only one of TS_AUTHKEY, TS_CLIENT_SECRET and TS_CLIENT_ID")
	}
	if own == 0 && !hasOAuth {
		return errors.New("TSFLOW_SERVE=true requires OAuth credentials, TS_AUTHKEY, TS_CLIENT_SECRET, or workload identity federation (TS_CLIENT_ID)")
	}
	// A plain auth key carries its own tags.
	usesSecret := !hasWIF && (c.TsnetAuthKey == "" || strings.HasPrefix(c.TsnetAuthKey, "tskey-client-"))
	if usesSecret && len(c.TsnetTags) == 0 {
		return errors.New("TSFLOW_SERVE=true with an OAuth client secret requires TSFLOW_TAGS to be set")
	}
	return nil
}

// Warnings describes settings that are valid but probably unintended.
func (c *Config) Warnings(environ []string) []string {
	var out []string
	known := map[string]bool{}
	for _, name := range KnownEnv {
		known[name] = true
	}
	// A tailnets file may name its own TSFLOW_ variables for credentials.
	var referenced string
	if c.TailnetsFile != "" {
		body, _ := os.ReadFile(c.TailnetsFile)
		referenced = string(body)
	}
	var unknown []string
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "TSFLOW_") && value != "" && !known[name] && !strings.Contains(referenced, name) && !serviceLinkVar(name, environ) {
			unknown = append(unknown, name)
		}
	}
	sort.Strings(unknown)
	for _, name := range unknown {
		out = append(out, fmt.Sprintf("%s is not a setting tsflow reads and is ignored", name))
	}
	if c.Access.Enabled {
		for _, p := range c.Access.TrustedPrefixes {
			if (p.Addr().Is4() && p.Bits() < 16) || (p.Addr().Is6() && p.Bits() < 48) {
				out = append(out, fmt.Sprintf("TSFLOW_ACCESS_TRUSTED_PROXIES trusts %s; every host in that range can claim any identity", p))
			}
		}
	}
	return out
}

// serviceLinkVar reports whether name is one of the variables Kubernetes
// injects for a Service whose name starts with tsflow.
func serviceLinkVar(name string, environ []string) bool {
	for _, kv := range environ {
		key, _, _ := strings.Cut(kv, "=")
		svc, ok := strings.CutSuffix(key, "_SERVICE_HOST")
		if !ok || !strings.HasPrefix(svc, "TSFLOW") {
			continue
		}
		if rest, ok := strings.CutPrefix(name, svc+"_"); ok && (strings.HasPrefix(rest, "SERVICE_") || rest == "PORT" || strings.HasPrefix(rest, "PORT_")) {
			return true
		}
	}
	return false
}
