package database

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math"
	"time"
)

// Hours rolled ahead of the mark.
//
// While an object-store backlog replays, the cursor and the rollup mark stay
// at its oldest object, but the newest hours are already stored. Those whole
// hours are rolled up one by one and listed in hour_rollup_ahead. Their rows
// live in node_pair_hours like any other rolled hour, and later writes into
// them update both tables. When the mark reaches such an hour it adopts the
// rows instead of merging the minutes again.
//
// An hour listed here always starts after the mark and holds every minute
// stored in it. Once rolled, an hour stays rolled until retention removes it.

func (s *SQLiteStore) ensureAheadRollupSchema(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS hour_rollup_ahead (
			tailnet_id TEXT NOT NULL,
			bucket INTEGER NOT NULL,
			PRIMARY KEY (tailnet_id, bucket)
		) WITHOUT ROWID
	`)
	if err != nil {
		return fmt.Errorf("failed to create hour_rollup_ahead: %w", err)
	}
	for _, stmt := range aheadGuardSchema {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("failed to create hourly rollup guard: %w", err)
		}
	}
	return nil
}

func floorHour(unix int64) int64 { return (unix / hourSeconds) * hourSeconds }

func ceilHour(unix int64) int64 {
	if unix <= 0 {
		return 0
	}
	return floorHour(unix + hourSeconds - 1)
}

// readAheadHours lists the hours rolled ahead of the mark that start in
// [from, until), oldest first.
func readAheadHours(ctx context.Context, q queryRower, tailnetID string, from, until int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT bucket FROM hour_rollup_ahead
		WHERE tailnet_id = ? AND bucket >= ? AND bucket < ?
		ORDER BY bucket
	`, tailnetID, from, until)
	if err != nil {
		return nil, fmt.Errorf("failed to read hours rolled ahead: %w", err)
	}
	defer rows.Close()
	var hours []int64
	for rows.Next() {
		var h int64
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		hours = append(hours, h)
	}
	return hours, rows.Err()
}

func aheadHourSet(ctx context.Context, q queryRower, tailnetID string, from, to int64) (map[int64]bool, error) {
	hours, err := readAheadHours(ctx, q, tailnetID, floorHour(from), to+1)
	if err != nil || len(hours) == 0 {
		return nil, err
	}
	set := make(map[int64]bool, len(hours))
	for _, h := range hours {
		set[h] = true
	}
	return set, nil
}

func isAheadHour(ctx context.Context, q queryRower, tailnetID string, hour int64) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM hour_rollup_ahead WHERE tailnet_id = ? AND bucket = ?`, tailnetID, hour).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func forgetAheadHours(ctx context.Context, exec sqlExecer, tailnetID string, from, until int64) error {
	if _, err := exec.ExecContext(ctx, `DELETE FROM hour_rollup_ahead WHERE tailnet_id = ? AND bucket >= ? AND bucket < ?`, tailnetID, from, until); err != nil {
		return fmt.Errorf("failed to forget hours rolled ahead: %w", err)
	}
	return nil
}

// RollHoursAhead rolls up every whole hour inside [from, until) that lies
// after the rollup mark. Each hour is its own transaction. Failures are
// logged; the next call tries again.
func (s *SQLiteStore) RollHoursAhead(ctx context.Context, tailnetID string, from, until time.Time) {
	if err := s.rollHoursAhead(ctx, tailnetID, from.UTC().Unix(), until.UTC().Unix()); err != nil && ctx.Err() == nil {
		log.Printf("Hour rollup ahead tailnet=%s failed, will retry on the next poll: %v", tailnetID, err)
	}
}

func (s *SQLiteStore) rollHoursAhead(ctx context.Context, tailnetID string, from, until int64) error {
	if err := checkTailnetID(tailnetID); err != nil {
		return err
	}
	from, until = ceilHour(from), floorHour(max(until, 0))
	if from >= until {
		return nil
	}
	started := time.Now()
	var rows int64
	hours := 0
	for from < until {
		next, n, err := s.rollOneHourAhead(ctx, tailnetID, from, until)
		if err != nil {
			return err
		}
		if next < 0 {
			break
		}
		if n > 0 {
			rows += n
			hours++
		}
		from = next + hourSeconds
	}
	if rows > 0 {
		log.Printf("Hour rollup ahead of cursor tailnet=%s rows=%d hours=%d took=%s", tailnetID, rows, hours, time.Since(started).Round(time.Millisecond))
	}
	return nil
}

// rollOneHourAhead rolls the first hour in [from, until) that has minutes
// and is not rolled yet. It returns that hour, or -1 when none is left.
func (s *SQLiteStore) rollOneHourAhead(ctx context.Context, tailnetID string, from, until int64) (int64, int64, error) {
	unlock := s.lockTailnet(tailnetID)
	defer unlock()
	tx, err := s.beginWrite(ctx, tailnetID)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to begin hourly rollup: %w", err)
	}
	defer tx.Rollback()
	mark, err := readHourMark(ctx, tx, tailnetID)
	if err != nil {
		return 0, 0, err
	}
	if mark >= 0 {
		from = max(from, ceilHour(mark+minuteSeconds))
	}
	rolled, err := readAheadHours(ctx, tx, tailnetID, from, until)
	if err != nil {
		return 0, 0, err
	}
	// Look for minutes only between the hours already rolled.
	hour := int64(-1)
	lo := from
	for i := 0; i <= len(rolled) && hour < 0; i++ {
		hi := until
		if i < len(rolled) {
			hi = rolled[i]
		}
		if lo < hi {
			var next sql.NullInt64
			if err := tx.QueryRowContext(ctx, minuteSeekMinSQL, tailnetID, lo, hi).Scan(&next); err != nil {
				return 0, 0, err
			}
			if next.Valid {
				hour = floorHour(next.Int64)
			}
		}
		lo = hi + hourSeconds
	}
	if hour < 0 {
		return -1, 0, nil
	}
	// Nothing after the mark should be in node_pair_hours. Start clean so
	// the hour equals its minutes whatever an older build left there.
	if _, err := tx.ExecContext(ctx, `DELETE FROM node_pair_hours WHERE tailnet_id = ? AND bucket = ?`, tailnetID, hour); err != nil {
		return 0, 0, err
	}
	n, legacy, err := mergeMinutesIntoHour(ctx, tx, tailnetID, hour, hour-1, hour+hourSeconds)
	if err != nil {
		return 0, 0, err
	}
	if err := armAheadGuard(ctx, tx, tailnetID, hour); err != nil {
		return 0, 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO hour_rollup_ahead (tailnet_id, bucket) VALUES (?, ?)`, tailnetID, hour); err != nil {
		return 0, 0, fmt.Errorf("failed to record hour rolled ahead: %w", err)
	}
	if legacy {
		if err := setHourLegacy(ctx, tx, tailnetID); err != nil {
			return 0, 0, err
		}
	}
	if err := s.commitWriteTouching(tx, tailnetID, hourTouches{hour: {}}); err != nil {
		return 0, 0, fmt.Errorf("failed to commit hourly rollup: %w", err)
	}
	return hour, n, nil
}

// rollNextHourChunkCached is rollNextHourChunk that also returns the hour it
// closed, for the caller to drop from the closed-hour cache. A graph read
// that raced retention dropping an hour rolled ahead can leave that hour
// cached empty.
func rollNextHourChunkCached(ctx context.Context, tx *sql.Tx, tailnetID string, closedThrough int64) (int64, bool, hourTouches, error) {
	before, err := readHourMark(ctx, tx, tailnetID)
	if err != nil {
		return 0, false, nil, err
	}
	n, done, err := rollNextHourChunk(ctx, tx, tailnetID, closedThrough)
	if err != nil {
		return 0, false, nil, err
	}
	after, err := readHourMark(ctx, tx, tailnetID)
	if err != nil {
		return 0, false, nil, err
	}
	if after <= before {
		return n, done, nil, nil
	}
	return n, done, hourTouches{floorHour(after): {}}, nil
}

// adoptAheadHour moves the mark over hour when it was rolled ahead. adopted
// is false when it was not. stop is true when closedThrough ends inside the
// hour, which leaves the hour ahead of the mark for a later pass.
func adoptAheadHour(ctx context.Context, tx *sql.Tx, tailnetID string, hour, closedThrough int64) (adopted, stop bool, err error) {
	ahead, err := isAheadHour(ctx, tx, tailnetID, hour)
	if err != nil || !ahead {
		return false, false, err
	}
	end := hour + hourSeconds
	if end > closedThrough {
		return false, true, nil
	}
	if err := forgetAheadHours(ctx, tx, tailnetID, math.MinInt64, end); err != nil {
		return false, false, err
	}
	return true, false, setHourMark(ctx, tx, tailnetID, end-minuteSeconds)
}

// dropAheadHours returns every hour rolled ahead that starts before cutoff
// to minute rows. Each retention transaction calls it, so no such hour
// outlives the minutes it was built from. It returns the hours dropped, for
// the closed-hour cache.
func dropAheadHours(ctx context.Context, tx *sql.Tx, tailnetID string, cutoff int64) (hourTouches, error) {
	hours, err := readAheadHours(ctx, tx, tailnetID, math.MinInt64, cutoff)
	if err != nil || len(hours) == 0 {
		return nil, err
	}
	dropped := hourTouches{}
	for _, h := range hours {
		dropped.add(h)
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM node_pair_hours
		WHERE tailnet_id = ? AND bucket IN (
			SELECT bucket FROM hour_rollup_ahead WHERE tailnet_id = ? AND bucket < ?
		)`, tailnetID, tailnetID, cutoff); err != nil {
		return nil, fmt.Errorf("failed to cleanup hours rolled ahead: %w", err)
	}
	return dropped, forgetAheadHours(ctx, tx, tailnetID, math.MinInt64, cutoff)
}

// withAheadHours moves the whole hours rolled ahead out of the plan's
// minute spans and into its hour spans.
func withAheadHours(plan hourPlan, ahead []int64) hourPlan {
	if len(ahead) == 0 || len(plan.minutes) == 0 {
		return plan
	}
	out := plan
	out.minutes, out.hours, out.ahead = nil, nil, nil
	hours := plan.hours
	for _, span := range plan.minutes {
		for len(hours) > 0 && hours[0][0] < span[0] {
			out.hours = append(out.hours, hours[0])
			hours = hours[1:]
		}
		lo := span[0]
		first := len(out.ahead)
		for _, h := range ahead {
			if h < lo || h+hourSeconds > span[1] {
				continue
			}
			if lo < h {
				out.minutes = append(out.minutes, [2]int64{lo, h})
			}
			out.ahead = appendSpan(out.ahead, h, h+hourSeconds)
			lo = h + hourSeconds
		}
		out.hours = append(out.hours, out.ahead[first:]...)
		if lo < span[1] {
			out.minutes = append(out.minutes, [2]int64{lo, span[1]})
		}
	}
	out.hours = append(out.hours, hours...)
	return out
}

func appendSpan(spans [][2]int64, lo, hi int64) [][2]int64 {
	if n := len(spans); n > 0 && spans[n-1][1] == lo {
		spans[n-1][1] = hi
		return spans
	}
	return append(spans, [2]int64{lo, hi})
}

// splitHours is splitClosedHours for a plan that may hold hours rolled
// ahead of the mark. Those follow the hours behind the mark and are closed.
func (p hourPlan) splitHours() (closed, open [][2]int64) {
	closed, open = splitClosedHours(p.hours[:len(p.hours)-len(p.ahead)], p.mark)
	return append(closed, p.ahead...), open
}

// planAheadHours extends a plan built from the mark with the hours rolled
// ahead of it.
func planAheadHours(ctx context.Context, q queryRower, tailnetID string, mark int64, plan hourPlan) (hourPlan, error) {
	if len(plan.minutes) == 0 {
		return plan, nil
	}
	lo, hi := plan.minutes[0][0], plan.minutes[0][1]
	for _, span := range plan.minutes[1:] {
		lo, hi = min(lo, span[0]), max(hi, span[1])
	}
	lo = max(ceilHour(lo), mark+1)
	if hi-lo < hourSeconds {
		return plan, nil
	}
	ahead, err := readAheadHours(ctx, q, tailnetID, lo, hi)
	if err != nil {
		return hourPlan{}, err
	}
	return withAheadHours(plan, ahead), nil
}

// startupRollupLimit is how far startup rolls a tailnet. For a tailnet fed
// from an object store it stops at the cursor: minutes after the cursor
// belong to a backlog that is still being filled, and rolling them here
// would hold up startup and send the rest of the backlog down the slower
// late-write path. The poller rolls those hours once they are filled.
func (s *SQLiteStore) startupRollupLimit(ctx context.Context, tailnetID string, closedThrough int64) (int64, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM ingested_objects WHERE tailnet_id = ? LIMIT 1`, tailnetID).Scan(&one)
	if err == sql.ErrNoRows {
		return closedThrough, nil
	}
	if err != nil {
		return 0, err
	}
	state, err := s.GetPollState(ctx, tailnetID)
	if err != nil {
		return 0, err
	}
	if state.LastPollEnd.IsZero() {
		return 0, nil
	}
	return min(closedThrough, floorHour(max(state.LastPollEnd.UTC().Unix(), 0))), nil
}
