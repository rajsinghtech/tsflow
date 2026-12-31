package config

import (
	"fmt"
	"net/url"
	"path"
	"strings"
)

// cloudProvider names the public cloud whose global bucket namespace a
// source reads, or "" for any other store.
func cloudProvider(backend, endpoint string) string {
	if backend == FlowBackendGCS {
		return "gcs"
	}
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return "aws"
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	switch {
	case strings.HasSuffix(host, ".amazonaws.com") || strings.HasSuffix(host, ".amazonaws.com.cn"):
		return "aws"
	case host == "storage.googleapis.com" || strings.HasSuffix(host, ".storage.googleapis.com") ||
		(strings.HasPrefix(host, "storage.") && strings.HasSuffix(host, ".rep.googleapis.com")):
		return "gcs"
	}
	return ""
}

// sourceKey identifies the objects one object-store source reads. The
// prefix is normalized the way the pollers build their listing prefixes.
func sourceKey(backend, endpoint, bucket, prefix, fallback string) string {
	if prefix == "" {
		prefix = fallback
	}
	prefix = path.Join("/", strings.Trim(prefix, "/"))
	store := cloudProvider(backend, endpoint)
	if store == "" {
		store = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(endpoint)), "/")
		if u, err := url.Parse(store); err == nil && u.Host != "" {
			host := strings.TrimSuffix(u.Hostname(), ".")
			port := u.Port()
			if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
				port = ""
			}
			store = host + "|" + port + "|" + strings.TrimSuffix(u.Path, "/")
		}
	}
	return strings.Join([]string{store, strings.TrimSpace(bucket), prefix}, "\x00")
}

func checkDistinctFlowSources(specs []TailnetSpec, global *Config) error {
	if global == nil || len(specs) < 2 {
		return nil
	}
	base, err := global.processFlowSource()
	if err != nil {
		return err
	}
	seen := map[string]string{}
	for _, spec := range specs {
		if spec.SetupError != nil && spec.SetupError.SettingsUnknown {
			continue
		}
		flow := spec.ResolveFlow(base)
		if flow.Backend != FlowBackendS3 && flow.Backend != FlowBackendGCS {
			continue
		}
		key := sourceKey(flow.Backend, flow.Endpoint, flow.Bucket, flow.Prefix, "network/")
		if other, ok := seen[key]; ok {
			return fmt.Errorf("tailnets %q and %q read flow logs from the same bucket and prefix (%s, %s); give each its own bucket or prefix", other, spec.ID, flow.Bucket, flow.Prefix)
		}
		seen[key] = spec.ID
	}
	return nil
}

// CheckDistinctAuditSources refuses two tailnets reading the same audit
// objects.
func CheckDistinctAuditSources(specs []TailnetSpec, def AuditSource) error {
	seen := map[string]string{}
	for _, spec := range specs {
		src := spec.ResolveAudit(def, len(specs) == 1)
		if (src.Backend != AuditBackendS3 && src.Backend != AuditBackendGCS) || src.Bucket == "" {
			continue
		}
		key := sourceKey(src.Backend, src.Endpoint, src.Bucket, src.Prefix, DefaultAuditPrefix)
		if other, ok := seen[key]; ok {
			return fmt.Errorf("tailnets %q and %q read audit logs from the same bucket and prefix (%s, %s); give each its own bucket or prefix", other, spec.ID, src.Bucket, src.Prefix)
		}
		seen[key] = spec.ID
	}
	return nil
}
