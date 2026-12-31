package services

import (
	"context"
	"log"
)

// startCompaction runs tiered retention beside the poll loop after each
// successful cleanup, and now if cleaned is true. A cleanup that failed
// partway can leave rollups that still need their minute rows, so no pass
// follows it. The first pass on a large database deletes most of its minute
// rows, which must not hold up ingest. The returned func stops it.
func (p *Poller) startCompaction(ctx context.Context, cleaned bool) func() {
	if p.config.MinuteRetention <= 0 {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	requests := make(chan struct{}, 1)
	if cleaned {
		requests <- struct{}{}
	}
	p.compact = requests
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-requests:
				p.compactMinutes(ctx)
			}
		}
	}()
	return func() {
		cancel()
		<-done
		p.compact = nil
	}
}

func (p *Poller) requestCompaction() {
	select {
	case p.compact <- struct{}{}:
	default:
	}
}

func (p *Poller) compactMinutes(ctx context.Context) {
	n, err := p.store.CompactMinutes(ctx, p.tailnetIDOrDefault(), p.config.MinuteRetention)
	if err != nil && ctx.Err() == nil {
		log.Printf("Compacting minute records failed: %v", err)
	}
	if n > 0 {
		log.Printf("Replaced %d minute records older than %v with hourly rollups", n, p.config.MinuteRetention)
	}
}
