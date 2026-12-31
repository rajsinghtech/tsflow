package access

import (
	"net/http"
	"strings"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"tailscale.com/client/tailscale/apitype"
)

// grantKeys returns the grant map keys that apply to one caller. Without
// extended grants that is the caller's groups, exactly as given.
func grantKeys(cfg config.Access, login string, groups, tags []string, plane string) []string {
	if !cfg.ExtGrants {
		return groups
	}
	return withTagGrants(matchedGrantKeys(login, groups, plane, cfg.GroupGrants), tags, cfg.GroupGrants)
}

// allowedByGrants is the union of the grants that apply to one caller.
func allowedByGrants(cfg config.Access, login string, groups, tags []string, plane string) (bool, Allow) {
	keys := grantKeys(cfg, login, groups, tags, plane)
	if cfg.ExtGrants {
		keys = withDefaultGrant(keys, login, plane, len(tags) > 0, cfg.GroupGrants)
	}
	return allowFromGroups(keys, cfg.GroupGrants)
}

// matchedGrantKeys returns the grant map keys that apply to one caller:
// each of its groups, compared exactly, and its login, compared ignoring
// case. Only entries for the caller's plane count.
func matchedGrantKeys(login string, groups []string, plane string, grants map[string]config.Grant) []string {
	if len(grants) == 0 {
		return nil
	}
	var keys []string
	for _, group := range groups {
		if group == config.DefaultGrantKey {
			continue
		}
		if grant, ok := grants[group]; ok && grant.Plane == plane {
			keys = append(keys, group)
		}
	}
	if login == "" {
		return keys
	}
	for key, grant := range grants {
		if grant.Plane == plane && config.IsLoginGrantKey(key) && sameLogin(key, login) {
			keys = append(keys, key)
		}
	}
	return keys
}

// withTagGrants adds the grants keyed on the tags of a node that WhoIs
// identified. WhoIs reports every tagged node under one shared login.
func withTagGrants(keys, tags []string, grants map[string]config.Grant) []string {
	for _, tag := range tags {
		if !strings.HasPrefix(strings.ToLower(tag), "tag:") {
			continue
		}
		keys = append(keys, matchedGrantKeys(tag, nil, "", grants)...)
	}
	return keys
}

// withDefaultGrant adds the default grant for an identified person on the
// default plane. tagged marks a caller known to be a tagged node.
func withDefaultGrant(keys []string, login, plane string, tagged bool, grants map[string]config.Grant) []string {
	grant, ok := grants[config.DefaultGrantKey]
	if !ok || tagged || plane != "" || grant.Plane != "" || !config.IsPersonLogin(login) {
		return keys
	}
	return append(keys, config.DefaultGrantKey)
}

// sameLogin ignores ASCII case only, so no Unicode case folding can turn
// one login into another.
func sameLogin(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		if lowerASCII(a[i]) != lowerASCII(b[i]) {
			return false
		}
	}
	return true
}

func lowerASCII(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// requestPlane reads the plane the proxy put on the request. No header is
// the default plane. More than one value is ambiguous and refused.
func requestPlane(r *http.Request, cfg config.Access) (string, error) {
	if cfg.PlaneHeader == "" {
		return "", nil
	}
	values := r.Header.Values(cfg.PlaneHeader)
	switch len(values) {
	case 0:
		return "", nil
	case 1:
		return strings.TrimSpace(values[0]), nil
	default:
		return "", errMissingGrant
	}
}

func nodeTags(resp *apitype.WhoIsResponse) []string {
	if resp.Node == nil {
		return nil
	}
	return resp.Node.Tags
}
