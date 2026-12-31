package database

import (
	"context"
	"database/sql"
	"sync/atomic"
)

// pruneSeq counts one tailnet's retention commits. A retention slice deletes
// the rollups of hours that expired whole and leaves the stale rollup of the
// hour it splits (see deferHourRollups). A graph read that planned before
// such a commit and reads its closed spans after it could miss the first
// and still count the second.
type pruneSeq struct {
	started, finished atomic.Uint64
	// below is the latest time any retention commit of this process touched.
	below atomic.Int64
}

// commitPrune is commitWrite for a transaction that prunes rows before
// below. The caller holds the tailnet lock.
func (s *SQLiteStore) commitPrune(tx *sql.Tx, tailnetID string, below int64) error {
	p := &s.commitSeqFor(tailnetID).prune
	if below > p.below.Load() {
		p.below.Store(below)
	}
	p.started.Add(1)
	defer p.finished.Add(1)
	return s.commitWrite(tx, tailnetID)
}

// readNodePairsConsistent reads again when retention pruned part of the
// window during the read, the last time on one snapshot.
func (s *SQLiteStore) readNodePairsConsistent(ctx context.Context, tailnetID string, start, end int64, read func() ([]NodePairAggregate, error)) ([]NodePairAggregate, error) {
	p := &s.commitSeqFor(tailnetID).prune
	for range 2 {
		// finished first, as in commitSeq.quiet.
		finished := p.finished.Load()
		since := p.started.Load()
		aggs, err := read()
		if err != nil {
			return nil, err
		}
		if since == finished && p.started.Load() == since || start >= p.below.Load() {
			return aggs, nil
		}
	}
	tx, err := s.beginRead(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	plan, err := s.snapshotHourPlan(ctx, tx, tailnetID, start, end)
	if err != nil {
		return nil, err
	}
	grouped := make(map[pairGroupKey]*pairGroup)
	if err := collectPairGroups(ctx, tx, tailnetID, plan, grouped); err != nil {
		return nil, err
	}
	return sortedPairAggregates(grouped)
}
