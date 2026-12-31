package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"
)

// retentionTables hold flow rows keyed by tailnet and bucket.
var retentionTables = []string{"node_pairs", "node_pair_hours", "bandwidth", "traffic_stats"}

// ensureRetentionReview lists, once per database, the tailnets that held
// flow data before this build first opened it. A new database lists none.
func (s *SQLiteStore) ensureRetentionReview(ctx context.Context) error {
	exists, err := s.tableExists(ctx, "retention_review")
	if err != nil || exists {
		return err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE retention_review (tailnet_id TEXT PRIMARY KEY) WITHOUT ROWID`); err != nil {
		return err
	}
	for _, table := range retentionTables {
		after := ""
		for {
			var next string
			err := tx.QueryRowContext(ctx, `SELECT tailnet_id FROM `+table+` WHERE tailnet_id > ? ORDER BY tailnet_id LIMIT 1`, after).Scan(&next)
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return fmt.Errorf("failed to list stored tailnets: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO retention_review (tailnet_id) VALUES (?)`, next); err != nil {
				return err
			}
			after = next
		}
	}
	return tx.Commit()
}

// RetentionReviewPending reports whether a tailnet holds data from an
// earlier release whose retention has not been settled.
func (s *SQLiteStore) RetentionReviewPending(ctx context.Context, tailnetID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM retention_review WHERE tailnet_id = ?`, tailnetID).Scan(&n)
	return n > 0, err
}

// SettleRetentionReview records that the tailnet's retention is settled.
func (s *SQLiteStore) SettleRetentionReview(ctx context.Context, tailnetID string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM retention_review WHERE tailnet_id = ?`, tailnetID)
	return err
}

// HasIngestedObjects reports whether a tailnet ever read from object storage
// and still remembers it.
func (s *SQLiteStore) HasIngestedObjects(ctx context.Context, tailnetID string) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM ingested_objects WHERE tailnet_id = ?)`, tailnetID).Scan(&found)
	return found, err
}

// OldestFlow returns the start of the oldest stored flow bucket of a
// tailnet, or the zero time when it has none.
func (s *SQLiteStore) OldestFlow(ctx context.Context, tailnetID string) (time.Time, error) {
	var oldest sql.NullInt64
	for _, table := range retentionTables {
		var b sql.NullInt64
		if err := s.db.QueryRowContext(ctx, `SELECT MIN(bucket) FROM `+table+` WHERE tailnet_id = ?`, tailnetID).Scan(&b); err != nil {
			return time.Time{}, fmt.Errorf("failed to read the oldest flow: %w", err)
		}
		if b.Valid && (!oldest.Valid || b.Int64 < oldest.Int64) {
			oldest = b
		}
	}
	if !oldest.Valid {
		return time.Time{}, nil
	}
	return time.Unix(oldest.Int64, 0).UTC(), nil
}

// MigrationBackup returns the path and age of the copy written before the
// tailnet migration, if one is still there.
func (s *SQLiteStore) MigrationBackup() (string, time.Duration, bool) {
	path := migrationBackupPath(s.dbPath)
	info, err := os.Stat(path)
	if err != nil {
		return "", 0, false
	}
	return path, time.Since(info.ModTime()), true
}
