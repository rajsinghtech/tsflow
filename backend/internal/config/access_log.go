package config

import (
	"fmt"
	"os"
	"strings"
)

// Access log modes.
const (
	AccessLogOff       = "off"
	AccessLogAll       = "all"
	AccessLogSensitive = "sensitive"
)

// LoadAccessLogMode reads TSFLOW_ACCESS_LOG. Unset, it logs sensitive reads
// when access control identifies callers and is off otherwise.
func LoadAccessLogMode(accessEnabled bool) (string, error) {
	switch mode := strings.ToLower(strings.TrimSpace(os.Getenv("TSFLOW_ACCESS_LOG"))); mode {
	case "":
		if accessEnabled {
			return AccessLogSensitive, nil
		}
		return AccessLogOff, nil
	case AccessLogOff:
		return AccessLogOff, nil
	case AccessLogAll, AccessLogSensitive:
		return mode, nil
	default:
		return "", fmt.Errorf("TSFLOW_ACCESS_LOG must be off, all or sensitive, got %q", mode)
	}
}
