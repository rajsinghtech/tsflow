package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
)

func policyInputsService(t *testing.T, handler http.HandlerFunc) *TailscaleService {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return NewTailscaleService(&config.Config{TailscaleAPIURL: server.URL, TailscaleAPIKey: "test-key", TailscaleTailnet: "example.com"})
}

func TestGetAllUsersIncludesSharedUsers(t *testing.T) {
	var query string
	service := policyInputsService(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"users":[]}`))
	})
	if _, err := service.GetAllUsersWithContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if query != "type=all" {
		t.Fatalf("query = %q, want type=all", query)
	}
}

func TestDevicesKeepIsExternal(t *testing.T) {
	service := policyInputsService(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"devices":[
			{"id":"1","nodeId":"nLocal0001CNTRL","user":"alice@example.com","addresses":["100.64.0.1"]},
			{"id":"2","nodeId":"nShared001CNTRL","user":"guest@example.net","addresses":["100.64.0.2"],"isExternal":true}]}`))
	})
	resp, err := service.GetDevices()
	if err != nil {
		t.Fatal(err)
	}
	cache := NewDeviceCache()
	cache.Update(resp.Devices)
	got := map[string]bool{}
	for _, d := range cache.Devices() {
		got[d.ID] = d.IsExternal
	}
	if external, ok := got["nShared001CNTRL"]; !ok || !external || got["nLocal0001CNTRL"] {
		t.Fatalf("isExternal by device = %v", got)
	}
}
