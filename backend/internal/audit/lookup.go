package audit

import (
	"context"
	"strings"
	"time"
)

// NodesNamed lists devices whose recorded name is name, ignoring case. A
// name without a dot also matches the first label of a full name, so
// "laptop" finds "laptop.example.ts.net". Newest activity first.
func (s *Store) NodesNamed(ctx context.Context, tailnetID, name string, limit int) ([]NodeRef, error) {
	name = strings.TrimSuffix(strings.TrimSpace(name), ".")
	if name == "" {
		return nil, nil
	}
	match := "target_name = ?"
	args := []any{tailnetID, name}
	if !strings.Contains(name, ".") {
		match = `(target_name = ? OR target_name LIKE ? ESCAPE '\')`
		args = append(args, escapeLike(name)+".%")
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `SELECT target_id, MAX(target_name), MAX(event_time), COUNT(*)
		FROM audit_events WHERE tailnet_id = ? AND target_type = 'NODE' AND target_id != '' AND `+match+`
		GROUP BY target_id ORDER BY MAX(event_time) DESC, target_id LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NodeRef
	for rows.Next() {
		var n NodeRef
		var last int64
		if err := rows.Scan(&n.ID, &n.Name, &last, &n.Events); err != nil {
			return nil, err
		}
		n.LastEvent = time.Unix(0, last).UTC()
		out = append(out, n)
	}
	return out, rows.Err()
}
