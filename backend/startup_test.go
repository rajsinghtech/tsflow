package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func getJSON(t *testing.T, h http.Handler, path string) (int, http.Header, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var body map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: body is not JSON: %v: %q", path, err, rec.Body.String())
		}
	}
	return rec.Code, rec.Header(), body
}

func TestStartupGateWhileLoading(t *testing.T) {
	gate := newStartupGate("test")
	gate.SetPhase("loading database")

	for _, path := range []string{"/health", "/api/health"} {
		code, _, body := getJSON(t, gate, path)
		if code != http.StatusOK {
			t.Fatalf("%s = %d, want 200 so startup and liveness probes pass", path, code)
		}
		if body["status"] != "starting" || body["ready"] != false || body["phase"] != "loading database" {
			t.Fatalf("%s body = %v", path, body)
		}
		if body["service"] != "tsflow-backend" || body["version"] != "test" {
			t.Fatalf("%s body = %v", path, body)
		}
	}

	code, _, body := getJSON(t, gate, "/ready")
	if code != http.StatusServiceUnavailable || body["status"] != "starting" || body["ready"] != false {
		t.Fatalf("/ready = %d %v, want 503 starting", code, body)
	}

	for _, path := range []string{"/api/flow-logs", "/api/stats/overview", "/api/audit/events", "/mcp", "/metrics", "/", "/analytics"} {
		code, header, body := getJSON(t, gate, path)
		if code != http.StatusServiceUnavailable {
			t.Fatalf("%s = %d, want 503", path, code)
		}
		if body["status"] != "starting" || body["error"] == nil {
			t.Fatalf("%s body = %v", path, body)
		}
		if header.Get("Retry-After") == "" || header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s headers = %v", path, header)
		}
	}
}

func TestStartupGateHead(t *testing.T) {
	gate := newStartupGate("test")
	rec := httptest.NewRecorder()
	gate.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/health", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD /health = %d with %d body bytes", rec.Code, rec.Body.Len())
	}
}

func TestHandoffSwitchesToReadyHandler(t *testing.T) {
	gate := newStartupGate("test")
	h := newHandoff(gate)
	if code, _, _ := getJSON(t, h, "/api/flow-logs"); code != http.StatusServiceUnavailable {
		t.Fatalf("before Set = %d, want 503", code)
	}

	ready := http.NewServeMux()
	ready.HandleFunc("GET /ready", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ready"}`)
	})
	ready.HandleFunc("GET /api/flow-logs", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"flows":[]}`)
	})
	h.Set(ready)

	if code, _, body := getJSON(t, h, "/ready"); code != http.StatusOK || body["status"] != "ready" {
		t.Fatalf("/ready after Set = %d %v", code, body)
	}
	if code, _, body := getJSON(t, h, "/api/flow-logs"); code != http.StatusOK || body["flows"] == nil {
		t.Fatalf("/api/flow-logs after Set = %d %v", code, body)
	}
}

// Requests in flight while startup finishes see either the gate or the real
// handler, never a nil handler. Run with -race.
func TestHandoffConcurrentSet(t *testing.T) {
	gate := newStartupGate("test")
	h := newHandoff(gate)
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/flow-logs", nil))
				if rec.Code != http.StatusOK && rec.Code != http.StatusServiceUnavailable {
					t.Errorf("code = %d", rec.Code)
					return
				}
				gate.SetPhase("loading database")
			}
		}()
	}
	h.Set(ok)
	wg.Wait()
}

// Over a real listener: the server answers probes before the handler is
// ready, which is the point of starting it first.
func TestListenerServesHealthBeforeReady(t *testing.T) {
	gate := newStartupGate("test")
	h := newHandoff(gate)
	srv := httptest.NewServer(newHTTPServer("", h).Handler)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/health while starting = %d", resp.StatusCode)
	}
	resp, err = http.Get(srv.URL + "/ready")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("/ready while starting = %d", resp.StatusCode)
	}

	h.Set(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	resp, err = http.Get(srv.URL + "/ready")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/ready after handoff = %d", resp.StatusCode)
	}
}

// The metrics listener answers 503 on /metrics while starting and still
// serves no other path.
func TestMetricsServerWhileStarting(t *testing.T) {
	gate := newStartupGate("test")
	srv := httptest.NewServer(newMetricsServer("", newHandoff(gate)).Handler)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("/metrics while starting = %d", resp.StatusCode)
	}
	resp, err = http.Get(srv.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("/api/health on metrics listener = %d, want 404", resp.StatusCode)
	}
}
