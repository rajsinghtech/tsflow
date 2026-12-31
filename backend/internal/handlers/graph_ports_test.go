package handlers

import (
	"strings"
	"testing"
)

func TestGraphPortRangesCapped(t *testing.T) {
	list := func(n int) string { return strings.TrimSuffix(strings.Repeat("443,", n), ",") }
	if got, err := parseGraphPorts(list(maxGraphPortRanges)); err != nil || len(got) != maxGraphPortRanges {
		t.Errorf("at the cap: %d, %v", len(got), err)
	}
	if _, err := parseGraphPorts(list(maxGraphPortRanges + 1)); err == nil {
		t.Error("over the cap accepted")
	}
}
