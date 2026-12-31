package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	tailscale "tailscale.com/client/tailscale/v2"
)

// setupRetryInterval is how often a tailnet that failed to set up is tried
// again.
var setupRetryInterval = time.Minute

var errTailnetUnavailable = errors.New("tailnet could not be set up")

// NewIsolatingRegistry is NewRegistry, except that a tailnet whose object
// store cannot be opened is kept as unhealthy instead of failing the whole
// registry. It still fails when no tailnet could be set up.
func NewIsolatingRegistry(ctx context.Context, specs []config.TailnetSpec, store database.Store, base PollerConfig) (*Registry, error) {
	return newRegistry(ctx, specs, store, base, true)
}

// pendingSetup retries one tailnet that failed to set up. Its poller stays
// stopped, with the cause in lastError, until a retry succeeds.
type pendingSetup struct {
	cause     error
	retry     func() (config.TailnetSpec, error)
	cfg       PollerConfig
	transport *lateTransport
	// settingsUnknown means cfg lacks the entry's own settings. Such a
	// tailnet is neither cleaned up nor started until a restart.
	settingsUnknown bool
}

func (r *Registry) checkSomeTailnetReady() error {
	for _, id := range r.order {
		if r.byID[id].setup == nil {
			return nil
		}
	}
	return fmt.Errorf("no tailnet could be set up: %w", r.byID[r.order[0]].setup.cause)
}

func newPendingRuntime(ctx context.Context, spec config.TailnetSpec, cause error, retry func() (config.TailnetSpec, error), store database.Store, cfg PollerConfig) *TailnetRuntime {
	unknown := spec.SetupError != nil && spec.SetupError.SettingsUnknown
	if unknown {
		log.Printf("ERROR tailnet %s is unavailable until its settings are fixed and tsflow restarts: %v", spec.ID, cause)
	} else {
		log.Printf("ERROR tailnet %s is unavailable and will be retried every %s: %v", spec.ID, setupRetryInterval, cause)
	}
	service, transport := newLateService(spec)
	poller := NewPoller(service, store, cfg)
	poller.recordSetupError(cause)
	// Keep names on the flows this tailnet stored before.
	if store != nil {
		if nodes, err := store.GetNodeMetadata(ctx, spec.ID); err != nil {
			log.Printf("Warning: tailnet %s: stored device names not loaded: %v", spec.ID, err)
		} else {
			poller.deviceCache.UpsertNodeMetadata(nodes)
		}
	}
	return &TailnetRuntime{
		ID:          spec.ID,
		Name:        spec.Name,
		DisplayName: spec.DisplayName,
		Service:     service,
		Poller:      poller,
		setup:       &pendingSetup{cause: cause, retry: retry, cfg: cfg, transport: transport, settingsUnknown: unknown},
	}
}

func (p *Poller) recordSetupError(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pollErrors++
	p.lastPollError = fmt.Sprintf("%v: %v", errTailnetUnavailable, err)
	p.lastPollErrorTime = time.Now()
}

func (r *Registry) startSetups(ctx context.Context, entries []*TailnetRuntime) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for _, entry := range entries {
		if entry.setup == nil || entry.setup.settingsUnknown {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			entry.retrySetup(ctx, setupRetryInterval)
		}()
	}
	r.mu.Lock()
	r.stopSetups = func() {
		cancel()
		wg.Wait()
	}
	r.mu.Unlock()
}

func (t *TailnetRuntime) retrySetup(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	// Retention cleanup normally runs in the poller loop, which is stopped
	// until setup succeeds.
	var cleanupC <-chan time.Time
	if t.Poller.store != nil && t.setup.cfg.CleanupInterval > 0 {
		t.cleanupPending(ctx)
		cleanup := time.NewTicker(t.setup.cfg.CleanupInterval)
		defer cleanup.Stop()
		cleanupC = cleanup.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-cleanupC:
			t.cleanupPending(ctx)
			continue
		case <-ticker.C:
		}
		err := t.trySetup(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			t.Poller.recordSetupError(err)
			continue
		}
		log.Printf("Tailnet %s set up after an earlier failure", t.ID)
		if err := t.Poller.Start(ctx); err != nil {
			t.Poller.recordSetupError(err)
		}
		return
	}
}

func (t *TailnetRuntime) cleanupPending(ctx context.Context) {
	if err := t.Poller.cleanup(ctx); err != nil && ctx.Err() == nil {
		log.Printf("Cleanup failed for tailnet %s: %v", t.ID, err)
	}
}

func (t *TailnetRuntime) trySetup(ctx context.Context) error {
	spec, err := t.setup.retry()
	if err != nil {
		return err
	}
	// cfg was built from the same entry's settings, so it still holds.
	cfg := t.setup.cfg
	if cfg.FlowBackend == config.FlowBackendS3 || cfg.FlowBackend == config.FlowBackendGCS {
		source, err := NewObjectStoreSource(ctx, cfg.ObjectStore)
		if err != nil {
			return fmt.Errorf("tailnet %q object store: %w", spec.ID, err)
		}
		// cfg.FlowBackend is already s3 or gcs, so it is left alone while
		// status readers look at it.
		t.Poller.objectStore = source
	}
	t.setup.transport.connect(NewTailscaleService(spec.ServiceConfig(nil)))
	return nil
}

// lateTransport refuses requests until connect gives it the credentials of
// a working service. Handlers and pollers hold the service pointer, so the
// credentials arrive underneath it.
type lateTransport struct {
	next atomic.Pointer[http.RoundTripper]
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (l *lateTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	next := l.next.Load()
	if next == nil {
		return nil, errTailnetUnavailable
	}
	return (*next).RoundTrip(r)
}

func (l *lateTransport) connect(service *TailscaleService) {
	var next http.RoundTripper = service.client.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	if key := service.apiKey; key != "" {
		base := next
		next = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			r = r.Clone(r.Context())
			r.Header.Set("Authorization", "Bearer "+key)
			return base.RoundTrip(r)
		})
	}
	l.next.Store(&next)
}

func newLateService(spec config.TailnetSpec) (*TailscaleService, *lateTransport) {
	transport := &lateTransport{}
	client := &http.Client{Timeout: 30 * time.Minute, Transport: transport}
	baseURL := strings.TrimRight(spec.APIURL, "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" {
		// An invalid api_url never resolves, so nothing is sent here.
		baseURL = "http://invalid.invalid"
		parsed, _ = url.Parse(baseURL)
	}
	return &TailscaleService{
		tailnet:  spec.Name,
		baseURL:  baseURL,
		client:   client,
		useOAuth: true,
		tsClient: &tailscale.Client{BaseURL: parsed, HTTP: client, Tailnet: spec.Name},
	}, transport
}
