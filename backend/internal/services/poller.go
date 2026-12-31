package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

// PollerConfig holds configuration for the background poller
type PollerConfig struct {
	// PollInterval is how often to poll for new logs
	PollInterval time.Duration
	// InitialBackfill is how far back to fetch on first run
	InitialBackfill time.Duration
	// PollDelay holds the API backend back from the newest logs. The logs
	// API can return a message some time after its logged timestamp, and the
	// cursor never revisits a window, so a poll that ends at "now" drops logs
	// that become visible later. Polls end at now minus PollDelay. Zero
	// disables it. Object-store polling has its own lookback and ignores it.
	PollDelay time.Duration
	// Retention is how long to keep flow data
	Retention time.Duration
	// MinuteRetention, when set, keeps per-minute pair data only this long
	// and hourly rollups until Retention.
	MinuteRetention time.Duration
	// CleanupInterval is how often to run cleanup
	CleanupInterval time.Duration
	// DeviceCacheRefresh is how often to refresh device cache
	DeviceCacheRefresh time.Duration
	// FlowBackend identifies where flow logs come from: "api", "s3", "gcs",
	// or "off". With "off" the loop keeps the device cache fresh and collects
	// no flow logs.
	FlowBackend string
	// ObjectStore is used when FlowBackend is "s3" or "gcs".
	ObjectStore ObjectStoreConfig
	// TailnetID selects the rows this poller reads and writes. Empty means
	// the default tailnet, which is what a single-tailnet process uses.
	TailnetID string
}

// DefaultPollDelay is how far behind now API polls end by default.
const DefaultPollDelay = 2 * time.Minute

// DefaultPollerConfig returns sensible defaults
func DefaultPollerConfig() PollerConfig {
	return PollerConfig{
		PollInterval:       5 * time.Minute,
		InitialBackfill:    6 * time.Hour,
		PollDelay:          DefaultPollDelay,
		Retention:          30 * 24 * time.Hour,
		CleanupInterval:    1 * time.Hour,
		DeviceCacheRefresh: 5 * time.Minute,
		FlowBackend:        "api",
	}
}

// Poller fetches network logs from Tailscale API and stores them in the database
type Poller struct {
	tsService    *TailscaleService
	store        database.Store
	config       PollerConfig
	tailnetID    string
	deviceCache  *DeviceCache
	rollingCache *RollingWindowCache
	objectStore  *ObjectStoreSource

	mu          sync.RWMutex
	running     bool
	stopChan    chan struct{}
	doneChan    chan struct{}
	triggerChan chan struct{}
	cancel      context.CancelFunc

	// Stats
	lastPollTime       time.Time
	lastPollCount      int
	totalPolled        int64
	pollErrors         int64
	lastPollError      string
	lastPollErrorTime  time.Time
	cacheRefreshErrors int64
	lastSuccessTime    time.Time

	// pollObserver, when set, gets each finished poll's duration and error.
	// The metrics endpoint uses it for the poll duration histogram.
	pollObserver func(time.Duration, error)
	// ingestObserver, when set, gets the aggregates of every committed poll
	// or object. It runs on the poll goroutine after the commit.
	ingestObserver func([]database.NodePairAggregate, []database.TrafficStats)

	// catchUp and catchUpSlots pace extra polls while an object-store
	// backlog is pending. The registry shares catchUpSlots across tailnets.
	catchUp      catchUpState
	catchUpSlots chan struct{}

	ingest ingestState
	// compact is set while the compaction loop runs.
	compact chan struct{}

	// Device identities last written to node_metadata, by id, so a device
	// refresh only writes rows that changed. See persistDeviceIdentities.
	storedIdentities   map[string]string
	storedIdentitiesAt time.Time

	// metadataChecked is set once this poller has found no historical node
	// metadata left to repair. Only the poll goroutine touches it.
	metadataChecked bool

	// pollChunk is a smaller API chunk size adopted after a fetch timed
	// out. Only the poll goroutine touches it.
	pollChunk    time.Duration
	pollChunkSet time.Time
}

// NewPoller creates a new background poller
func NewPoller(tsService *TailscaleService, store database.Store, config PollerConfig) *Poller {
	tailnetID := strings.TrimSpace(config.TailnetID)
	if tailnetID == "" {
		tailnetID = database.DefaultTailnetID
	}
	if store != nil && config.FlowBackend == flowBackendOff {
		store = flowsOffStore{store}
	}
	return &Poller{
		tsService:    tsService,
		store:        store,
		config:       config,
		tailnetID:    tailnetID,
		deviceCache:  NewDeviceCache(),
		rollingCache: NewRollingWindowCache(time.Hour), // Keep 1 hour in memory
		stopChan:     make(chan struct{}),
		doneChan:     make(chan struct{}),
		triggerChan:  make(chan struct{}, 1),
	}
}

func (c PollerConfig) validate() error {
	if c.PollInterval <= 0 {
		return fmt.Errorf("poll interval must be positive")
	}
	if c.InitialBackfill <= 0 {
		return fmt.Errorf("initial backfill must be positive")
	}
	if c.PollDelay < 0 {
		return fmt.Errorf("poll delay must not be negative")
	}
	if c.Retention < 0 {
		return fmt.Errorf("retention must not be negative")
	}
	if c.CleanupInterval <= 0 {
		return fmt.Errorf("cleanup interval must be positive")
	}
	if c.DeviceCacheRefresh <= 0 {
		return fmt.Errorf("device cache refresh interval must be positive")
	}
	return nil
}

func (p *Poller) ConfigureObjectStore(source *ObjectStoreSource) {
	p.objectStore = source
	if source != nil && p.config.FlowBackend != "gcs" {
		p.config.FlowBackend = "s3"
	}
}

// Start begins the background polling loop
func (p *Poller) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := p.config.validate(); err != nil {
		return fmt.Errorf("invalid poller configuration: %w", err)
	}

	p.mu.Lock()
	if p.running {
		p.mu.Unlock()
		return nil
	}
	p.running = true
	if p.FlowsOff() {
		// No poll will succeed to clear an error recorded before start.
		p.lastPollError = ""
		p.lastPollErrorTime = time.Time{}
	}
	// Re-initialize channels for restart support (they're nil after Stop())
	p.stopChan = make(chan struct{})
	p.doneChan = make(chan struct{})
	p.triggerChan = make(chan struct{}, 1)
	stopChan := p.stopChan
	doneChan := p.doneChan
	triggerChan := p.triggerChan
	runCtx, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	p.mu.Unlock()

	p.seedIngest(runCtx)

	log.Printf("Starting background poller for tailnet %s (backend: %s, interval: %v, retention: %v)",
		p.tailnetIDOrDefault(), p.config.FlowBackend, p.config.PollInterval, p.config.Retention)

	// Run all network work in the background. In particular, device refreshes can
	// take several minutes when the Tailscale API is unavailable and must not
	// block the HTTP server from starting.
	go p.run(runCtx, stopChan, doneChan, triggerChan)

	return nil
}

// Stop stops the background poller
func (p *Poller) Stop() {
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return
	}
	stopChan := p.stopChan
	doneChan := p.doneChan
	cancel := p.cancel
	// Only the first concurrent Stop closes the channel. Keep running=true
	// until run has actually exited so a concurrent Start cannot overlap two
	// poll loops.
	if stopChan != nil {
		close(stopChan)
		p.stopChan = nil
	}
	p.triggerChan = nil
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if doneChan != nil {
		<-doneChan
	}
	log.Printf("Background poller stopped for tailnet %s", p.tailnetIDOrDefault())
}

// Stats returns current poller statistics
func (p *Poller) Stats() map[string]any {
	p.mu.RLock()
	defer p.mu.RUnlock()

	stats := map[string]any{
		"running":       p.running,
		"lastPollTime":  p.lastPollTime,
		"lastPollCount": p.lastPollCount,
		"totalPolled":   p.totalPolled,
		"pollErrors":    p.pollErrors,
		"pollInterval":  p.config.PollInterval.String(),
		"flowBackend":   p.config.FlowBackend,
	}
	if p.lastPollError != "" {
		stats["lastError"] = p.lastPollError
		stats["lastErrorTime"] = p.lastPollErrorTime
	}
	p.addIngestStats(stats)
	return stats
}

// GetDeviceCache returns the device cache for external use
func (p *Poller) GetDeviceCache() *DeviceCache {
	return p.deviceCache
}

// GetRollingCache returns the rolling window cache for fast recent data access
func (p *Poller) GetRollingCache() *RollingWindowCache {
	return p.rollingCache
}

// TriggerPoll signals the background loop to poll immediately.
// Non-blocking: if a trigger is already pending, this is a no-op.
func (p *Poller) TriggerPoll() {
	p.mu.RLock()
	triggerChan := p.triggerChan
	p.mu.RUnlock()
	if triggerChan == nil {
		return
	}
	select {
	case triggerChan <- struct{}{}:
	default:
	}
}

func (p *Poller) run(ctx context.Context, stopChan <-chan struct{}, doneChan chan struct{}, triggerChan <-chan struct{}) {
	defer func() {
		p.mu.Lock()
		// The channel identity protects a newer run if lifecycle methods are
		// ever extended to permit a restart while an old run is unwinding.
		if p.doneChan == doneChan {
			p.running = false
			p.doneChan = nil
			p.stopChan = nil
			p.triggerChan = nil
			p.cancel = nil
		}
		p.mu.Unlock()
		close(doneChan)
	}()

	if ctx.Err() != nil {
		return
	}

	if p.canRefreshDeviceCache() {
		if err := p.refreshDeviceCache(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Warning: initial device cache refresh failed: %v", err)
		}
	}
	if ctx.Err() != nil {
		return
	}
	// A poller without a store is not useful, but allowing its lifecycle to
	// settle cleanly keeps shutdown safe for callers that only use its caches.
	if p.store == nil || p.tsService == nil && p.objectStore == nil {
		return
	}

	// Run cleanup before initial poll to purge any stale raw flow logs from prior runs
	cleanupErr := p.cleanup(ctx)
	if cleanupErr != nil && ctx.Err() == nil {
		log.Printf("Pre-poll cleanup failed: %v", cleanupErr)
	}
	if ctx.Err() != nil {
		return
	}

	// Initial poll (runs asynchronously so the server isn't blocked)
	p.pollAndRecord(ctx, "Initial poll")
	defer p.startCompaction(ctx, cleanupErr == nil)()

	pollTicker := time.NewTicker(p.config.PollInterval)
	defer pollTicker.Stop()

	cleanupTicker := time.NewTicker(p.config.CleanupInterval)
	defer cleanupTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-stopChan:
			return
		case <-triggerChan:
			// Manual trigger — same logic as scheduled poll
			if p.canRefreshDeviceCache() && p.deviceCache.NeedsRefresh(p.config.DeviceCacheRefresh) {
				if err := p.refreshDeviceCache(ctx); err != nil {
					log.Printf("Warning: device cache refresh failed: %v", err)
				}
			}
			p.pollAndRecord(ctx, "Triggered poll")
		case p.catchUpSlot() <- struct{}{}:
			p.pollCatchUp(func() { p.pollAndRecord(ctx, "Catch-up poll") })
		case <-pollTicker.C:
			// Refresh device cache if stale
			if p.canRefreshDeviceCache() && p.deviceCache.NeedsRefresh(p.config.DeviceCacheRefresh) {
				if err := p.refreshDeviceCache(ctx); err != nil {
					log.Printf("Warning: device cache refresh failed: %v", err)
					p.mu.Lock()
					p.cacheRefreshErrors++
					p.mu.Unlock()
				}
			}

			p.pollAndRecord(ctx, "Poll")
		case <-cleanupTicker.C:
			if err := p.cleanup(ctx); err != nil {
				log.Printf("Cleanup failed: %v", err)
			} else {
				p.requestCompaction()
			}
		}
	}
}

// pollAndRecord runs one poll and records its outcome for Stats. A
// successful poll clears lastError, so a status that once failed does not
// stay red after the source recovers. pollErrors keeps the history.
func (p *Poller) pollAndRecord(ctx context.Context, label string) {
	if p.FlowsOff() {
		return
	}
	started := time.Now()
	err := p.poll(ctx)
	if ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pollObserver != nil {
		p.pollObserver(time.Since(started), err)
	}
	if err != nil {
		log.Printf("%s failed: %v", label, err)
		p.pollErrors++
		p.lastPollError = err.Error()
		p.lastPollErrorTime = time.Now()
		return
	}
	p.lastPollError = ""
	p.lastSuccessTime = time.Now()
}

// SetPollObserver sets a function called after every poll with its
// duration and error. Set it before Start.
func (p *Poller) SetPollObserver(fn func(time.Duration, error)) {
	p.mu.Lock()
	p.pollObserver = fn
	p.mu.Unlock()
}

// SetIngestObserver sets a function called with the aggregates of every
// committed poll or object-store object. Set it before Start. It must not
// keep the slices.
func (p *Poller) SetIngestObserver(fn func([]database.NodePairAggregate, []database.TrafficStats)) {
	p.mu.Lock()
	p.ingestObserver = fn
	p.mu.Unlock()
}

func (p *Poller) observeIngest(pairs []database.NodePairAggregate, stats []database.TrafficStats) {
	p.mu.RLock()
	fn := p.ingestObserver
	p.mu.RUnlock()
	if fn != nil {
		fn(pairs, stats)
	}
}

// PollerMetrics is the poller state the metrics endpoint reads on scrape.
type PollerMetrics struct {
	Running         bool
	LastSuccessTime time.Time
	PollErrors      int64
	TotalPolled     int64
	LastPollCount   int
	FlowBackend     string
}

// MetricsSnapshot returns the poller counters without building a map.
func (p *Poller) MetricsSnapshot() PollerMetrics {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return PollerMetrics{
		Running:         p.running,
		LastSuccessTime: p.lastSuccessTime,
		PollErrors:      p.pollErrors,
		TotalPolled:     p.totalPolled,
		LastPollCount:   p.lastPollCount,
		FlowBackend:     p.config.FlowBackend,
	}
}

// TailnetID is the tailnet this poller reads and writes.
func (p *Poller) TailnetID() string {
	return p.tailnetIDOrDefault()
}

func (p *Poller) tailnetIDOrDefault() string {
	if p == nil || p.tailnetID == "" {
		return database.DefaultTailnetID
	}
	return p.tailnetID
}

func (p *Poller) canRefreshDeviceCache() bool {
	return p != nil && p.tsService != nil && p.tsService.HasCredentials()
}

func (p *Poller) refreshDeviceCache(ctx context.Context) error {
	devicesResp, err := p.tsService.GetDevicesWithContext(ctx)
	if err != nil {
		return err
	}
	p.deviceCache.Update(devicesResp.Devices)
	if p.store != nil {
		if err := p.persistDeviceIdentities(ctx, devicesResp.Devices, time.Now()); err != nil && ctx.Err() == nil {
			log.Printf("Warning: could not store device identities: %v", err)
		}
		nodeMetadata, err := p.store.GetNodeMetadata(ctx, p.tailnetIDOrDefault())
		if err != nil {
			return fmt.Errorf("node metadata cache hydration failed: %w", err)
		}
		if len(nodeMetadata) > 0 {
			p.deviceCache.UpsertNodeMetadata(nodeMetadata)
		}
	}
	if pruned := p.deviceCache.PruneFlowOnly(p.config.Retention, time.Now()); pruned > 0 {
		log.Printf("Pruned %d flow-only devices outside retention", pruned)
	}
	log.Printf("Device cache refreshed: %d devices", len(devicesResp.Devices))
	return nil
}

// identityRewriteInterval is how often every device identity is written again
// even when nothing changed. That keeps node_metadata.updated_at fresh, so
// retention pruning never drops a device that is still in the device list.
const identityRewriteInterval = 12 * time.Hour

// persistDeviceIdentities writes the device list's names, owners, addresses
// and tags to node_metadata. The Me tab, owner columns, login filters on new
// connections and the device timeline read identities from that table. Object
// store ingestion fills it from flow-log node metadata, but the API flow
// source has none, so without this those views were empty in API mode.
// Only rows that changed since the last write are written, plus everything
// once per identityRewriteInterval.
func (p *Poller) persistDeviceIdentities(ctx context.Context, devices []Device, now time.Time) error {
	full := p.storedIdentities == nil || now.Sub(p.storedIdentitiesAt) >= identityRewriteInterval
	next := make(map[string]string, len(devices))
	var changed []database.NodeMetadata
	for _, d := range devices {
		id := strings.TrimSpace(d.ID)
		if id == "" {
			continue
		}
		owner := strings.TrimSpace(d.User)
		if strings.EqualFold(owner, "tagged-devices") {
			// Not a login. Leave any creator login from flow logs in place.
			owner = ""
		}
		node := database.NodeMetadata{
			NodeID:   id,
			Name:     d.Name,
			Hostname: d.Hostname,
			Owner:    owner,
			IPs:      append([]string(nil), d.Addresses...),
			Tags:     append([]string(nil), d.Tags...),
		}
		fp := strings.Join([]string{node.Name, node.Hostname, node.Owner, strings.Join(node.IPs, ","), strings.Join(node.Tags, ",")}, "\x00")
		next[id] = fp
		if full || p.storedIdentities[id] != fp {
			changed = append(changed, node)
		}
	}
	if len(changed) > 0 {
		if err := p.store.UpsertNodeMetadata(ctx, p.tailnetIDOrDefault(), changed); err != nil {
			return err
		}
	}
	p.storedIdentities = next
	if full {
		p.storedIdentitiesAt = now
	}
	return nil
}

// maxPollChunk is the maximum time range for a single API call.
// Larger ranges are split into sequential chunks to avoid HTTP timeouts.
const maxPollChunk = 30 * time.Minute

func (p *Poller) poll(ctx context.Context) error {
	p.catchUp.wanted = false
	// Get last poll state
	pollState, err := p.store.GetPollState(ctx, p.tailnetIDOrDefault())
	if err != nil {
		return err
	}

	var start time.Time
	end := time.Now()
	if p.objectStore == nil && p.config.PollDelay > 0 {
		end = end.Add(-p.config.PollDelay)
	}
	if p.objectStore == nil {
		// The logs API takes whole seconds. Keep every range boundary on a
		// whole second so a leftover under a second can't format to
		// start == end and fail the poll.
		end = end.Truncate(time.Second)
	}

	if pollState.LastPollEnd.IsZero() {
		// First poll - backfill
		start = end.Add(-p.config.InitialBackfill)
		log.Printf("First poll, backfilling from %v", start)
	} else {
		// Continue from exactly where we left off - no overlap
		start = pollState.LastPollEnd
	}

	// Never fetch logs older than retention. After a long outage the cursor
	// can be days or weeks back; those rows would be deleted by the next
	// cleanup, and fetching them first holds up fresh data for a long time.
	if p.config.Retention > 0 {
		if oldest := end.Add(-p.config.Retention); start.Before(oldest) {
			log.Printf("Poll cursor %v is older than retention (%v); resuming from %v",
				start.Format(time.RFC3339), p.config.Retention, oldest.Format(time.RFC3339))
			start = oldest
		}
	}

	if p.objectStore != nil {
		// Objects ingested before a restart hold flows logged up to about
		// now, so only buckets after this poll are fully in the cache.
		p.rollingCache.CoverFrom(end)
		return p.pollObjectStore(ctx, start, end)
	}

	// Everything from the cursor on is written by this process, so it also
	// lands in the cache. The minute holding the cursor may already be
	// partly in the database from before a restart.
	p.rollingCache.CoverFrom(start)
	if !end.After(start) {
		// The cursor is already inside the delay window, for example right
		// after a restart or when the delay was raised. Wait for it to settle.
		return nil
	}

	if p.pollChunk > 0 && end.Sub(start) > p.pollChunk {
		return p.pollChunked(ctx, start, end)
	}
	// If the time range is larger than maxPollChunk, split into chunks
	// to avoid HTTP timeouts on large API responses.
	if end.Sub(start) > maxPollChunk {
		return p.pollChunked(ctx, start, end)
	}

	return p.pollAdaptive(ctx, start, end)
}

// minPollChunk is the smallest range a timed-out fetch is split into.
const minPollChunk = time.Minute

var (
	// splitTimeout is how long a fetch that could still be split may take.
	splitTimeout = 90 * time.Second
	// maxSplitsPerPoll bounds consecutive timeouts before a poll gives up.
	// The next poll resumes at the smaller size.
	maxSplitsPerPoll = 2
	// chunkCooldown is how long a reduced chunk size holds before growing.
	chunkCooldown = time.Hour
)

func (p *Poller) chunkSize() time.Duration {
	if p.pollChunk > 0 {
		return p.pollChunk
	}
	return maxPollChunk
}

func canSplit(span time.Duration) bool { return span >= 2*minPollChunk }

// pollAdaptive fetches one range. When the fetch times out it halves the
// range and keeps that size for later polls. A failed fetch commits
// nothing, so splitting cannot count flows twice.
func (p *Poller) pollAdaptive(ctx context.Context, start, end time.Time) error {
	timeouts := 0
	for cursor := start; cursor.Before(end); {
		next := cursor.Add(p.chunkSize())
		if next.After(end) {
			next = end
		}
		span := next.Sub(cursor)
		limit := flowLogTimeout
		if canSplit(span) {
			limit = min(limit, splitTimeout)
		}
		err := p.pollRangeWithin(ctx, cursor, next, limit)
		if err == nil {
			timeouts = 0
			if p.pollChunk > 0 && span >= p.pollChunk && time.Since(p.pollChunkSet) >= chunkCooldown {
				// Probe a larger size now and then.
				p.pollChunk = (p.pollChunk * 3 / 2).Truncate(time.Second)
				p.pollChunkSet = time.Now()
				if p.pollChunk >= maxPollChunk {
					p.pollChunk = 0
				}
			}
			cursor = next
			continue
		}
		var fetchErr *fetchError
		if ctx.Err() != nil || !errors.As(err, &fetchErr) || !isTimeout(fetchErr.err) || !canSplit(span) {
			return err
		}
		p.pollChunk = max((span / 2).Truncate(time.Second), minPollChunk)
		p.pollChunkSet = time.Now()
		if timeouts++; timeouts > maxSplitsPerPoll {
			return err
		}
		log.Printf("Fetching %s of flow logs timed out; retrying in %s chunks", span, p.pollChunk)
	}
	return nil
}

// fetchError marks a failed fetch, as opposed to a failed commit.
type fetchError struct{ err error }

func (e *fetchError) Error() string { return e.err.Error() }
func (e *fetchError) Unwrap() error { return e.err }

func (p *Poller) pollObjectStore(ctx context.Context, start, end time.Time) error {
	objects, flows, lastProcessed, pollErr := p.objectStore.Poll(ctx, p, start, end)

	// CommitObjectIngest advances the cursor for newly ingested objects, but
	// already-ingested objects do not need another aggregate commit. Persist the
	// source cursor here as well so a restart does not repeatedly scan an old
	// range when a poll only encounters objects already seen.
	if !lastProcessed.IsZero() {
		if err := p.store.UpdatePollState(ctx, p.tailnetIDOrDefault(), lastProcessed); err != nil {
			p.catchUp.wanted = false
			return err
		}
		p.updateIngest(func(st *ingestState) {
			if lastProcessed.After(st.cursor) {
				st.cursor = lastProcessed.UTC().Truncate(time.Second)
			}
		})
		p.rollHoursAhead(ctx, end)
	}
	// Objects committed before a later object failed are still ingested.
	// Count them, or the status undercounts after any partial failure.
	if pollErr == nil || objects > 0 {
		p.mu.Lock()
		p.lastPollTime = time.Now()
		p.lastPollCount = flows
		p.totalPolled += int64(flows)
		p.mu.Unlock()
	}
	if pollErr != nil {
		return pollErr
	}

	log.Printf("Object-store poll processed %d objects and %d flow rows (%v to %v)",
		objects, flows, start.Format(time.RFC3339), lastProcessed.Format(time.RFC3339))
	return nil
}

// pollChunked splits a large time range into sequential chunks, committing
// each chunk independently so that progress is saved on partial failure.
func (p *Poller) pollChunked(ctx context.Context, start, end time.Time) error {
	totalRange := end.Sub(start)
	size := p.chunkSize()
	numChunks := int(totalRange / size)
	if totalRange%size != 0 {
		numChunks++
	}
	log.Printf("Large time range (%v), splitting into %d chunks of %v", totalRange.Round(time.Second), numChunks, size)

	cursor := start
	chunksCompleted := 0
	for cursor.Before(end) {
		chunkEnd := cursor.Add(p.chunkSize())
		if chunkEnd.After(end) {
			chunkEnd = end
		}

		if err := p.pollAdaptive(ctx, cursor, chunkEnd); err != nil {
			log.Printf("Chunk %d/%d failed (%v to %v): %v — stopping backfill, will resume next poll",
				chunksCompleted+1, numChunks,
				cursor.Format(time.RFC3339), chunkEnd.Format(time.RFC3339), err)
			// Progress up to the last successful chunk is already committed, so
			// the next poll can resume from there. Still propagate the failure so
			// poller status and operators can distinguish an incomplete backfill
			// from a successful one.
			return fmt.Errorf("poll chunk %d/%d failed: %w", chunksCompleted+1, numChunks, err)
		}

		chunksCompleted++
		cursor = chunkEnd

		// Check for cancellation between chunks
		select {
		case <-ctx.Done():
			log.Printf("Backfill interrupted after %d/%d chunks", chunksCompleted, numChunks)
			return ctx.Err()
		default:
		}
	}

	log.Printf("Backfill complete: %d chunks processed", chunksCompleted)
	return nil
}

// pollRange fetches and commits logs for a single time range.
func (p *Poller) pollRange(ctx context.Context, start, end time.Time) error {
	return p.pollRangeWithin(ctx, start, end, flowLogTimeout)
}

func (p *Poller) pollRangeWithin(ctx context.Context, start, end time.Time, limit time.Duration) error {
	// Fetch logs from Tailscale API
	fetchCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	logsResp, err := p.tsService.GetNetworkLogsWithContext(fetchCtx,
		start.Format(time.RFC3339),
		end.Format(time.RFC3339),
	)
	if err != nil {
		return &fetchError{err}
	}

	// Convert to flow logs
	flowLogs := p.convertLogs(logsResp)
	if len(flowLogs) == 0 {
		// Update poll state even with no logs. The poll still succeeded, so
		// the status records it, as an object-store poll with no objects does.
		if err := p.store.UpdatePollState(ctx, p.tailnetIDOrDefault(), end); err != nil {
			return err
		}
		p.advanceAPIIngest(end)
		p.mu.Lock()
		p.lastPollTime = time.Now()
		p.lastPollCount = 0
		p.mu.Unlock()
		return nil
	}

	// Pre-aggregate at poll time: node pairs, bandwidth, and traffic stats
	nodePairs, totalBandwidth, nodeBandwidth, trafficStats := p.aggregate(flowLogs)

	// Atomically commit all aggregates + poll state in a single transaction.
	if err := p.store.CommitPollResults(ctx, p.tailnetIDOrDefault(), database.PollResults{
		NodePairs:     nodePairs,
		Bandwidth:     totalBandwidth,
		NodeBandwidth: nodeBandwidth,
		TrafficStats:  trafficStats,
		PollEnd:       end,
	}); err != nil {
		return fmt.Errorf("failed to commit poll results: %w", err)
	}

	p.advanceAPIIngest(end)

	// Update rolling cache for fast live view queries
	p.rollingCache.Update(nodePairs, totalBandwidth, nodeBandwidth, trafficStats)
	p.observeIngest(nodePairs, trafficStats)

	p.mu.Lock()
	p.lastPollTime = time.Now()
	p.lastPollCount = len(flowLogs)
	p.totalPolled += int64(len(flowLogs))
	p.mu.Unlock()

	if len(flowLogs) > 0 {
		log.Printf("Polled %d flow logs, aggregated %d node pairs, %d bandwidth buckets (%v to %v)",
			len(flowLogs), len(nodePairs), len(totalBandwidth),
			start.Format(time.RFC3339), end.Format(time.RFC3339))
	}

	return nil
}

func (p *Poller) cleanup(ctx context.Context) error {
	deleted, err := p.store.Cleanup(ctx, p.tailnetIDOrDefault(), p.config.Retention)
	if err != nil {
		return err
	}
	if deleted > 0 {
		log.Printf("Cleaned up %d old records", deleted)
	}
	if p.deviceCache != nil {
		if pruned := p.deviceCache.PruneFlowOnly(p.config.Retention, time.Now()); pruned > 0 {
			log.Printf("Pruned %d flow-only devices outside retention", pruned)
		}
	}
	return nil
}
