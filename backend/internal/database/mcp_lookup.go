package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// touchingClause keeps rows with either end in ids. The list travels as one
// JSON argument, so its length is not bound by SQLite's variable limit.
func touchingClause(ids []string) (string, []any) {
	encoded, _ := json.Marshal(ids)
	list := string(encoded)
	return " AND (src_node_id IN (SELECT value FROM json_each(?)) OR dst_node_id IN (SELECT value FROM json_each(?)))", []any{list, list}
}

// HasNodeID reports whether any stored pair, of any traffic type, has
// nodeID as one of its ends.
func (s *SQLiteStore) HasNodeID(ctx context.Context, tailnetID, nodeID string) (bool, error) {
	if err := checkTailnetID(tailnetID); err != nil {
		return false, err
	}
	for _, table := range []string{"node_pair_hours", "node_pairs"} {
		for _, col := range []string{"src_node_id", "dst_node_id"} {
			var one int
			err := s.db.QueryRowContext(ctx, "SELECT 1 FROM "+table+" WHERE tailnet_id = ? AND "+col+" = ? LIMIT 1", tailnetID, nodeID).Scan(&one)
			if err == nil {
				return true, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return false, fmt.Errorf("failed to look up node id: %w", err)
			}
		}
	}
	return false, nil
}

// DistinctPairsTouching lists the distinct stored pairs in the window that
// have either end in nodeIDs.
func (s *SQLiteStore) DistinctPairsTouching(ctx context.Context, tailnetID string, nodeIDs []string, start, end time.Time, trafficTypes []string) ([][2]string, error) {
	if err := checkTailnetID(tailnetID); err != nil {
		return nil, err
	}
	nodeIDs = dedupeIDs(nodeIDs)
	if len(nodeIDs) == 0 || start.UTC().Unix() >= end.UTC().Unix() {
		return nil, nil
	}
	plan, err := s.hourPlan(ctx, s.db, tailnetID, start.UTC().Unix(), end.UTC().Unix(), 0)
	if err != nil {
		return nil, err
	}
	clause, args := countedTrafficClause(trafficTypes)
	touch, touchArgs := touchingClause(nodeIDs)
	source, args := plan.unionPairRows(tailnetID, "src_node_id, dst_node_id", "src_node_id, dst_node_id", clause+touch, append(args, touchArgs...))
	if source == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT src_node_id, dst_node_id FROM ("+source+") AS pair_rows", args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list distinct pairs: %w", err)
	}
	defer rows.Close()
	var pairs [][2]string
	for rows.Next() {
		var pair [2]string
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			return nil, fmt.Errorf("failed to scan distinct pair: %w", err)
		}
		pairs = append(pairs, pair)
	}
	return pairs, rows.Err()
}
