package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

func unorderedPair(a, b string) [2]string {
	if b < a {
		a, b = b, a
	}
	return [2]string{a, b}
}

// aliasRepeats lists stored window pairs that are not new once alternate ids
// of one device count as that device: pairs the lookback holds under another
// id, and a device talking to itself under two ids. Such pairs always have
// an alternate id on one end, in the window or in the lookback, so only
// devices seen under an alternate id are examined.
func aliasRepeats(ctx context.Context, tx *sql.Tx, tailnetID string, window, prior hourPlan, clause string, args []any, aliases map[string]string) ([][2]string, error) {
	if len(aliases) == 0 {
		return nil, nil
	}
	canon := func(id string) string {
		if c, ok := aliases[id]; ok {
			return c
		}
		return id
	}
	ids := make([]string, 0, len(aliases))
	for id := range aliases {
		ids = append(ids, id)
	}
	windowAliased, err := pairsTouching(ctx, tx, tailnetID, window, clause, args, ids)
	if err != nil {
		return nil, err
	}
	priorAliased, err := pairsTouching(ctx, tx, tailnetID, prior, clause, args, ids)
	if err != nil {
		return nil, err
	}
	if len(windowAliased)+len(priorAliased) == 0 {
		return nil, nil
	}

	affected := func(pairs [][2]string) map[string]bool {
		out := map[string]bool{}
		for _, p := range pairs {
			for _, id := range p {
				if c, ok := aliases[id]; ok {
					out[c] = true
				}
			}
		}
		return out
	}
	forms := func(devices map[string]bool) []string {
		var out []string
		for c := range devices {
			out = append(out, c)
		}
		for id, c := range aliases {
			if devices[c] {
				out = append(out, id)
			}
		}
		return out
	}

	candidates, err := pairsTouching(ctx, tx, tailnetID, window, clause, args, forms(affected(priorAliased)))
	if err != nil {
		return nil, err
	}
	candidates = append(candidates, windowAliased...)
	earlier, err := pairsTouching(ctx, tx, tailnetID, prior, clause, args, forms(affected(windowAliased)))
	if err != nil {
		return nil, err
	}
	seen := map[[2]string]bool{}
	for _, p := range append(earlier, priorAliased...) {
		seen[unorderedPair(canon(p[0]), canon(p[1]))] = true
	}

	var out [][2]string
	done := map[[2]string]bool{}
	for _, p := range candidates {
		if done[p] {
			continue
		}
		done[p] = true
		a, b := canon(p[0]), canon(p[1])
		if a == b || seen[unorderedPair(a, b)] {
			out = append(out, p)
		}
	}
	return out, nil
}

// pairsTouching lists distinct stored pairs with either end in ids.
func pairsTouching(ctx context.Context, tx *sql.Tx, tailnetID string, plan hourPlan, clause string, args []any, ids []string) ([][2]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	encoded, _ := json.Marshal(ids)
	list := string(encoded)
	const cols = "src_node_id, dst_node_id"
	var parts []string
	var all []any
	// One branch per end lets SQLite use each endpoint index.
	for _, col := range []string{"src_node_id", "dst_node_id"} {
		source, sourceArgs := plan.unionPairRows(tailnetID, cols, cols,
			clause+" AND "+col+" IN (SELECT value FROM json_each(?))", append(append([]any{}, args...), list))
		if source == "" {
			return nil, nil
		}
		parts = append(parts, "SELECT "+cols+" FROM ("+source+")")
		all = append(all, sourceArgs...)
	}
	rows, err := tx.QueryContext(ctx, strings.Join(parts, " UNION "), all...)
	if err != nil {
		return nil, fmt.Errorf("failed to list aliased pairs: %w", err)
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var p [2]string
		if err := rows.Scan(&p[0], &p[1]); err != nil {
			return nil, fmt.Errorf("failed to scan aliased pair: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// excludePairsSQL drops the listed stored pairs from the new-pair query.
func excludePairsSQL(pairs [][2]string) (string, []any) {
	if len(pairs) == 0 {
		return "", nil
	}
	encoded, _ := json.Marshal(pairs)
	return `
		AND (window_pairs.src_node_id, window_pairs.dst_node_id) NOT IN (
			SELECT json_extract(value, '$[0]'), json_extract(value, '$[1]') FROM json_each(?)
		)`, []any{string(encoded)}
}
