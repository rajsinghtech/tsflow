package main

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"
)

// startupGate answers requests while the database opens and loads. Loading a
// large database can take many minutes, and a probe that cannot connect gets
// the pod restarted, so the listeners start first and serve this gate until
// main hands each one its real handler.
//
// While starting:
//   - /health and /api/health answer 200 with status "starting", so startup
//     and liveness probes pass.
//   - /ready answers 503, so a readiness probe keeps the pod out of service.
//   - every other path answers 503 with status "starting" and Retry-After.
type startupGate struct {
	version string
	started time.Time
	phase   atomic.Pointer[string]
}

func newStartupGate(version string) *startupGate {
	g := &startupGate{version: version, started: time.Now()}
	g.SetPhase("starting")
	return g
}

// SetPhase records what startup is doing now, for the status body and logs.
func (g *startupGate) SetPhase(phase string) {
	g.phase.Store(&phase)
}

func (g *startupGate) Phase() string {
	return *g.phase.Load()
}

func (g *startupGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body := map[string]any{
		"status":    "starting",
		"ready":     false,
		"phase":     g.Phase(),
		"timestamp": time.Now().UTC(),
		"startTime": g.started.UTC(),
		"uptime":    time.Since(g.started).Seconds(),
		"version":   g.version,
		"service":   "tsflow-backend",
	}
	code := http.StatusServiceUnavailable
	switch r.URL.Path {
	case "/health", "/api/health":
		code = http.StatusOK
	case "/ready":
	default:
		body["error"] = "tsflow is starting, try again shortly"
		w.Header().Set("Retry-After", "5")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if r.Method != http.MethodHead {
		_ = json.NewEncoder(w).Encode(body)
	}
}

// handoff serves starting until Set gives it the real handler. Set is safe
// to call while requests are in flight.
type handoff struct {
	starting http.Handler
	next     atomic.Pointer[http.Handler]
}

func newHandoff(starting http.Handler) *handoff {
	return &handoff{starting: starting}
}

func (h *handoff) Set(next http.Handler) {
	h.next.Store(&next)
}

func (h *handoff) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if next := h.next.Load(); next != nil {
		(*next).ServeHTTP(w, r)
		return
	}
	h.starting.ServeHTTP(w, r)
}
