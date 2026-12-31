package services

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// Deadlines for Tailscale API calls, the same for every credential type.
var (
	flowLogTimeout   = 10 * time.Minute
	auditAPITimeout  = 2 * time.Minute
	lookupAPITimeout = 30 * time.Second
	tokenTimeout     = 30 * time.Second
)

// apiBackstop ends any request a caller forgot to bound.
const apiBackstop = 30 * time.Minute

const maxErrorBody = 64 << 10

// apiTransport trims error bodies, which end up in logs and status.
type apiTransport struct{ base http.RoundTripper }

func (t apiTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err == nil && resp.StatusCode >= 400 {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.LimitReader(resp.Body, maxErrorBody), resp.Body}
	}
	return resp, err
}

func newAPIClient(source oauth2.TokenSource) *http.Client {
	var transport http.RoundTripper = apiTransport{http.DefaultTransport}
	if source != nil {
		transport = &oauth2.Transport{Base: transport, Source: source}
	}
	return &http.Client{Timeout: apiBackstop, Transport: transport}
}

func oauthTokenSource(baseURL, id, secret string, scopes []string) oauth2.TokenSource {
	cc := clientcredentials.Config{ClientID: id, ClientSecret: secret, Scopes: scopes, TokenURL: baseURL + "/api/v2/oauth/token"}
	// The source outlives any one request, so the exchange has its own limit.
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Timeout: tokenTimeout})
	return oauth2.ReuseTokenSource(nil, cc.TokenSource(ctx))
}

// isTimeout reports whether a fetch ran out of time, here or upstream.
func isTimeout(err error) bool {
	if err == nil {
		return false
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "HTTP 504") || strings.Contains(msg, "status 504")
}
