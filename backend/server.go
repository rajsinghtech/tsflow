package main

import (
	"net/http"
	"time"
)

// Read and idle limits for the HTTP listeners. Without read timeouts a
// client can hold a connection open forever by sending a request slowly.
// The read timeout covers only reading the request. There is no write
// timeout because large aggregated queries can take minutes.
var (
	serverReadHeaderTimeout = 10 * time.Second
	serverReadTimeout       = 30 * time.Second
	serverIdleTimeout       = 2 * time.Minute
)

// maxRequestBody bounds request bodies. Only /mcp reads one.
const maxRequestBody = 1 << 20

func newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           http.MaxBytesHandler(handler, maxRequestBody),
		ReadHeaderTimeout: serverReadHeaderTimeout,
		ReadTimeout:       serverReadTimeout,
		IdleTimeout:       serverIdleTimeout,
	}
}

// newMetricsServer serves only /metrics. Every other path is a 404, so the
// metrics port never exposes a data route.
func newMetricsServer(addr string, metrics http.Handler) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", metrics)
	return newHTTPServer(addr, mux)
}
