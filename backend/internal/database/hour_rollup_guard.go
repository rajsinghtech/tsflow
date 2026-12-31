package database

import (
	"context"
	"database/sql"
	"fmt"
)

// Builds that predate hour_rollup_ahead would merge hours rolled ahead a
// second time. Every such build advances backfill_state.protocol_bytes_bucket
// at startup, before it rolls any hour, when node_pairs holds a minute past
// that mark. Rolling an hour ahead keeps that mark behind the hour, and a
// trigger on the advance discards the tailnet's hours rolled ahead. The
// older build then rolls them from minute rows as it always did.
//
// This build sets hour_rollup_guard inside its own transaction that advances
// the mark, so its restarts keep those hours.

const discardAheadSQL = `
	DELETE FROM node_pair_hours
	WHERE tailnet_id = NEW.tailnet_id AND bucket IN (
		SELECT bucket FROM hour_rollup_ahead WHERE tailnet_id = NEW.tailnet_id
	);
	DELETE FROM hour_rollup_ahead WHERE tailnet_id = NEW.tailnet_id;`

const aheadUnguardedSQL = `EXISTS (SELECT 1 FROM hour_rollup_ahead WHERE tailnet_id = NEW.tailnet_id)
	AND NOT EXISTS (SELECT 1 FROM hour_rollup_guard)`

var aheadGuardSchema = []string{
	`CREATE TABLE IF NOT EXISTS hour_rollup_guard (id INTEGER PRIMARY KEY)`,
	`CREATE TRIGGER IF NOT EXISTS hour_rollup_ahead_discard
	AFTER UPDATE OF protocol_bytes_bucket ON backfill_state
	WHEN NEW.protocol_bytes_bucket > OLD.protocol_bytes_bucket AND ` + aheadUnguardedSQL + `
	BEGIN` + discardAheadSQL + `
	END`,
}

// armAheadGuard makes sure the next startup advances the protocol mark.
func armAheadGuard(ctx context.Context, tx *sql.Tx, tailnetID string, hour int64) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO backfill_state (tailnet_id, protocol_bytes_bucket, completed_at)
		VALUES (?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(tailnet_id) DO UPDATE SET protocol_bytes_bucket = excluded.protocol_bytes_bucket
		WHERE backfill_state.protocol_bytes_bucket > excluded.protocol_bytes_bucket
	`, tailnetID, hour-1); err != nil {
		return fmt.Errorf("failed to arm hourly rollup guard: %w", err)
	}
	return nil
}

// markProtocolBackfillKeepingAhead advances the protocol mark without
// discarding hours rolled ahead.
func (s *SQLiteStore) markProtocolBackfillKeepingAhead(ctx context.Context, tx *sql.Tx, tailnetID string, bucket int64) error {
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO hour_rollup_guard (id) VALUES (1)`); err != nil {
		return err
	}
	if err := s.markProtocolBackfill(ctx, tx, tailnetID, bucket); err != nil {
		return err
	}
	// Stay armed for the startup after this one.
	var first sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MIN(bucket) FROM hour_rollup_ahead WHERE tailnet_id = ?`, tailnetID).Scan(&first); err != nil {
		return err
	}
	if first.Valid {
		if err := armAheadGuard(ctx, tx, tailnetID, first.Int64); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM hour_rollup_guard`)
	return err
}
