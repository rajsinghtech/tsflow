package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// maxRetentionDays keeps a day count from overflowing a time.Duration.
const maxRetentionDays = 100 * 365

// parseRetentionDuration is ParseLongDuration with a bound on day counts.
func parseRetentionDuration(raw string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(strings.TrimSpace(raw), "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > maxRetentionDays {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
	}
	return ParseLongDuration(raw)
}

// durationField reads an optional duration from a tailnets file entry. A
// bare 0 is accepted, since YAML and JSON decode it as a number.
func durationField(fields map[string]any, key, where string) (*time.Duration, error) {
	raw, ok := fields[key]
	if !ok || raw == nil {
		return nil, nil
	}
	var text string
	switch v := raw.(type) {
	case string:
		text = strings.TrimSpace(v)
		if text == "" {
			return nil, nil
		}
	case int:
		if v == 0 {
			text = "0"
		}
	case float64:
		if v == 0 {
			text = "0"
		}
	}
	if text == "" {
		return nil, fmt.Errorf("%s %s must be a duration such as 96h or 30d", where, key)
	}
	d, err := parseRetentionDuration(text)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", where, key, err)
	}
	return &d, nil
}

// MinMinuteRetention is the shortest window of minute data tiered retention
// keeps.
const MinMinuteRetention = time.Hour

// ParseMinuteRetention reads TSFLOW_MINUTE_RETENTION. Empty or 0 is off.
func ParseMinuteRetention(raw string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	d, err := parseRetentionDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("TSFLOW_MINUTE_RETENTION: %w", err)
	}
	return d, checkMinuteRetention("TSFLOW_MINUTE_RETENTION", d)
}

func checkMinuteRetention(what string, d time.Duration) error {
	if d > 0 && d < MinMinuteRetention {
		return fmt.Errorf("%s must be at least 1h, or 0 to turn it off", what)
	}
	return nil
}

// MinRetention is the shortest TSFLOW_RETENTION accepted. Cleanup runs
// hourly, and a much shorter window is more likely a typo that would erase
// the stored history.
const MinRetention = time.Hour

// ParseRetention reads TSFLOW_RETENTION. 0 keeps data forever.
func ParseRetention(raw string) (time.Duration, error) {
	d, err := parseRetentionDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("TSFLOW_RETENTION must be a duration such as 720h or 30d, or 0: %w", err)
	}
	return d, checkRetention("TSFLOW_RETENTION", d)
}

func checkRetention(what string, d time.Duration) error {
	if d > 0 && d < MinRetention {
		return fmt.Errorf("%s must be at least 1h, or 0 to keep data forever", what)
	}
	return nil
}

// ParseInitialBackfill reads TSFLOW_INITIAL_BACKFILL.
func ParseInitialBackfill(raw string) (time.Duration, error) {
	d, err := parseRetentionDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("TSFLOW_INITIAL_BACKFILL must be a positive duration such as 6h or 2d")
	}
	return d, nil
}
