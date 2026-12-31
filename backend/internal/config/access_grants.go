package config

import (
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
)

// DefaultGrantKey is the grant map key whose grant applies to every
// identified person on the default plane.
const DefaultGrantKey = "*"

// IsPersonLogin reports whether login names a person. Tagged callers,
// whose login is a tag or Tailscale's "tagged-devices", and bare names
// are not people.
func IsPersonLogin(login string) bool {
	lower := strings.ToLower(login)
	return strings.Contains(lower, "@") && !strings.HasPrefix(lower, "tag:") && !strings.HasPrefix(lower, "group:")
}

// IsLoginGrantKey reports whether a grant map key can name one caller: a
// login such as ada@example.com, or the tag a proxy sends in place of a
// login for a tagged node. Other keys match groups only, so a bare login
// never picks up a group grant of the same name.
func IsLoginGrantKey(key string) bool {
	lower := strings.ToLower(key)
	if strings.HasPrefix(lower, "tag:") {
		return len(lower) > len("tag:")
	}
	return IsPersonLogin(key)
}

func parseExtendedGrants(raw string) (bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("TSFLOW_ACCESS_EXTENDED_GRANTS must be true or false, got %q", raw)
	}
	return on, nil
}

func validateGrantMapUse(a Access) error {
	keys := make([]string, 0, len(a.GroupGrants))
	for key := range a.GroupGrants {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	if a.ExtGrants && len(keys) == 0 {
		return errors.New("TSFLOW_ACCESS_EXTENDED_GRANTS requires a group grant map")
	}
	if a.PlaneHeader != "" {
		switch {
		case !a.ExtGrants:
			return errors.New("TSFLOW_ACCESS_PLANE_HEADER requires TSFLOW_ACCESS_EXTENDED_GRANTS=true")
		case a.Mode != AccessModeHeader:
			return errors.New("TSFLOW_ACCESS_PLANE_HEADER is only valid with TSFLOW_ACCESS_MODE=header")
		case a.LocalWhoIs != localWhoIsOff:
			return errors.New("TSFLOW_ACCESS_PLANE_HEADER requires TSFLOW_ACCESS_LOCAL_WHOIS=off")
		case a.Capability != "":
			return errors.New("TSFLOW_ACCESS_PLANE_HEADER cannot be combined with TSFLOW_ACCESS_CAPABILITY")
		case a.Grants == AccessGrantsIdentity:
			return errors.New("TSFLOW_ACCESS_PLANE_HEADER requires TSFLOW_ACCESS_GRANTS=required")
		}
	}

	inert := false
	warned := false
	for _, key := range keys {
		grant := a.GroupGrants[key]
		if !a.ExtGrants && (key == DefaultGrantKey || IsLoginGrantKey(key)) {
			inert = true
		}
		if a.ExtGrants && key == DefaultGrantKey && grant.Plane != "" {
			return fmt.Errorf("group grant map: %q applies to the default plane only and cannot set a plane", key)
		}
		if grant.Plane != "" && a.PlaneHeader == "" {
			return fmt.Errorf("group grant map: %s sets a plane, which requires TSFLOW_ACCESS_PLANE_HEADER", key)
		}
		// Identity mode ignores the map. A map whose grants all allow every
		// tailnet agrees with it and may exist only so groups are read.
		if a.Grants == AccessGrantsIdentity && !grant.All {
			if !a.ExtGrants {
				if !warned {
					log.Printf("Warning: TSFLOW_ACCESS_GRANTS=identity ignores the tailnet limits in the group grant map, so every identified caller sees every tailnet")
					warned = true
				}
				continue
			}
			return fmt.Errorf("TSFLOW_ACCESS_GRANTS=identity would ignore the tailnet limit for %s in the group grant map; set TSFLOW_ACCESS_GRANTS=required or remove the limit", key)
		}
	}
	if inert && a.Grants != AccessGrantsIdentity {
		log.Printf("Warning: login, tag and %q keys in the group grant map match groups only; set TSFLOW_ACCESS_EXTENDED_GRANTS=true to match callers", DefaultGrantKey)
	}
	return nil
}
