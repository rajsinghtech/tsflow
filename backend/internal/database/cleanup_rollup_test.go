package database

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// cleanupRollupBase is an hour boundary well in the past.
const cleanupRollupBase int64 = 1_699_999_200

func cleanupRollupRow(bucket int64, src, dst string, tx int64) NodePairAggregate {
	return NodePairAggregate{
		Bucket: bucket, SrcNodeID: src, DstNodeID: dst, TrafficType: "virtual",
		TxBytes: tx, RxBytes: tx / 2, TxPkts: 1, RxPkts: 1, FlowCount: 1,
		Protocols: "[6]", ProtocolBytes: fmt.Sprintf(`{"6":%d}`, tx+tx/2),
		Ports:   fmt.Sprintf(`[{"port":443,"proto":6,"bytes":%d}]`, tx+tx/2),
		TxPorts: "[]", RxPorts: "[]", TxProtocolBytes: "{}", RxProtocolBytes: "{}",
	}
}

// buildCleanupRollupStore stores four hours of minute rows and rolls them up
// through rolledUntil. Each minute also has a pair of its own, so a stale
// rollup shows up as an extra pair.
func buildCleanupRollupStore(t *testing.T, rolledUntil int64) *SQLiteStore {
	t.Helper()
	ctx := context.Background()
	store := setupTestDB(t)
	var rows []NodePairAggregate
	for m := int64(0); m < 240; m++ {
		bucket := cleanupRollupBase + m*minuteSeconds
		rows = append(rows,
			cleanupRollupRow(bucket, "client", "server", 100+m),
			cleanupRollupRow(bucket, fmt.Sprintf("once-%03d", m), "server", 10+m),
		)
	}
	if err := store.UpsertNodePairAggregates(ctx, DefaultTailnetID, rows); err != nil {
		t.Fatal(err)
	}
	tx, err := store.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := rollClosedMinutes(ctx, tx, DefaultTailnetID, rolledUntil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return store
}

func hourFloor(t *testing.T, store *SQLiteStore) int64 {
	t.Helper()
	_, floor, err := readHourBounds(context.Background(), store.db, DefaultTailnetID)
	if err != nil {
		t.Fatal(err)
	}
	return floor
}

func runCleanupSlices(t *testing.T, store *SQLiteStore, cutoff int64, limit int, after func()) {
	t.Helper()
	for i := 0; i < limit; i++ {
		_, done, err := store.cleanupSlice(context.Background(), DefaultTailnetID, cutoff)
		if err != nil {
			t.Fatal(err)
		}
		if after != nil {
			after()
		}
		if done {
			return
		}
	}
}

// assertReadsMatchMinutes compares reads that use rollups with the same
// reads over minute rows alone.
func assertReadsMatchMinutes(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	base := cleanupRollupBase
	windows := [][2]int64{
		{base - hourSeconds, base + 5*hourSeconds},
		{base + 7*minuteSeconds, base + 4*hourSeconds},
		{base + hourSeconds, base + 4*hourSeconds},
		{base, base + 2*hourSeconds},
	}
	read := func() []any {
		var out []any
		add := func(v any, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		add(store.GetNodePairAggregates(ctx, DefaultTailnetID, time.Unix(0, 0).UTC(), time.Unix(base+5*hourSeconds, 0).UTC()))
		for _, w := range windows {
			start, end := time.Unix(w[0], 0).UTC(), time.Unix(w[1], 0).UTC()
			add(store.GetNodePairAggregates(ctx, DefaultTailnetID, start, end))
			add(store.GetTopTalkers(ctx, DefaultTailnetID, start, end, 500))
			add(store.GetTopPairs(ctx, DefaultTailnetID, start, end, 500))
			add(store.ActiveNodeIDs(ctx, DefaultTailnetID, start, end, nil))
			add(store.GetNodeStats(ctx, DefaultTailnetID, "server", start, end))
			add(store.GetBandwidthByTrafficTypes(ctx, DefaultTailnetID, start, end, []string{"virtual"}))
			add(store.GetTrafficStatsFromNodePairs(ctx, DefaultTailnetID, start, end))
			add(store.queryTrafficStatsFromNodePairs(ctx, DefaultTailnetID, start, end,
				[][2]int64{{w[0], w[0] + hourSeconds}, {w[0] + 2*hourSeconds, w[1]}}, nil))
		}
		return out
	}
	got := read()
	mark, err := readHourMark(ctx, store.db, DefaultTailnetID)
	if err != nil {
		t.Fatal(err)
	}
	setMark := func(v int64) {
		if _, err := store.writer.ExecContext(ctx, `UPDATE backfill_state SET hour_rollup_bucket = ? WHERE tailnet_id = ?`, v, DefaultTailnetID); err != nil {
			t.Fatal(err)
		}
	}
	setMark(-1)
	want := read()
	setMark(mark)
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Fatalf("read %d differs from the minute scan\nminute: %#v\nrollup: %#v", i, want[i], got[i])
		}
	}
}

// assertRollupsMatchMinutes checks that node_pair_hours holds exactly what
// rolling up the stored minute rows gives.
func assertRollupsMatchMinutes(t *testing.T, store *SQLiteStore) {
	t.Helper()
	ctx := context.Background()
	if floor := hourFloor(t, store); floor != 0 {
		t.Fatalf("rollup floor = %d, want 0", floor)
	}
	const q = "SELECT * FROM node_pair_hours ORDER BY tailnet_id, bucket, src_node_id, dst_node_id, traffic_type"
	got := queryAll(t, store, q)
	tx, err := store.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := rebuildHoursBelow(ctx, tx, DefaultTailnetID, 0, cleanupRollupBase+24*hourSeconds); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if want := queryAll(t, store, q); !reflect.DeepEqual(got, want) {
		t.Fatalf("node_pair_hours differs from a fresh rollup: %d rows vs %d", len(got), len(want))
	}
}

func TestCleanupSlicesKeepReadsConsistent(t *testing.T) {
	base := cleanupRollupBase
	for _, tc := range []struct {
		name        string
		rolledUntil int64
		cutoff      int64
	}{
		{"closed hours", base + 4*hourSeconds, base + 90*minuteSeconds},
		{"cutoff on the hour", base + 4*hourSeconds, base + 2*hourSeconds},
		{"filling hour", base + 100*minuteSeconds, base + 80*minuteSeconds},
		{"cutoff past the mark", base + 70*minuteSeconds, base + 90*minuteSeconds},
	} {
		if raceEnabled && tc.name != "closed hours" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			store := buildCleanupRollupStore(t, tc.rolledUntil)
			assertReadsMatchMinutes(t, store) // warms the closed-hour cache
			slices := 0
			runCleanupSlices(t, store, tc.cutoff, 100, func() {
				// A sample of the slices keeps this test short.
				if slices%5 == 0 {
					assertReadsMatchMinutes(t, store)
				}
				slices++
			})
			if _, err := store.Cleanup(context.Background(), DefaultTailnetID, time.Since(time.Unix(tc.cutoff, 0))); err != nil {
				t.Fatal(err)
			}
			assertReadsMatchMinutes(t, store)
			assertRollupsMatchMinutes(t, store)
		})
	}
}

// TestCleanupRebuildsBoundaryHourOnce counts the rollup rows one pass
// writes. Only the surviving pairs of the cutoff's hour may be written.
func TestCleanupRebuildsBoundaryHourOnce(t *testing.T) {
	ctx := context.Background()
	store := buildCleanupRollupStore(t, cleanupRollupBase+4*hourSeconds)
	if _, err := store.writer.ExecContext(ctx, `
		CREATE TABLE rollup_writes (bucket INTEGER);
		CREATE TRIGGER count_rollup_writes AFTER INSERT ON node_pair_hours
		BEGIN INSERT INTO rollup_writes VALUES (NEW.bucket); END;
	`); err != nil {
		t.Fatal(err)
	}
	cutoff := cleanupRollupBase + 90*minuteSeconds + 30
	if _, err := store.Cleanup(ctx, DefaultTailnetID, time.Since(time.Unix(cutoff, 0))); err != nil {
		t.Fatal(err)
	}
	var writes, hours int64
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT bucket) FROM rollup_writes`).Scan(&writes, &hours); err != nil {
		t.Fatal(err)
	}
	// Minutes 91 to 119 survive: "client" and 29 one-off pairs.
	if writes != 30 || hours != 1 {
		t.Fatalf("cleanup wrote %d rollup rows over %d hours, want 30 over 1", writes, hours)
	}
	assertRollupsMatchMinutes(t, store)
}

func TestCleanupLateWriteBetweenSlices(t *testing.T) {
	ctx := context.Background()
	store := buildCleanupRollupStore(t, cleanupRollupBase+4*hourSeconds)
	cutoff := cleanupRollupBase + 30*minuteSeconds
	runCleanupSlices(t, store, cutoff, 2, nil)
	if floor := hourFloor(t, store); floor != cleanupRollupBase+hourSeconds {
		t.Fatalf("rollup floor = %d, want the end of the first hour", floor)
	}
	if err := store.UpsertNodePairAggregates(ctx, DefaultTailnetID, []NodePairAggregate{
		cleanupRollupRow(cleanupRollupBase+2*minuteSeconds, "late-old", "server", 50),
		cleanupRollupRow(cleanupRollupBase+40*minuteSeconds, "late-new", "server", 70),
	}); err != nil {
		t.Fatal(err)
	}
	assertReadsMatchMinutes(t, store)
	if _, err := store.Cleanup(ctx, DefaultTailnetID, time.Since(time.Unix(cutoff, 0))); err != nil {
		t.Fatal(err)
	}
	assertReadsMatchMinutes(t, store)
	assertRollupsMatchMinutes(t, store)
}

// TestInterruptedCleanupRepairsRollups stops a pass between slices, then
// finishes with a longer retention or with a restart.
func TestInterruptedCleanupRepairsRollups(t *testing.T) {
	ctx := context.Background()
	base := cleanupRollupBase
	interrupt := func(t *testing.T) *SQLiteStore {
		store := buildCleanupRollupStore(t, base+4*hourSeconds)
		runCleanupSlices(t, store, base+100*minuteSeconds, 15, nil)
		if floor := hourFloor(t, store); floor != base+2*hourSeconds {
			t.Fatalf("rollup floor = %d, want the end of the second hour", floor)
		}
		assertReadsMatchMinutes(t, store)
		return store
	}
	for name, cutoff := range map[string]int64{
		"earlier cutoff":         base + 20*minuteSeconds,
		"earlier cutoff on hour": base + hourSeconds,
		"later cutoff":           base + 130*minuteSeconds,
	} {
		t.Run(name, func(t *testing.T) {
			store := interrupt(t)
			// Cleanup computes cutoff from the clock, so drive the final
			// step directly to land exactly on the hour.
			tx, err := store.writer.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(ctx, `DELETE FROM node_pairs WHERE bucket < ?`, cutoff); err != nil {
				t.Fatal(err)
			}
			below, err := finishHourRollupPrune(ctx, tx, DefaultTailnetID, cutoff)
			if err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if below < base+2*hourSeconds {
				t.Fatalf("invalidates below %d, want at least %d", below, base+2*hourSeconds)
			}
			store.hourCache.invalidateBelow(DefaultTailnetID, below)
			assertReadsMatchMinutes(t, store)
			assertRollupsMatchMinutes(t, store)
		})
	}
	t.Run("restart", func(t *testing.T) {
		store := interrupt(t)
		store.Close()
		reopened, err := NewSQLiteStore(store.dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { reopened.Close() })
		if err := reopened.Init(ctx); err != nil {
			t.Fatal(err)
		}
		assertReadsMatchMinutes(t, reopened)
		assertRollupsMatchMinutes(t, reopened)
	})
}

// A graph read that planned before a slice deferred an hour still sees that
// hour whole.
func TestGraphReadOverlappingDeferredSlice(t *testing.T) {
	ctx := context.Background()
	store := buildCleanupRollupStore(t, cleanupRollupBase+4*hourSeconds)
	store.SetClosedHourCacheBytes(0)
	start, end := time.Unix(cleanupRollupBase, 0).UTC(), time.Unix(cleanupRollupBase+4*hourSeconds, 0).UTC()
	before, err := store.GetNodePairAggregates(ctx, DefaultTailnetID, start, end)
	if err != nil {
		t.Fatal(err)
	}
	store.closedReadHook = func() {
		store.closedReadHook = nil
		runCleanupSlices(t, store, cleanupRollupBase+30*minuteSeconds, 1, nil)
	}
	got, err := store.readNodePairAggregates(ctx, DefaultTailnetID, start.Unix(), end.Unix(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, before) {
		t.Fatalf("overlapping read has %d pairs, want the %d from before the slice", len(got), len(before))
	}
	assertReadsMatchMinutes(t, store)
}

// A graph read that planned before a slice removed one whole hour and
// deferred the next must not mix the two states.
func TestGraphReadOverlappingSliceAcrossHours(t *testing.T) {
	ctx := context.Background()
	prev := cleanupSliceSeconds
	cleanupSliceSeconds = 1 << 40
	t.Cleanup(func() { cleanupSliceSeconds = prev })
	start, end := time.Unix(0, 0).UTC(), time.Unix(cleanupRollupBase+4*hourSeconds, 0).UTC()
	for _, overlaps := range []int{1, 2} {
		store := buildCleanupRollupStore(t, cleanupRollupBase+4*hourSeconds)
		store.SetClosedHourCacheBytes(0)
		cutoff := cleanupRollupBase + 20*minuteSeconds
		left := overlaps
		store.closedReadHook = func() {
			if left == 0 {
				return
			}
			left--
			cutoff += 70 * minuteSeconds
			runCleanupSlices(t, store, cutoff, 1, nil)
		}
		got, err := store.GetNodePairAggregates(ctx, DefaultTailnetID, start, end)
		if err != nil {
			t.Fatal(err)
		}
		store.closedReadHook = nil
		want, err := store.legacyNodePairAggregates(ctx, DefaultTailnetID, start, end)
		if err != nil {
			t.Fatal(err)
		}
		if left != 0 || !reflect.DeepEqual(got, want) {
			t.Fatalf("%d overlaps: read has %d pairs, want the %d left after retention", overlaps, len(got), len(want))
		}
	}
}

func TestHourPlanAboveFloor(t *testing.T) {
	const h = hourSeconds
	mark := 10*h + 20*minuteSeconds
	rolled := mark + minuteSeconds
	for _, tc := range []struct {
		name           string
		start, floor   int64
		minutes, hours [][2]int64
	}{
		{"no floor", 2 * h, 0, [][2]int64{{rolled, 12 * h}}, [][2]int64{{2 * h, rolled}}},
		{"floor at window start", 2 * h, 2 * h, [][2]int64{{rolled, 12 * h}}, [][2]int64{{2 * h, rolled}}},
		{"floor inside", 2*h + 600, 4 * h, [][2]int64{{2*h + 600, 3 * h}, {3 * h, 4 * h}, {rolled, 12 * h}}, [][2]int64{{4 * h, rolled}}},
		{"floor past filling hour", 2 * h, 11 * h, [][2]int64{{2 * h, rolled}, {rolled, 12 * h}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := planHoursThroughMark(tc.start, 12*h, mark).aboveFloor(tc.floor)
			if !reflect.DeepEqual(got.minutes, tc.minutes) || !reflect.DeepEqual(got.hours, tc.hours) {
				t.Fatalf("minutes %v hours %v, want minutes %v hours %v", got.minutes, got.hours, tc.minutes, tc.hours)
			}
		})
	}
}

// BenchmarkCleanup measures one retention pass over 90 minutes of rolled-up
// data, 2,000 pairs a minute, with the cutoff in the middle of an hour.
func BenchmarkCleanup(b *testing.B) {
	ctx := context.Background()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		store := setupBenchDB(b)
		base := (time.Now().UTC().Add(-6*time.Hour).Unix() / hourSeconds) * hourSeconds
		insertScalePairs(b, store, 2000, 120, base)
		if err := store.rollClosedHours(ctx, DefaultTailnetID, base+2*hourSeconds); err != nil {
			b.Fatal(err)
		}
		retention := time.Since(time.Unix(base+90*minuteSeconds, 0))
		b.StartTimer()
		if _, err := store.Cleanup(ctx, DefaultTailnetID, retention); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		store.Close()
	}
}
