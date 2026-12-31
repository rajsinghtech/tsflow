package database

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func compactBefore(t *testing.T, store *SQLiteStore, tailnet string, until int64) {
	t.Helper()
	ctx := context.Background()
	got, err := store.advanceTier(ctx, tailnet, until)
	if err != nil {
		t.Fatal(err)
	}
	for {
		_, done, err := store.dropMinuteSlice(ctx, tailnet, got)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			return
		}
	}
}

func writeTierFixture(t *testing.T, store *SQLiteStore, tailnet string, rows []NodePairAggregate, shift int64) {
	t.Helper()
	ctx := context.Background()
	out := make([]NodePairAggregate, len(rows))
	var bw []BandwidthBucket
	var stats []TrafficStats
	seen := map[int64]bool{}
	for i, r := range rows {
		r.Bucket += shift
		out[i] = r
		if !seen[r.Bucket] {
			seen[r.Bucket] = true
			bw = append(bw, BandwidthBucket{Time: time.Unix(r.Bucket, 0), TxBytes: 100, RxBytes: 10})
			stats = append(stats, TrafficStats{Bucket: r.Bucket, TCPBytes: 110, VirtualBytes: 110, TotalFlows: 4, UniquePairs: 1, TopPorts: "[]"})
		}
	}
	if err := store.CommitPollResults(ctx, tailnet, PollResults{NodePairs: out, Bandwidth: bw, TrafficStats: stats}); err != nil {
		t.Fatal(err)
	}
}

func countRows(t *testing.T, store *SQLiteStore, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := store.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestWidenToHours(t *testing.T) {
	const h = hourSeconds
	for _, tc := range [][5]int64{
		{10*h + 60, 10*h + 120, 20 * h, 10 * h, 11 * h},
		{10 * h, 12 * h, 20 * h, 10 * h, 12 * h},
		{10*h + 60, 25*h + 60, 20 * h, 10 * h, 25*h + 60},
		{20 * h, 25 * h, 20 * h, 20 * h, 25 * h},
		{10*h + 60, 11 * h, 0, 10*h + 60, 11 * h},
		{0, 30 * h, 20 * h, 0, 30 * h},
	} {
		if lo, hi := widenToHours(tc[0], tc[1], tc[2]); lo != tc[3] || hi != tc[4] {
			t.Errorf("widen(%v) = %d, %d", tc[:3], lo, hi)
		}
	}
}

// Every reader over the hourly tier answers what a store that kept its
// minute rows answers for the same whole hours.
func TestTieredReadsMatchWholeHours(t *testing.T) {
	ctx := context.Background()
	tiered, full := setupTestDB(t), setupTestDB(t)
	enableCache(t, tiered)
	rows := aheadRows(8, 0, 16)
	for _, s := range []*SQLiteStore{tiered, full} {
		writeTierFixture(t, s, DefaultTailnetID, rows, 0)
		if err := s.UpdatePollState(ctx, DefaultTailnetID, time.Unix(aheadAt(16), 0)); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := tiered.GetDataRange(ctx, DefaultTailnetID)
	compactBefore(t, tiered, DefaultTailnetID, aheadAt(10))
	if n := countRows(t, tiered, `SELECT COUNT(*) FROM node_pairs WHERE bucket < ?`, aheadAt(10)); n != 0 {
		t.Fatalf("%d minute rows left in the hourly tier", n)
	}
	if n := countRows(t, tiered, `SELECT COUNT(*) FROM node_pairs WHERE bucket >= ?`, aheadAt(10)); n == 0 {
		t.Fatal("minute rows after the tier were dropped")
	}
	after, err := tiered.GetDataRange(ctx, DefaultTailnetID)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Earliest.Equal(before.Earliest) || !after.Latest.Equal(before.Latest) || after.Count == 0 ||
		after.HourlyUntil == nil || after.HourlyUntil.Unix() != aheadAt(10) {
		t.Fatalf("range before %+v after %+v", before, after)
	}

	windows := [][2][2]int64{
		{{aheadAt(2), aheadAt(8)}, {aheadAt(2), aheadAt(8)}},
		{{aheadAt(2) + 700, aheadAt(7) + 900}, {aheadAt(2), aheadAt(8)}},
		{{aheadAt(5) + 300, aheadAt(14) + 600}, {aheadAt(5), aheadAt(14) + 600}},
		{{aheadAt(-40), aheadAt(16)}, {aheadAt(-40), aheadAt(16)}},
		{{aheadAt(11) + 60, aheadAt(15)}, {aheadAt(11) + 60, aheadAt(15)}},
	}
	if raceEnabled {
		windows = windows[1:3]
	}
	compare := func(stage string) {
		t.Helper()
		for _, w := range windows {
			got := readEverything(t, tiered, DefaultTailnetID, [][2]int64{w[0]})
			want := readEverything(t, full, DefaultTailnetID, [][2]int64{w[1]})
			strip := func(m map[string]any) map[string]any {
				out := map[string]any{}
				for k, v := range m {
					for i := len(k) - 1; i >= 0; i-- {
						if k[i] == ' ' {
							out[k[:i]] = v
							break
						}
					}
				}
				return out
			}
			got, want = strip(got), strip(want)
			for k, v := range want {
				if (k == "new pairs" || k == "filled stats") && w[0] != w[1] {
					continue // these inputs depend on the asked start
				}
				if !reflect.DeepEqual(got[k], v) {
					t.Fatalf("%s %v: %s differs\ntiered: %#v\nfull:   %#v", stage, w[0], k, got[k], v)
				}
			}
		}
	}
	compare("compacted")

	// A short window inside the tier comes back in hourly buckets.
	start, end := time.Unix(aheadAt(3)+600, 0), time.Unix(aheadAt(3)+1800, 0)
	for name, read := range map[string]func(a, b time.Time, s *SQLiteStore) ([]BandwidthBucket, error){
		"total": func(a, b time.Time, s *SQLiteStore) ([]BandwidthBucket, error) {
			return s.GetBandwidth(ctx, DefaultTailnetID, a, b)
		},
		"typed": func(a, b time.Time, s *SQLiteStore) ([]BandwidthBucket, error) {
			return s.GetBandwidthByTrafficTypes(ctx, DefaultTailnetID, a, b, []string{"virtual"})
		},
		"node": func(a, b time.Time, s *SQLiteStore) ([]BandwidthBucket, error) {
			return s.GetNodeBandwidth(ctx, DefaultTailnetID, a, b, "n1")
		},
	} {
		got, err := read(start, end, tiered)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := read(time.Unix(aheadAt(3), 0), time.Unix(aheadAt(4), 0), full)
		var sum int64
		for _, b := range want {
			sum += b.TxBytes + b.RxBytes
		}
		if len(got) != 1 || got[0].Time.Unix() != aheadAt(3) || got[0].TxBytes+got[0].RxBytes != sum {
			t.Errorf("%s short window = %+v, want one hourly bucket of %d", name, got, sum)
		}
	}
	for _, types := range [][]string{nil, {"virtual"}} {
		var got []TrafficStats
		if types == nil {
			got, err = tiered.GetTrafficStats(ctx, DefaultTailnetID, start, end)
		} else {
			got, err = tiered.GetTrafficStatsFromNodePairsByTrafficTypes(ctx, DefaultTailnetID, start, end, types)
		}
		if err != nil || len(got) != 1 || got[0].Bucket != aheadAt(3) || got[0].UniquePairs == 0 {
			t.Errorf("short stats %v = %+v %v", types, got, err)
		}
	}
	if filled, err := tiered.FillMissingTrafficStats(ctx, DefaultTailnetID, start, end, nil); err != nil || len(filled) != 1 {
		t.Errorf("filled short stats = %+v %v", filled, err)
	}
	tl, err := tiered.GetDeviceTimeline(ctx, DefaultTailnetID, "n1", start, end, TimelineQuery{})
	if err != nil || tl.BucketSeconds != hourSeconds || len(tl.Buckets) != 1 {
		t.Errorf("short timeline = %+v %v", tl, err)
	}

	// Late writes into the tier land in the hourly rows only.
	late := aheadRows(9, 4, 5)
	for _, s := range []*SQLiteStore{tiered, full} {
		if err := s.upsertNodePairAggregates(ctx, DefaultTailnetID, late); err != nil {
			t.Fatal(err)
		}
	}
	if n := countRows(t, tiered, `SELECT COUNT(*) FROM node_pairs WHERE bucket < ?`, aheadAt(10)); n != 0 {
		t.Fatalf("late write recreated %d minute rows", n)
	}
	tiered = finishBackfillUpgrade(t, tiered)
	compare("late write and restart")
}

func TestCompactionStopsAtRollupMark(t *testing.T) {
	ctx := context.Background()
	store := setupTestDB(t)
	writeTierFixture(t, store, DefaultTailnetID, aheadRows(1, 0, 6), 0)
	if n, err := store.CompactMinutes(ctx, DefaultTailnetID, time.Hour); err != nil || n != 0 {
		t.Fatalf("compacted %d unrolled rows: %v", n, err)
	}
	if err := store.UpdatePollState(ctx, DefaultTailnetID, time.Unix(aheadAt(3)+900, 0)); err != nil {
		t.Fatal(err)
	}
	if n, err := store.CompactMinutes(ctx, DefaultTailnetID, 0); err != nil || n != 0 {
		t.Fatalf("compaction ran while off: %d %v", n, err)
	}
	if n, err := store.CompactMinutes(ctx, DefaultTailnetID, time.Hour); err != nil || n == 0 {
		t.Fatalf("compacted %d rows: %v", n, err)
	}
	if until, _ := readHourlyUntil(ctx, store.db, DefaultTailnetID); until != aheadAt(3) {
		t.Fatalf("hourly until %d, want hour 3", (until-aheadBase)/3600)
	}
	w, ok, err := store.TieredWindow(ctx, DefaultTailnetID, time.Unix(aheadAt(1)+60, 0), time.Unix(aheadAt(1)+120, 0))
	if err != nil || !ok || w.Start.Unix() != aheadAt(1) || w.End.Unix() != aheadAt(2) || w.Until.Unix() != aheadAt(3) {
		t.Fatalf("window = %+v %v %v", w, ok, err)
	}
	for _, r := range [][2]int64{{aheadAt(3), aheadAt(5)}, {aheadAt(-5), aheadAt(-2)}} {
		if _, ok, _ := store.TieredWindow(ctx, DefaultTailnetID, time.Unix(r[0], 0), time.Unix(r[1], 0)); ok {
			t.Errorf("window %v reported as tiered", r)
		}
	}

	// With every minute compacted the range still covers the hours.
	if err := store.UpdatePollState(ctx, DefaultTailnetID, time.Unix(aheadAt(6), 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CompactMinutes(ctx, DefaultTailnetID, time.Hour); err != nil {
		t.Fatal(err)
	}
	dr, err := store.GetDataRange(ctx, DefaultTailnetID)
	if err != nil || dr.Count == 0 || dr.Earliest.Unix() != aheadAt(0) || dr.Latest.Unix() != aheadAt(6) {
		t.Fatalf("range = %+v %v", dr, err)
	}
	if newest, ok, err := store.NewestPairBucket(ctx, DefaultTailnetID); err != nil || !ok || newest.Unix() != aheadAt(5) {
		t.Fatalf("newest = %v %v %v", newest, ok, err)
	}
	if _, err := store.GetStats(ctx, DefaultTailnetID); err != nil {
		t.Fatal(err)
	}
}

func TestRetentionInsideHourlyTier(t *testing.T) {
	ctx := context.Background()
	store := setupTestDB(t)
	now := floorHour(time.Now().Unix())
	shift := now - 20*hourSeconds - aheadBase
	at := func(h int64) int64 { return aheadAt(h) + shift }
	rows := aheadRows(3, 0, 20)
	rows = append(rows, NodePairAggregate{Bucket: aheadAt(8), SrcNodeID: "gone", DstNodeID: "n4", TrafficType: "virtual", TxBytes: 5, FlowCount: 1, Protocols: "[6]", ProtocolBytes: `{"6":5}`})
	writeTierFixture(t, store, DefaultTailnetID, rows, shift)
	if err := store.UpsertNodeMetadata(ctx, DefaultTailnetID, []NodeMetadata{{NodeID: "gone", Hostname: "gone"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE node_metadata SET updated_at = '2020-01-01 00:00:00'`); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdatePollState(ctx, DefaultTailnetID, time.Unix(at(20), 0)); err != nil {
		t.Fatal(err)
	}
	compactBefore(t, store, DefaultTailnetID, at(14))

	// The cutoff falls inside hour 5, which is kept whole.
	if _, err := store.Cleanup(ctx, DefaultTailnetID, time.Since(time.Unix(at(5)+1800, 0))); err != nil {
		t.Fatal(err)
	}
	if first := countRows(t, store, `SELECT MIN(bucket) FROM node_pair_hours`); first != at(5) {
		t.Fatalf("first hour = %d, want 5", (first-at(0))/3600)
	}
	if first := countRows(t, store, `SELECT MIN(bucket) FROM bandwidth`); first != at(5) {
		t.Fatalf("first bandwidth = %d", (first-at(0))/3600)
	}
	if kept := countRows(t, store, `SELECT rows FROM retention_tiers`); kept != countRows(t, store, `SELECT COUNT(*) FROM node_pair_hours WHERE bucket < ?`, at(14)) {
		t.Fatalf("tier rows = %d", kept)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM node_metadata WHERE node_id = 'gone'`); n != 1 {
		t.Fatal("metadata of a node only in hourly rows was pruned")
	}

	if _, err := store.Cleanup(ctx, DefaultTailnetID, time.Since(time.Unix(at(16), 0))); err != nil {
		t.Fatal(err)
	}
	dr, err := store.GetDataRange(ctx, DefaultTailnetID)
	if err != nil || dr.HourlyUntil != nil || dr.Earliest.Unix() < at(16) {
		t.Fatalf("range after retention passed the tier = %+v %v", dr, err)
	}
}

// Cleanup in a build from before tiered retention looks only at node_pairs.
func TestOlderCleanupKeepsTierMetadata(t *testing.T) {
	ctx := context.Background()
	store := setupTestDB(t)
	writeTierFixture(t, store, DefaultTailnetID, aheadRows(3, 0, 2), 0)
	if err := store.UpsertNodeMetadata(ctx, DefaultTailnetID, []NodeMetadata{{NodeID: "n1"}, {NodeID: "n4"}, {NodeID: "unused"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdatePollState(ctx, DefaultTailnetID, time.Unix(aheadAt(2), 0)); err != nil {
		t.Fatal(err)
	}
	compactBefore(t, store, DefaultTailnetID, aheadAt(2))
	older := `DELETE FROM node_metadata WHERE tailnet_id = ?
		AND NOT EXISTS (SELECT 1 FROM node_pairs p WHERE p.tailnet_id = node_metadata.tailnet_id AND p.src_node_id = node_metadata.node_id)
		AND NOT EXISTS (SELECT 1 FROM node_pairs p WHERE p.tailnet_id = node_metadata.tailnet_id AND p.dst_node_id = node_metadata.node_id)`
	if _, err := store.db.Exec(older, DefaultTailnetID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM node_metadata WHERE node_id IN ('n1', 'n4')`); n != 2 {
		t.Fatalf("kept %d of 2 nodes named by hourly rows", n)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM node_metadata WHERE node_id = 'unused'`); n != 0 {
		t.Fatal("unreferenced metadata was kept")
	}
	if _, err := store.Cleanup(ctx, DefaultTailnetID, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(older, DefaultTailnetID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM node_metadata`); n != 0 {
		t.Fatalf("%d metadata rows left after the tier expired", n)
	}
}
