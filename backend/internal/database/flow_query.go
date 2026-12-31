package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// FlowQuery selects aggregated pairs for the MCP filters. Without a Port
// only totals are read.
type FlowQuery struct {
	TrafficTypes []string
	// A and B restrict the two ends of a pair, in either direction. With
	// only A set, pairs touching A are kept. Both empty keeps every pair.
	A, B []string
	// Touching, when set, also requires either end to be in this list.
	Touching []string
	// Port, when nonzero, keeps only traffic on that service port. Bytes,
	// protocols and ports then cover that port alone. FlowCount sums the
	// stored intervals that carried the port, an upper bound, since flows
	// are not counted per port. Physical rows are never kept.
	Port int
	// Limit caps the rows returned, busiest first. Zero means no cap.
	Limit int
	// MaxGroups, when set, fails a port read with ErrTooManyFlows once more
	// than this many distinct pairs match.
	MaxGroups int
}

// ErrTooManyFlows reports a read that matched more pairs than allowed.
var ErrTooManyFlows = errors.New("too many matching flows")

func jsonIn(column string, ids []string) (string, any) {
	encoded, _ := json.Marshal(ids)
	return column + " IN (SELECT value FROM json_each(?))", string(encoded)
}

func (q FlowQuery) where() (string, []any) {
	clause, args := countedTrafficClause(q.TrafficTypes)
	if q.Port > 0 {
		clause, args = portAccountingClause(q.TrafficTypes)
	}
	a, b := dedupeIDs(q.A), dedupeIDs(q.B)
	if len(a) == 0 {
		a, b = b, a
	}
	switch {
	case len(b) > 0:
		fs, fsArg := jsonIn("src_node_id", a)
		fd, fdArg := jsonIn("dst_node_id", b)
		rs, rsArg := jsonIn("src_node_id", b)
		rd, rdArg := jsonIn("dst_node_id", a)
		clause += " AND ((" + fs + " AND " + fd + ") OR (" + rs + " AND " + rd + "))"
		args = append(args, fsArg, fdArg, rsArg, rdArg)
	case len(a) > 0:
		c, cArgs := touchingClause(a)
		clause += c
		args = append(args, cArgs...)
	}
	if touching := dedupeIDs(q.Touching); len(touching) > 0 {
		c, cArgs := touchingClause(touching)
		clause += c
		args = append(args, cArgs...)
	}
	if q.Port > 0 {
		// Stored port lists are compact JSON with port first. Each
		// direction keeps its own 20 ports, so a port can survive there
		// after the combined list dropped it.
		needle := `{"port":` + strconv.Itoa(q.Port) + `,`
		clause += " AND (instr(ports, ?) > 0 OR instr(tx_ports, ?) > 0 OR instr(rx_ports, ?) > 0)"
		args = append(args, needle, needle, needle)
	}
	return clause, args
}

func (s *SQLiteStore) flowPlan(ctx context.Context, tailnetID string, start, end time.Time) (*sql.Tx, hourPlan, error) {
	if err := checkTailnetID(tailnetID); err != nil {
		return nil, hourPlan{}, err
	}
	startUnix, endUnix, err := nodePairBounds(start, end)
	if err != nil {
		return nil, hourPlan{}, err
	}
	tx, err := s.beginRead(ctx)
	if err != nil {
		return nil, hourPlan{}, err
	}
	plan, err := s.snapshotHourPlan(ctx, tx, tailnetID, startUnix, endUnix)
	if err != nil {
		tx.Rollback()
		return nil, hourPlan{}, err
	}
	return tx, plan, nil
}

// QueryFlows aggregates the pairs matching q over [start, end). The bool is
// true when Limit cut rows off.
func (s *SQLiteStore) QueryFlows(ctx context.Context, tailnetID string, start, end time.Time, q FlowQuery) ([]NodePairAggregate, bool, error) {
	tx, plan, err := s.flowPlan(ctx, tailnetID, start, end)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	if q.Port == 0 {
		clause, args := q.where()
		return flowTotals(ctx, tx, tailnetID, plan, clause, args, q.Limit)
	}
	groups := map[pairGroupKey]*portGroup{}
	err = scanPortRows(ctx, tx, tailnetID, plan, q, func(r *portRow) error {
		key := pairGroupKey{src: r.src, dst: r.dst, traffic: r.traffic}
		g := groups[key]
		if g == nil {
			if q.MaxGroups > 0 && len(groups) >= q.MaxGroups {
				return ErrTooManyFlows
			}
			g = &portGroup{bucket: r.bucket}
			groups[key] = g
		}
		g.bucket = min(g.bucket, r.bucket)
		g.tx += r.tx
		g.rx += r.rx
		g.flows += r.flows
		for _, p := range r.protos {
			g.add(p.proto, p.bytes)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	var out []NodePairAggregate
	for key, g := range groups {
		var ports portSums
		var protos protoSums
		for _, p := range g.protos {
			ports.add(portKey{port: q.Port, proto: p.proto}, p.bytes, true)
			protos.add(p.proto, false, p.bytes, true)
		}
		out = append(out, NodePairAggregate{
			Bucket: g.bucket, SrcNodeID: key.src, DstNodeID: key.dst, TrafficType: key.traffic,
			TxBytes: g.tx, RxBytes: g.rx, FlowCount: g.flows,
			Protocols: formatProtocols(protos), ProtocolBytes: formatProtocolBytes(protos), Ports: formatPorts(ports),
		})
	}
	sortPairAggregates(out)
	if q.Limit > 0 && len(out) > q.Limit {
		return out[:q.Limit], true, nil
	}
	return out, false, nil
}

// ScanPortFlows calls fn with the traffic on q.Port in each matching stored
// row, so a caller can fold a wide read without holding every pair.
func (s *SQLiteStore) ScanPortFlows(ctx context.Context, tailnetID string, start, end time.Time, q FlowQuery, fn func(src, dst string, tx, rx, flows int64) error) error {
	if q.Port <= 0 {
		return errors.New("port is required")
	}
	tx, plan, err := s.flowPlan(ctx, tailnetID, start, end)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return scanPortRows(ctx, tx, tailnetID, plan, q, func(r *portRow) error {
		return fn(r.src, r.dst, r.tx, r.rx, r.flows)
	})
}

// HasFlows reports whether any stored row in the window matches q.
func (s *SQLiteStore) HasFlows(ctx context.Context, tailnetID string, start, end time.Time, q FlowQuery) (bool, error) {
	tx, plan, err := s.flowPlan(ctx, tailnetID, start, end)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	clause, args := q.where()
	source, params := plan.unionPairRows(tailnetID, "1", "1", clause, args)
	if source == "" {
		return false, nil
	}
	var one int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM ("+source+") LIMIT 1", params...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to look up flows: %w", err)
	}
	return true, nil
}

// flowTotals sums the matching pairs without protocol or port detail.
func flowTotals(ctx context.Context, tx *sql.Tx, tailnetID string, plan hourPlan, clause string, args []any, max int) ([]NodePairAggregate, bool, error) {
	const cols = "src_node_id, dst_node_id, traffic_type, tx_bytes, rx_bytes, flow_count"
	source, params := plan.unionPairRows(tailnetID, "bucket AS seen, "+cols, "min_bucket AS seen, "+cols, clause, args)
	if source == "" {
		return nil, false, nil
	}
	limit := -1
	if max > 0 {
		limit = max + 1
	}
	rows, err := tx.QueryContext(ctx, `SELECT MIN(seen), src_node_id, dst_node_id, traffic_type,
		COALESCE(SUM(tx_bytes), 0), COALESCE(SUM(rx_bytes), 0), COALESCE(SUM(flow_count), 0)
		FROM (`+source+`) AS pair_rows
		GROUP BY src_node_id, dst_node_id, traffic_type
		ORDER BY COALESCE(SUM(tx_bytes), 0) + COALESCE(SUM(rx_bytes), 0) DESC, src_node_id, dst_node_id, traffic_type
		LIMIT ?`, append(params, limit)...)
	if err != nil {
		return nil, false, fmt.Errorf("failed to query flows: %w", err)
	}
	defer rows.Close()
	var out []NodePairAggregate
	for rows.Next() {
		var r NodePairAggregate
		if err := rows.Scan(&r.Bucket, &r.SrcNodeID, &r.DstNodeID, &r.TrafficType, &r.TxBytes, &r.RxBytes, &r.FlowCount); err != nil {
			return nil, false, fmt.Errorf("failed to scan flow: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := max > 0 && len(out) > max
	if more {
		out = out[:max]
	}
	return out, more, nil
}

type protoBytes struct {
	proto int
	bytes int64
}

type portGroup struct {
	bucket, tx, rx, flows int64
	protos                []protoBytes
}

func (g *portGroup) add(proto int, n int64) {
	for i := range g.protos {
		if g.protos[i].proto == proto {
			g.protos[i].bytes += n
			return
		}
	}
	g.protos = append(g.protos, protoBytes{proto, n})
}

type portRow struct {
	src, dst, traffic     string
	bucket, tx, rx, flows int64
	protos                []protoBytes
}

type portSplit struct {
	proto         int
	total, tx, rx int64
}

type portSplitter []portSplit

func (p *portSplitter) collect(raw string, port, side int) error {
	var sums portSums
	if err := mergePortColumn(&sums, raw); err != nil {
		return err
	}
	for _, item := range sums.items {
		if item.key.portNull || item.key.port != port {
			continue
		}
		i := 0
		for i < len(*p) && (*p)[i].proto != item.key.proto {
			i++
		}
		if i == len(*p) {
			*p = append(*p, portSplit{proto: item.key.proto})
		}
		switch side {
		case 0:
			(*p)[i].total += item.st.n
		case 1:
			(*p)[i].tx += item.st.n
		default:
			(*p)[i].rx += item.st.n
		}
	}
	return nil
}

func scanPortRows(ctx context.Context, db *sql.Tx, tailnetID string, plan hourPlan, q FlowQuery, fn func(*portRow) error) error {
	clause, args := q.where()
	type span struct {
		table, bucket string
		from, to      int64
	}
	var spans []span
	for _, sp := range plan.minutes {
		spans = append(spans, span{"node_pairs", "bucket", sp[0], sp[1]})
	}
	for _, sp := range plan.hours {
		spans = append(spans, span{"node_pair_hours", "min_bucket", sp[0], sp[1]})
	}
	var split portSplitter
	var r portRow
	for _, sp := range spans {
		rows, err := db.QueryContext(ctx, "SELECT "+sp.bucket+`, src_node_id, dst_node_id, traffic_type,
			COALESCE(tx_bytes, 0), COALESCE(rx_bytes, 0), COALESCE(flow_count, 0),
			COALESCE(ports, ''), COALESCE(tx_ports, ''), COALESCE(rx_ports, ''), COALESCE(directional_ports, 0)
			FROM `+sp.table+" WHERE tailnet_id = ? AND bucket >= ? AND bucket < ?"+clause,
			append([]any{tailnetID, sp.from, sp.to}, args...)...)
		if err != nil {
			return fmt.Errorf("failed to query flows by port: %w", err)
		}
		err = func() error {
			defer rows.Close()
			for rows.Next() {
				var tx, rx, directional int64
				var ports, txPorts, rxPorts string
				if err := rows.Scan(&r.bucket, &r.src, &r.dst, &r.traffic, &tx, &rx, &r.flows, &ports, &txPorts, &rxPorts, &directional); err != nil {
					return fmt.Errorf("failed to scan flow: %w", err)
				}
				split = split[:0]
				if err := split.collect(ports, q.Port, 0); err != nil {
					return err
				}
				if directional != 0 {
					if err := split.collect(txPorts, q.Port, 1); err != nil {
						return err
					}
					if err := split.collect(rxPorts, q.Port, 2); err != nil {
						return err
					}
				}
				if len(split) == 0 {
					continue
				}
				r.tx, r.rx, r.protos = 0, 0, r.protos[:0]
				for _, p := range split {
					t, v := p.tx, p.rx
					total := max(p.total, t+v)
					if rest := total - t - v; rest > 0 {
						// No recorded direction: split like the row's own bytes.
						share := rest
						if tx+rx > 0 {
							share = int64(float64(rest) * float64(tx) / float64(tx+rx))
						}
						t += share
						v += rest - share
					}
					r.tx += t
					r.rx += v
					r.protos = append(r.protos, protoBytes{p.proto, total})
				}
				if err := fn(&r); err != nil {
					return err
				}
			}
			return rows.Err()
		}()
		if err != nil {
			return err
		}
	}
	return nil
}
