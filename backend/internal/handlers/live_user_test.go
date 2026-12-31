package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

func TestLiveUser(t *testing.T) {
	ctx := context.Background()
	if got := liveUser(ctx, nil, "ada@example.com"); got.Available || got.Error == "" || got.Devices == nil {
		t.Errorf("no credentials = %+v", got)
	}

	serve := func(users, devices bool) *services.TailscaleService {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case users && strings.HasSuffix(r.URL.Path, "/users"):
				fmt.Fprint(w, `{"users":[{"id":"u0","loginName":"eve@example.com"},{"id":"u1","loginName":"Ada@example.com","role":"admin"}]}`)
			case devices && strings.HasSuffix(r.URL.Path, "/devices"):
				fmt.Fprint(w, `{"devices":[
					{"id":"1","nodeId":"nOLD","name":"old","user":"ada@example.com","lastSeen":"2026-01-01T00:00:00Z"},
					{"id":"2","nodeId":"nNEW","name":"new","user":"ADA@example.com","lastSeen":"2026-02-01T00:00:00Z"},
					{"id":"3","nodeId":"nEVE","name":"eve","user":"eve@example.com"}]}`)
			default:
				http.Error(w, `{"message":"denied"}`, http.StatusForbidden)
			}
		}))
		t.Cleanup(srv.Close)
		return services.NewTailscaleService(&config.Config{TailscaleAPIURL: srv.URL, TailscaleTailnet: "example.com", TailscaleAPIKey: "k"})
	}

	got := liveUser(ctx, serve(true, true), "ada@example.com")
	if !got.Available || got.Error != "" || got.User == nil || got.User.ID != "u1" || got.User.Role != "admin" {
		t.Fatalf("live = %+v", got)
	}
	if len(got.Devices) != 2 || got.Devices[0].ID != "nNEW" || got.Devices[1].ID != "nOLD" {
		t.Errorf("devices = %+v", got.Devices)
	}
	if got := liveUser(ctx, serve(false, true), "ada@example.com"); !got.Available || got.User != nil || !strings.Contains(got.Error, "users:read") || len(got.Devices) != 2 {
		t.Errorf("devices only = %+v", got)
	}
	if got := liveUser(ctx, serve(false, false), "ada@example.com"); got.Available || got.Error == "" {
		t.Errorf("neither = %+v", got)
	}
}
