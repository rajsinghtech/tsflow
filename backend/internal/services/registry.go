package services

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

// TailnetRuntime is the API client and poller for one configured tailnet.
type TailnetRuntime struct {
	ID   string
	Name string
	// DisplayName is the optional label from the tailnets file.
	DisplayName string
	Service     *TailscaleService
	Poller      *Poller
	// setup is set for a tailnet that failed to set up at startup.
	setup *pendingSetup
}

// Registry holds one service and one poller per tailnet. Each poller runs in
// its own goroutine and writes only its tailnet id, so one tailnet's API
// failure or delay does not block the others.
type Registry struct {
	mu      sync.RWMutex
	order   []string
	byID    map[string]*TailnetRuntime
	started bool

	isolate bool
	// stopSetups ends the retries of tailnets that failed to set up.
	stopSetups func()
}

// PollerConfigFrom builds the process-wide poller settings from config.
// Per-tailnet id, flow source, retention and backfill overrides are applied
// later by NewRegistry.
func PollerConfigFrom(cfg *config.Config) (PollerConfig, error) {
	if cfg == nil {
		return PollerConfig{}, fmt.Errorf("config is nil")
	}
	pc := DefaultPollerConfig()
	var err error
	if pc.PollInterval, err = time.ParseDuration(cfg.PollInterval); err != nil {
		return PollerConfig{}, fmt.Errorf("TSFLOW_POLL_INTERVAL: %w", err)
	}
	if pc.InitialBackfill, err = time.ParseDuration(cfg.InitialBackfill); err != nil {
		return PollerConfig{}, fmt.Errorf("TSFLOW_INITIAL_BACKFILL: %w", err)
	}
	if strings.TrimSpace(cfg.PollDelay) != "" {
		if pc.PollDelay, err = time.ParseDuration(strings.TrimSpace(cfg.PollDelay)); err != nil {
			return PollerConfig{}, fmt.Errorf("TSFLOW_POLL_DELAY: %w", err)
		}
	}
	if cfg.Retention != "" {
		if pc.Retention, err = time.ParseDuration(cfg.Retention); err != nil {
			return PollerConfig{}, fmt.Errorf("TSFLOW_RETENTION: %w", err)
		}
	}
	if pc.MinuteRetention, err = config.ParseMinuteRetention(cfg.MinuteRetention); err != nil {
		return PollerConfig{}, err
	}
	pc.FlowBackend, err = cfg.EffectiveFlowBackend()
	if err != nil {
		return PollerConfig{}, err
	}
	if (pc.FlowBackend == config.FlowBackendS3 || pc.FlowBackend == config.FlowBackendGCS) && cfg.Retention == "" {
		pc.Retention = 0
	}
	if pc.Retention > 0 && pc.MinuteRetention >= pc.Retention {
		return PollerConfig{}, fmt.Errorf("TSFLOW_MINUTE_RETENTION (%s) must be shorter than TSFLOW_RETENTION (%s)", pc.MinuteRetention, pc.Retention)
	}
	// Match the historical startup path: a lookback that is not used by the
	// API backend is ignored when it does not parse. S3 mode is rejected
	// earlier by config validation.
	lookback, _ := time.ParseDuration(cfg.FlowObjectStoreLookback)
	pc.ObjectStore = ObjectStoreConfig{
		Bucket:               cfg.FlowObjectStoreBucket,
		Prefix:               cfg.FlowObjectStorePrefix,
		Endpoint:             cfg.FlowObjectStoreEndpoint,
		Region:               cfg.FlowObjectStoreRegion,
		AccessKey:            cfg.FlowObjectStoreAccessKey,
		SecretKey:            cfg.FlowObjectStoreSecretKey,
		UsePathStyle:         cfg.FlowObjectStorePathStyle,
		Lookback:             lookback,
		MaxObjects:           cfg.FlowObjectStoreMaxObjects,
		AuthMode:             objectStoreAuth(cfg, pc.FlowBackend),
		RoleARN:              cfg.FlowObjectStoreRoleARN,
		WebIdentityTokenFile: cfg.FlowObjectStoreWebIdentityTokenFile,
	}
	return pc, nil
}

func flowSourceFromPoller(pc PollerConfig) config.FlowSource {
	return config.FlowSource{
		Backend:              pc.FlowBackend,
		Bucket:               pc.ObjectStore.Bucket,
		Prefix:               pc.ObjectStore.Prefix,
		Region:               pc.ObjectStore.Region,
		Endpoint:             pc.ObjectStore.Endpoint,
		Auth:                 pc.ObjectStore.AuthMode,
		RoleARN:              pc.ObjectStore.RoleARN,
		WebIdentityTokenFile: pc.ObjectStore.WebIdentityTokenFile,
		UsePathStyle:         pc.ObjectStore.UsePathStyle,
	}
}

func objectStoreAuth(cfg *config.Config, backend string) string {
	auth := strings.ToLower(strings.TrimSpace(cfg.FlowObjectStoreAuth))
	if backend == config.FlowBackendGCS && auth == "" {
		return config.ObjectStoreAuthGCSADC
	}
	return auth
}

// NewRegistry builds one Tailscale service and one poller per spec. The
// pollers share store and stamp their own tailnet id on every write.
func NewRegistry(ctx context.Context, specs []config.TailnetSpec, store database.Store, base PollerConfig) (*Registry, error) {
	return newRegistry(ctx, specs, store, base, false)
}

func newRegistry(ctx context.Context, specs []config.TailnetSpec, store database.Store, base PollerConfig, isolate bool) (*Registry, error) {
	if len(specs) == 0 {
		return nil, fmt.Errorf("at least one tailnet is required")
	}
	reg := &Registry{
		order: make([]string, 0, len(specs)),
		byID:  make(map[string]*TailnetRuntime, len(specs)),

		isolate: isolate,
	}
	catchUpSlots := make(chan struct{}, maxConcurrentCatchUps)
	for _, spec := range specs {
		if spec.ID == "" {
			return nil, fmt.Errorf("tailnet id is required")
		}
		if _, exists := reg.byID[spec.ID]; exists {
			return nil, fmt.Errorf("duplicate tailnet id %q", spec.ID)
		}
		pollerCfg := base
		pollerCfg.TailnetID = spec.ID
		if spec.Retention != nil {
			pollerCfg.Retention = *spec.Retention
		}
		if spec.InitialBackfill != nil {
			pollerCfg.InitialBackfill = *spec.InitialBackfill
		}
		if spec.MinuteRetention != nil {
			pollerCfg.MinuteRetention = *spec.MinuteRetention
		}
		if pollerCfg.Retention > 0 && pollerCfg.MinuteRetention >= pollerCfg.Retention {
			if spec.MinuteRetention != nil {
				return nil, fmt.Errorf("tailnet %q minute_retention (%s) must be shorter than its retention (%s)", spec.ID, pollerCfg.MinuteRetention, pollerCfg.Retention)
			}
			// This tailnet keeps everything for less time than the shared
			// minute window, so there is nothing to tier.
			pollerCfg.MinuteRetention = 0
		}
		resolved := spec.ResolveFlow(flowSourceFromPoller(base))
		pollerCfg.FlowBackend = resolved.Backend
		pollerCfg.ObjectStore.Bucket = resolved.Bucket
		pollerCfg.ObjectStore.Prefix = resolved.Prefix
		pollerCfg.ObjectStore.Region = resolved.Region
		pollerCfg.ObjectStore.Endpoint = resolved.Endpoint
		pollerCfg.ObjectStore.AuthMode = resolved.Auth
		pollerCfg.ObjectStore.RoleARN = resolved.RoleARN
		pollerCfg.ObjectStore.WebIdentityTokenFile = resolved.WebIdentityTokenFile
		pollerCfg.ObjectStore.UsePathStyle = resolved.UsePathStyle
		if spec.SetupError != nil {
			reg.order = append(reg.order, spec.ID)
			reg.byID[spec.ID] = newPendingRuntime(ctx, spec, spec.SetupError.Err, spec.SetupError.Retry, store, pollerCfg)
			continue
		}
		service := NewTailscaleService(spec.ServiceConfig(nil))
		if service.baseURL == "" {
			return nil, fmt.Errorf("tailnet %q is missing an API URL", spec.ID)
		}
		poller := NewPoller(service, store, pollerCfg)
		poller.catchUpSlots = catchUpSlots
		if pollerCfg.FlowBackend == config.FlowBackendS3 || pollerCfg.FlowBackend == config.FlowBackendGCS {
			source, err := NewObjectStoreSource(ctx, pollerCfg.ObjectStore)
			if err != nil {
				err = fmt.Errorf("tailnet %q object store: %w", spec.ID, err)
				if !isolate {
					return nil, err
				}
				retry := func() (config.TailnetSpec, error) { return spec, nil }
				reg.order = append(reg.order, spec.ID)
				reg.byID[spec.ID] = newPendingRuntime(ctx, spec, err, retry, store, pollerCfg)
				continue
			}
			poller.ConfigureObjectStore(source)
		}
		reg.order = append(reg.order, spec.ID)
		reg.byID[spec.ID] = &TailnetRuntime{
			ID:          spec.ID,
			Name:        spec.Name,
			DisplayName: spec.DisplayName,
			Service:     service,
			Poller:      poller,
		}
	}
	if err := reg.checkSomeTailnetReady(); err != nil {
		return nil, err
	}
	return reg, nil
}

// Get returns the runtime for id.
func (r *Registry) Get(id string) (*TailnetRuntime, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.byID[id]
	return entry, ok
}

// Default returns the runtime for the default tailnet id.
func (r *Registry) Default() (*TailnetRuntime, bool) {
	return r.Get(database.DefaultTailnetID)
}

// List returns the configured tailnets in file order.
func (r *Registry) List() []*TailnetRuntime {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*TailnetRuntime, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.byID[id])
	}
	return out
}

// Start starts every poller. Each poller returns as soon as its loop is
// running, so a slow or unauthorized tailnet does not delay the others.
func (r *Registry) Start(ctx context.Context) error {
	if r == nil {
		return fmt.Errorf("tailnet registry is nil")
	}
	r.mu.Lock()
	r.started = true
	entries := make([]*TailnetRuntime, 0, len(r.order))
	for _, id := range r.order {
		entries = append(entries, r.byID[id])
	}
	r.mu.Unlock()
	r.startSetups(ctx, entries)

	var errs []error
	for _, entry := range entries {
		if entry.setup != nil {
			continue
		}
		if err := entry.Poller.Start(ctx); err != nil {
			errs = append(errs, fmt.Errorf("tailnet %q: %w", entry.ID, err))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	if len(errs) == 1 {
		return errs[0]
	}
	return fmt.Errorf("failed to start %d tailnet pollers: %v", len(errs), errs)
}

// Stop stops every poller. Stop cancels that poller's own work and waits for
// it, so one tailnet cannot keep another poller's loop running.
func (r *Registry) Stop() {
	if r == nil {
		return
	}
	r.mu.RLock()
	stopSetups := r.stopSetups
	r.mu.RUnlock()
	if stopSetups != nil {
		stopSetups()
	}
	for _, entry := range r.List() {
		if entry.Poller != nil {
			entry.Poller.Stop()
		}
	}
}

// LogConfigured writes the tailnet ids and names without credentials.
func (r *Registry) LogConfigured() {
	for _, entry := range r.List() {
		log.Printf("Tailnet %s (%s)", entry.ID, entry.Name)
	}
}
