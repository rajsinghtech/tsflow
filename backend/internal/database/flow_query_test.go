package database

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestQueryFlows(t *testing.T) {
	store := setupTestDB(t)
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	row := func(at time.Time, src, dst string, tx, rx int64, ports string) NodePairAggregate {
		return NodePairAggregate{Bucket: at.Unix(), SrcNodeID: src, DstNodeID: dst, TrafficType: "virtual", TxBytes: tx, RxBytes: rx, FlowCount: 1, Protocols: "[6]", Ports: ports}
	}
	// The port survives only in one direction's list.
	dir := row(base.Add(time.Hour), "c", "d", 8, 0, `[{"port":80,"proto":6,"bytes":8}]`)
	dir.TxPorts, dir.RxPorts, dir.DirectionalPorts = `[{"port":5432,"proto":6,"bytes":8}]`, `[]`, true
	if err := store.UpsertNodePairAggregates(ctx, DefaultTailnetID, []NodePairAggregate{
		row(base.Add(10*time.Minute), "a", "b", 30, 10, `[{"port":5432,"proto":6,"bytes":20},{"port":54320,"proto":6,"bytes":20}]`),
		row(base.Add(time.Hour), "a", "b", 100, 0, `[{"port":5432,"proto":17,"bytes":100}]`),
		row(base.Add(time.Hour), "a", "c", 500, 0, `[{"port":543,"proto":6,"bytes":500}]`),
		dir,
	}); err != nil {
		t.Fatal(err)
	}
	// Starts mid-hour so both minute and hour rows are read.
	start, end := base.Add(5*time.Minute), base.Add(3*time.Hour)

	rows, more, err := store.QueryFlows(ctx, DefaultTailnetID, start, end, FlowQuery{Port: 5432})
	if err != nil || more || len(rows) != 2 {
		t.Fatalf("rows = %+v more=%v err=%v", rows, more, err)
	}
	if r := rows[0]; r.SrcNodeID != "a" || r.DstNodeID != "b" || r.TxBytes != 115 || r.RxBytes != 5 || r.FlowCount != 2 || r.Bucket != base.Add(10*time.Minute).Unix() {
		t.Fatalf("a-b = %+v", r)
	}
	if r := rows[1]; r.TxBytes != 8 || r.Ports != `[{"port":5432,"proto":6,"bytes":8}]` {
		t.Fatalf("c-d = %+v", r)
	}
	if rows, more, _ := store.QueryFlows(ctx, DefaultTailnetID, start, end, FlowQuery{Port: 5432, Limit: 1}); !more || len(rows) != 1 {
		t.Fatalf("limited = %+v", rows)
	}
	if rows, _, _ := store.QueryFlows(ctx, DefaultTailnetID, start, end, FlowQuery{Port: 5432, A: []string{"b"}, B: []string{"a"}}); len(rows) != 1 {
		t.Fatalf("between = %+v", rows)
	}
	rows, more, err = store.QueryFlows(ctx, DefaultTailnetID, start, end, FlowQuery{Touching: []string{"a"}, Limit: 1})
	if err != nil || !more || len(rows) != 1 || rows[0].DstNodeID != "c" {
		t.Fatalf("limited totals = %+v more=%v err=%v", rows, more, err)
	}
	rows, _, err = store.QueryFlows(ctx, DefaultTailnetID, start, end, FlowQuery{B: []string{"b"}})
	if err != nil || len(rows) != 1 || rows[0].TxBytes != 130 {
		t.Fatalf("totals = %+v err=%v", rows, err)
	}
}

func TestScanPortFlowsAndHasFlows(t *testing.T) {
	store := setupTestDB(t)
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	row := func(dst, traffic string) NodePairAggregate {
		return NodePairAggregate{Bucket: base.Unix(), SrcNodeID: "a", DstNodeID: dst, TrafficType: traffic, TxBytes: 10, FlowCount: 2, Protocols: "[6]", Ports: `[{"port":443,"proto":6,"bytes":10}]`}
	}
	if err := store.UpsertNodePairAggregates(ctx, DefaultTailnetID, []NodePairAggregate{row("b", "virtual"), row("c", "virtual"), row("internet", "exit")}); err != nil {
		t.Fatal(err)
	}
	end := base.Add(time.Hour)
	var tx, flows int64
	err := store.ScanPortFlows(ctx, DefaultTailnetID, base, end, FlowQuery{Port: 443}, func(_, _ string, t, _, f int64) error {
		tx += t
		flows += f
		return nil
	})
	if err != nil || tx != 30 || flows != 6 {
		t.Fatalf("scan tx=%d flows=%d err=%v", tx, flows, err)
	}
	if _, _, err := store.QueryFlows(ctx, DefaultTailnetID, base, end, FlowQuery{Port: 443, MaxGroups: 2}); !errors.Is(err, ErrTooManyFlows) {
		t.Fatalf("cap err = %v", err)
	}
	for peer, want := range map[string]bool{"a": true, "b": false} {
		got, err := store.HasFlows(ctx, DefaultTailnetID, base, end, FlowQuery{TrafficTypes: []string{"exit"}, A: []string{"internet"}, B: []string{peer}})
		if err != nil || got != want {
			t.Errorf("HasFlows(%s) = %v, %v", peer, got, err)
		}
	}
}
