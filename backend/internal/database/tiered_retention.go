package database

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"time"
)

// Tiered retention keeps minute pair rows for a shorter window than hourly
// rollups. retention_tiers.hourly_until is the hour boundary before which a
// tailnet's pairs exist only in node_pair_hours. Readers go by that stored
// boundary, so hours compacted earlier stay readable after the option is
// turned off.
//
// The boundary never passes the rollup mark. A read that reaches before it
// is widened to whole hours there. bandwidth and traffic_stats hold one row
// per minute and are kept, but are read over the same widened window.

func (s *SQLiteStore) ensureTierSchema(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS retention_tiers (
			tailnet_id TEXT PRIMARY KEY,
			hourly_until INTEGER NOT NULL,
			rows INTEGER NOT NULL DEFAULT 0
		) WITHOUT ROWID
	`); err != nil {
		return fmt.Errorf("failed to create retention_tiers: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, keepTierMetadataSQL); err != nil {
		return fmt.Errorf("failed to create retention tier trigger: %w", err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM retention_tiers`).Scan(&n); err != nil {
		return err
	}
	s.tiered.Store(n > 0)
	return nil
}

func readHourlyUntil(ctx context.Context, q queryRower, tailnetID string) (int64, error) {
	var until int64
	err := q.QueryRowContext(ctx, `SELECT hourly_until FROM retention_tiers WHERE tailnet_id = ?`, tailnetID).Scan(&until)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("failed to read retention tier: %w", err)
	}
	return until, nil
}

// hourlyUntil is readHourlyUntil that skips the lookup in a database that
// never used tiered retention.
func (s *SQLiteStore) hourlyUntil(ctx context.Context, q queryRower, tailnetID string) (int64, error) {
	if !s.tiered.Load() {
		return 0, nil
	}
	return readHourlyUntil(ctx, q, tailnetID)
}

// widenToHours moves the ends of [start, end) that fall before until out to
// whole hours.
func widenToHours(start, end, until int64) (int64, int64) {
	if until <= 0 || start >= until || start >= end {
		return start, end
	}
	if start > 0 {
		start = floorHour(start)
	}
	if end < until && end > 0 {
		end = ceilHour(end)
	}
	return start, end
}

// HourlyWindow is how a read over a window is served when part of it has
// only hourly data.
type HourlyWindow struct {
	// Until is where minute data begins.
	Until time.Time
	// Start and End are the window actually read.
	Start, End time.Time
}

// TieredWindow returns the window a read of [start, end) covers. ok is false
// when minute data covers all of it.
func (s *SQLiteStore) TieredWindow(ctx context.Context, tailnetID string, start, end time.Time) (HourlyWindow, bool, error) {
	until, err := s.hourlyUntil(ctx, s.db, tailnetID)
	if err != nil || until <= 0 {
		return HourlyWindow{}, false, err
	}
	lo, hi := start.UTC().Unix(), end.UTC().Unix()
	if lo >= until || lo >= hi {
		return HourlyWindow{}, false, nil
	}
	wlo, whi := widenToHours(lo, hi, until)
	var first sql.NullInt64
	if err := s.db.QueryRowContext(ctx, rolledHourSeekSQL, tailnetID, 0, until).Scan(&first); err != nil {
		return HourlyWindow{}, false, err
	}
	if !first.Valid || hi <= first.Int64 {
		// The window ends before anything is stored.
		return HourlyWindow{}, false, nil
	}
	w := HourlyWindow{Until: time.Unix(until, 0).UTC(), Start: time.Unix(wlo, 0).UTC(), End: end}
	if whi != hi {
		w.End = time.Unix(whi, 0).UTC()
	}
	return w, true, nil
}

// tieredBuckets returns the window and bucket size a bucketed read uses.
func (s *SQLiteStore) tieredBuckets(ctx context.Context, q queryRower, tailnetID string, start, end, bs int64) (int64, int64, int64, error) {
	until, err := s.hourlyUntil(ctx, q, tailnetID)
	if err != nil || until <= 0 || start >= until {
		return start, end, bs, err
	}
	start, end = widenToHours(start, end, until)
	return start, end, max(bs, hourSeconds), nil
}

// CompactMinutes retires the minute pair rows of every whole hour older than
// keep. Only hours already rolled up are retired. It returns the number of
// minute rows deleted.
func (s *SQLiteStore) CompactMinutes(ctx context.Context, tailnetID string, keep time.Duration) (int64, error) {
	if err := checkTailnetID(tailnetID); err != nil {
		return 0, err
	}
	if keep <= 0 {
		return 0, nil
	}
	drop, err := s.advanceTier(ctx, tailnetID, floorHour(time.Now().UTC().Add(-keep).Unix()))
	if err != nil || drop <= 0 {
		return 0, err
	}
	var total int64
	for {
		n, done, err := s.dropMinuteSlice(ctx, tailnetID, drop)
		total += n
		if err != nil || done {
			return total, err
		}
	}
}

// advanceTier moves the boundary up to target, in a commit of its own before
// any minute row goes, and returns the boundary now in effect.
func (s *SQLiteStore) advanceTier(ctx context.Context, tailnetID string, target int64) (int64, error) {
	unlock := s.lockTailnet(tailnetID)
	defer unlock()
	tx, err := s.beginWrite(ctx, tailnetID)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	until, err := readHourlyUntil(ctx, tx, tailnetID)
	if err != nil {
		return 0, err
	}
	mark, err := readHourMark(ctx, tx, tailnetID)
	if err != nil || mark < 0 {
		return until, err
	}
	target = min(target, floorHour(mark+minuteSeconds))
	if target <= until {
		return until, nil
	}
	legacy, err := readHourLegacy(ctx, tx, tailnetID)
	if err != nil {
		return 0, err
	}
	if legacy {
		// Protocol totals of legacy rollups are read from minute rows.
		log.Printf("Tiered retention skipped for tailnet %s: its rollups still need minute rows", tailnetID)
		return until, nil
	}
	var added int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM node_pair_hours WHERE tailnet_id = ? AND bucket >= ? AND bucket < ?`,
		tailnetID, until, target).Scan(&added); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO retention_tiers (tailnet_id, hourly_until, rows) VALUES (?, ?, ?)
		ON CONFLICT(tailnet_id) DO UPDATE SET
			hourly_until = excluded.hourly_until,
			rows = retention_tiers.rows + excluded.rows
	`, tailnetID, target, added); err != nil {
		return 0, fmt.Errorf("failed to record retention tier: %w", err)
	}
	s.tiered.Store(true)
	return target, s.commitWrite(tx, tailnetID)
}

func (s *SQLiteStore) dropMinuteSlice(ctx context.Context, tailnetID string, before int64) (int64, bool, error) {
	unlock := s.lockTailnet(tailnetID)
	defer unlock()
	tx, err := s.beginWrite(ctx, tailnetID)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var oldest sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MIN(bucket) FROM node_pairs WHERE tailnet_id = ? AND bucket < ?`, tailnetID, before).Scan(&oldest); err != nil {
		return 0, false, err
	}
	upTo := before
	if oldest.Valid {
		upTo = min(oldest.Int64+cleanupSliceSeconds, before)
	}
	var total int64
	for _, table := range []string{"node_pairs", "bandwidth_by_node"} {
		res, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE tailnet_id = ? AND bucket < ?`, tailnetID, upTo)
		if err != nil {
			return 0, false, fmt.Errorf("failed to compact %s: %w", table, err)
		}
		n, _ := res.RowsAffected()
		total += n
	}
	if err := pruneBucketRows(ctx, tx, tailnetID, upTo); err != nil {
		return 0, false, err
	}
	if err := s.commitWrite(tx, tailnetID); err != nil {
		return 0, false, err
	}
	return total, upTo >= before, nil
}

// tieredCutoff rounds a retention cutoff inside the hourly tier down to a
// whole hour. An hour there cannot be split, and nothing may rebuild it from
// minute rows.
func (s *SQLiteStore) tieredCutoff(ctx context.Context, tailnetID string, cutoff int64) (int64, error) {
	until, err := s.hourlyUntil(ctx, s.db, tailnetID)
	if err != nil || cutoff >= until || cutoff <= 0 {
		return cutoff, err
	}
	return floorHour(cutoff), nil
}

// pruneTier recounts the hourly rows left after retention, and forgets the
// tier once retention has passed it.
func (s *SQLiteStore) pruneTier(ctx context.Context, tx *sql.Tx, tailnetID string, cutoff int64) error {
	until, err := s.hourlyUntil(ctx, tx, tailnetID)
	if err != nil || until <= 0 {
		return err
	}
	if cutoff >= until {
		_, err = tx.ExecContext(ctx, `DELETE FROM retention_tiers WHERE tailnet_id = ?`, tailnetID)
		return err
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE retention_tiers SET rows = (
			SELECT COUNT(*) FROM node_pair_hours WHERE tailnet_id = ? AND bucket >= ? AND bucket < ?
		) WHERE tailnet_id = ?`, tailnetID, cutoff, until, tailnetID)
	return err
}

// tierRange returns the first and last hour stored in the hourly tier and
// the number of rows there.
func tierRange(ctx context.Context, q queryRower, tailnetID string) (first, last sql.NullInt64, rows int64, err error) {
	var until int64
	err = q.QueryRowContext(ctx, `SELECT hourly_until, rows FROM retention_tiers WHERE tailnet_id = ?`, tailnetID).Scan(&until, &rows)
	if err == sql.ErrNoRows {
		return first, last, 0, nil
	}
	if err != nil {
		return first, last, 0, err
	}
	err = q.QueryRowContext(ctx, `
		SELECT (SELECT MIN(bucket) FROM node_pair_hours WHERE tailnet_id = ? AND bucket < ?),
		       (SELECT MAX(bucket) FROM node_pair_hours WHERE tailnet_id = ? AND bucket < ?)`,
		tailnetID, until, tailnetID, until).Scan(&first, &last)
	return first, last, rows, err
}

// tieredDataRange extends a data range read from minute rows over the
// hourly tier.
func tieredDataRange(ctx context.Context, q rowQuerier, tailnetID string, dr *DataRange) (*DataRange, error) {
	first, last, rows, err := tierRange(ctx, q, tailnetID)
	if err != nil || !first.Valid {
		return dr, err
	}
	until, err := readHourlyUntil(ctx, q, tailnetID)
	if err != nil {
		return nil, err
	}
	start := first.Int64
	coverage, err := coverageBuckets(ctx, q, tailnetID)
	if err != nil {
		return nil, err
	}
	if trimmed, ok := continuousBucketStart(coverage); ok && trimmed < until {
		start = max(trimmed, first.Int64)
	}
	out := *dr
	if dr.Count == 0 && dr.Latest.IsZero() {
		out.Latest = time.Unix(last.Int64+hourSeconds, 0).UTC()
	}
	out.Earliest = time.Unix(start, 0).UTC()
	out.Count += max(rows, 1)
	edge := time.Unix(until, 0).UTC()
	out.HourlyUntil = &edge
	return &out, nil
}

// keepTierMetadataSQL spares the metadata of nodes that only the hourly tier
// still names. It is a trigger so that the cleanup of a build from before
// tiered retention, which looks only at node_pairs, spares them too.
const keepTierMetadataSQL = `
	CREATE TRIGGER IF NOT EXISTS retention_tiers_keep_metadata
	BEFORE DELETE ON node_metadata
	WHEN EXISTS (
		SELECT 1 FROM retention_tiers t
		WHERE t.tailnet_id = OLD.tailnet_id AND (
			EXISTS (SELECT 1 FROM node_pair_hours h WHERE h.tailnet_id = OLD.tailnet_id AND h.src_node_id = OLD.node_id AND h.bucket < t.hourly_until)
			OR EXISTS (SELECT 1 FROM node_pair_hours h WHERE h.tailnet_id = OLD.tailnet_id AND h.dst_node_id = OLD.node_id AND h.bucket < t.hourly_until)
		)
	)
	BEGIN
		SELECT RAISE(IGNORE);
	END`
