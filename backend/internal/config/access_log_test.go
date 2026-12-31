package config

import "testing"

func TestLoadAccessLogMode(t *testing.T) {
	for raw, want := range map[string]string{
		"":            AccessLogOff,
		"off":         AccessLogOff,
		"all":         AccessLogAll,
		" Sensitive ": AccessLogSensitive,
	} {
		t.Setenv("TSFLOW_ACCESS_LOG", raw)
		if got, err := LoadAccessLogMode(); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", raw, got, err, want)
		}
	}
	t.Setenv("TSFLOW_ACCESS_LOG", "true")
	if _, err := LoadAccessLogMode(); err == nil {
		t.Error("invalid mode accepted")
	}
}
