package services

import (
	"context"
	"log"
	"sort"
	"time"
)

// minIngestLag is how far ingest may trail now before the missing tail
// counts as unfilled. Object stores upload every few minutes and API polls
// stop behind now, so a shorter tail is normal operation.
const minIngestLag = 30 * time.Minute

const (
	defaultObjectSpan = 5 * time.Minute
	minObjectSpan     = time.Minute
	maxObjectSpan     = time.Hour
)

// TimeSpan is a half-open interval [Start, End).
type TimeSpan struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// Overlaps reports whether the span shares any time with [start, end).
func (s TimeSpan) Overlaps(start, end time.Time) bool {
	return s.Start.Before(end) && start.Before(s.End)
}

// IngestProgress says how far a poller has read its source.
type IngestProgress struct {
	// Cursor is the poll cursor. Everything before it has been read.
	Cursor time.Time
	// PendingObjects counts listed objects that are not ingested yet.
	PendingObjects int
	// Unfilled spans the time whose logs are still waiting to be ingested.
	// Newer data may already be stored after it. Nil when nothing is missing.
	Unfilled *TimeSpan
}

// Missing reports whether [start, end) overlaps the unfilled span.
func (g IngestProgress) Missing(start, end time.Time) bool {
	return g.Unfilled != nil && g.Unfilled.Overlaps(start, end)
}

// ingestState is guarded by Poller.mu.
type ingestState struct {
	cursor  time.Time
	pending int
	gap     *TimeSpan
	span    time.Duration // time one object covers
	// through is when the source was last examined up to. A tail after it
	// longer than the allowed lag is unfilled too.
	through time.Time
}

func (c PollerConfig) ingestLag() time.Duration {
	return max(minIngestLag, 2*c.PollInterval+c.PollDelay)
}

// IngestProgress returns the poller's progress as of now.
func (p *Poller) IngestProgress() IngestProgress {
	if p == nil {
		return IngestProgress{}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.ingestProgressLocked(time.Now())
}

func (p *Poller) ingestProgressLocked(now time.Time) IngestProgress {
	st := p.ingest
	out := IngestProgress{Cursor: st.cursor, PendingObjects: st.pending}
	if st.gap != nil {
		gap := *st.gap
		out.Unfilled = &gap
	}
	if !st.through.IsZero() && now.Sub(st.through) > p.config.ingestLag() {
		tail := TimeSpan{Start: st.through.UTC(), End: now.UTC().Truncate(time.Second)}
		if out.Unfilled != nil && out.Unfilled.Start.Before(tail.Start) {
			tail.Start = out.Unfilled.Start
		}
		out.Unfilled = &tail
	}
	return out
}

func (p *Poller) updateIngest(fn func(*ingestState)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fn(&p.ingest)
}

func (p *Poller) hasIngestGap() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.ingest.gap != nil
}

// seedIngest starts from the saved cursor, so requests served before the
// first poll has looked at the source already see what is missing.
func (p *Poller) seedIngest(ctx context.Context) {
	if p.store == nil || p.tsService == nil && p.objectStore == nil {
		return
	}
	state, err := p.store.GetPollState(ctx, p.tailnetIDOrDefault())
	if err != nil {
		log.Printf("Warning: could not read poll cursor: %v", err)
		return
	}
	now := time.Now()
	from := state.LastPollEnd
	if from.IsZero() {
		from = now.Add(-p.config.InitialBackfill)
	}
	if p.config.Retention > 0 {
		if oldest := now.Add(-p.config.Retention); from.Before(oldest) {
			from = oldest
		}
	}
	p.updateIngest(func(st *ingestState) {
		*st = ingestState{cursor: state.LastPollEnd.UTC(), through: from}
	})
}

// advanceAPIIngest records that API logs up to end are stored.
func (p *Poller) advanceAPIIngest(end time.Time) {
	p.updateIngest(func(st *ingestState) {
		st.cursor = end.UTC()
		st.through = end
	})
}

func (p *Poller) addIngestStats(stats map[string]any) {
	g := p.ingestProgressLocked(time.Now())
	if !g.Cursor.IsZero() {
		stats["cursor"] = g.Cursor
	}
	if g.PendingObjects > 0 {
		stats["pendingObjects"] = g.PendingObjects
	}
	if g.Unfilled != nil {
		stats["unfilled"] = *g.Unfilled
	}
}

// objectBacklog follows the un-ingested objects of one poll.
type objectBacklog struct {
	p       *Poller
	waiting map[string]time.Time
	// reported holds the waiting objects that make up the unfilled span.
	reported map[string]bool
	span     time.Duration
}

// objectSpan estimates how much time one object covers from the spacing of
// the listed objects.
func objectSpan(listed []flowObject) time.Duration {
	var gaps []time.Duration
	for i := 1; i < len(listed); i++ {
		if d := listed[i].logTime.Sub(listed[i-1].logTime); d > 0 {
			gaps = append(gaps, d)
		}
	}
	if len(gaps) == 0 {
		return defaultObjectSpan
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
	return min(max(gaps[len(gaps)/2], minObjectSpan), maxObjectSpan)
}

// beginObjectBacklog publishes what a listing found before any object is
// read, because one batch can take many minutes.
func (p *Poller) beginObjectBacklog(listed, pending, selected []flowObject, end time.Time) *objectBacklog {
	b := &objectBacklog{
		p:        p,
		waiting:  make(map[string]time.Time, len(pending)),
		reported: make(map[string]bool),
		span:     objectSpan(listed),
	}
	recent := end.Add(-p.config.ingestLag())
	deferred := len(pending) > len(selected)
	backlogged := deferred || p.hasIngestGap() || len(pending) > 0 && pending[0].logTime.Before(recent)
	chosen := make(map[string]bool, len(selected))
	for _, obj := range selected {
		chosen[obj.key] = true
	}
	var lastDeferred time.Time
	for _, obj := range pending {
		b.waiting[obj.key] = obj.logTime
		if !chosen[obj.key] {
			b.reported[obj.key] = true
			lastDeferred = obj.logTime
		}
	}
	if backlogged {
		for _, obj := range selected {
			// Objects that just arrived and are being read now are normal
			// lag. Counting them would stretch the span over filled time.
			if obj.logTime.Before(recent) || deferred && !obj.logTime.After(lastDeferred) {
				b.reported[obj.key] = true
			}
		}
	}
	p.updateIngest(func(st *ingestState) {
		b.publish(st)
		st.through = end
	})
	return b
}

func (b *objectBacklog) done(key string) {
	delete(b.waiting, key)
	if b.reported[key] {
		delete(b.reported, key)
		b.p.updateIngest(b.publish)
	}
}

// finish reports every object the poll left behind.
func (b *objectBacklog) finish() {
	for key := range b.waiting {
		b.reported[key] = true
	}
	b.p.updateIngest(b.publish)
}

func (b *objectBacklog) publish(st *ingestState) {
	st.pending = len(b.reported)
	st.span = b.span
	if len(b.reported) == 0 {
		st.gap = nil
		return
	}
	var first, last time.Time
	for key := range b.reported {
		at := b.waiting[key]
		if first.IsZero() || at.Before(first) {
			first = at
		}
		if at.After(last) {
			last = at
		}
	}
	// An object's name can mark either end of the time its flows cover.
	st.gap = &TimeSpan{Start: first.Add(-b.span).UTC(), End: last.Add(b.span).UTC()}
}

// rollHoursAhead rolls up the filled hours after the objects a poll left
// pending. The cursor stays before those objects, so the usual rollup does
// not reach these hours until the backlog is done.
func (p *Poller) rollHoursAhead(ctx context.Context, end time.Time) {
	p.mu.RLock()
	gap, span := p.ingest.gap, p.ingest.span
	p.mu.RUnlock()
	if gap == nil {
		return
	}
	// The next object to arrive may still hold flows from just before end.
	p.store.RollHoursAhead(ctx, p.tailnetIDOrDefault(), gap.End, end.Add(-span))
}
