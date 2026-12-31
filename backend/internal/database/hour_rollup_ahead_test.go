package database

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"time"
)

const aheadBase int64 = 1_699_999_200

func aheadAt(hour int64) int64 { return aheadBase + hour*hourSeconds }

func aheadRows(seed int64, fromHour, toHour int64) []NodePairAggregate {
	rng := rand.New(rand.NewSource(seed))
	types := []string{"virtual", "virtual", "subnet", "exit", "physical"}
	var rows []NodePairAggregate
	for h := fromHour; h < toHour; h++ {
		for m := int64(0); m < 60; m += 11 {
			for i := 0; i < 4; i++ {
				src := fmt.Sprintf("n%d", rng.Intn(4))
				dst := fmt.Sprintf("n%d", 4+rng.Intn(3)+int(h/4))
				tx, rx := int64(10+rng.Intn(500)), int64(rng.Intn(200))
				proto, port := 6, 443
				if rng.Intn(3) == 0 {
					proto, port = 17, 53
				}
				ports := fmt.Sprintf(`[{"port":%d,"proto":%d,"bytes":%d}]`, port, proto, tx+rx)
				rows = append(rows, NodePairAggregate{
					Bucket: aheadAt(h) + m*60, SrcNodeID: src, DstNodeID: dst, TrafficType: types[rng.Intn(len(types))],
					TxBytes: tx, RxBytes: rx, TxPkts: 2, RxPkts: 1, FlowCount: 1,
					Protocols: fmt.Sprintf("[%d]", proto), ProtocolBytes: fmt.Sprintf(`{"%d":%d}`, proto, tx+rx),
					Ports: ports, TxPorts: ports, RxPorts: "[]",
					TxProtocolBytes: fmt.Sprintf(`{"%d":%d}`, proto, tx), RxProtocolBytes: fmt.Sprintf(`{"%d":%d}`, proto, rx),
					DirectionalPorts: true,
				})
			}
		}
	}
	return rows
}

func listedAhead(t *testing.T, store *SQLiteStore, tailnet string) []int64 {
	t.Helper()
	hours, err := readAheadHours(context.Background(), store.db, tailnet, math.MinInt64, math.MaxInt64)
	if err != nil {
		t.Fatal(err)
	}
	for i := range hours {
		hours[i] = (hours[i] - aheadBase) / hourSeconds
	}
	return hours
}

func mustRollAhead(t *testing.T, store *SQLiteStore, tailnet string, from, until int64) {
	t.Helper()
	if err := store.rollHoursAhead(context.Background(), tailnet, from, until); err != nil {
		t.Fatal(err)
	}
}

// readEverything runs every reader that can use hourly rollups.
func readEverything(t *testing.T, store *SQLiteStore, tailnet string, windows [][2]int64) map[string]any {
	t.Helper()
	ctx := context.Background()
	out := map[string]any{}
	for _, w := range windows {
		start, end := time.Unix(w[0], 0).UTC(), time.Unix(w[1], 0).UTC()
		put := func(name string, v any, err error) {
			t.Helper()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			out[fmt.Sprintf("%s %d-%d", name, w[0]-aheadBase, w[1]-aheadBase)] = v
		}
		types := []string{"virtual", "subnet"}
		g, err := store.GetNodePairAggregates(ctx, tailnet, start, end)
		put("graph", g, err)
		bw, err := store.GetBandwidthByTrafficTypes(ctx, tailnet, start, end, types)
		put("bandwidth", bw, err)
		nbw, err := store.GetNodeBandwidthByTrafficTypes(ctx, tailnet, start, end, "n1", types)
		put("node bandwidth", nbw, err)
		st, err := store.GetTrafficStatsFromNodePairs(ctx, tailnet, start, end)
		put("stats", st, err)
		st, err = store.GetTrafficStatsFromNodePairsByTrafficTypes(ctx, tailnet, start, end, types)
		put("typed stats", st, err)
		st, err = store.FillMissingTrafficStats(ctx, tailnet, start, end, []TrafficStats{{Bucket: w[0]}})
		put("filled stats", st, err)
		tt, err := store.GetTopTalkers(ctx, tailnet, start, end, 50)
		put("talkers", tt, err)
		tt, err = store.GetTopTalkersByTrafficTypes(ctx, tailnet, start, end, types, 50)
		put("typed talkers", tt, err)
		tp, err := store.GetTopPairs(ctx, tailnet, start, end, 50)
		put("pairs", tp, err)
		tp, err = store.GetTopPairsByTrafficTypes(ctx, tailnet, start, end, types, 50)
		put("typed pairs", tp, err)
		ids, err := store.ActiveNodeIDs(ctx, tailnet, start, end, nil)
		sort.Strings(ids)
		put("active", ids, err)
		rt, _, err := store.ListRankedTalkers(ctx, tailnet, start, end, RankQuery{Limit: 50})
		put("ranked talkers", rt, err)
		rp, _, err := store.ListRankedPairs(ctx, tailnet, start, end, RankQuery{Limit: 50})
		put("ranked pairs", rp, err)
		tl, err := store.GetDeviceTimeline(ctx, tailnet, "n1", start, end, TimelineQuery{Limit: 50})
		put("timeline", tl, err)
		np, _, err := store.ListNewPairs(ctx, tailnet, start, end, NewPairQuery{Lookback: 8 * time.Hour, Limit: 50})
		put("new pairs", np, err)
		ns, err := store.GetNodeStats(ctx, tailnet, "n1", start, end)
		put("node stats", ns, err)
		dp, err := store.ListDevicePeers(ctx, tailnet, []string{"n1"}, start, end, nil, 50)
		put("peers", dp, err)
		fb, err := store.FlowsBetween(ctx, tailnet, []string{"n1", "n2"}, []string{"n4", "n5", "n6"}, start, end, nil)
		put("flows", fb, err)
		dps, err := store.DistinctPairs(ctx, tailnet, start, end, nil)
		sort.Slice(dps, func(i, j int) bool { return dps[i][0]+dps[i][1] < dps[j][0]+dps[j][1] })
		put("distinct", dps, err)
	}
	return out
}

func assertSameReads(t *testing.T, stage string, rolled, plain *SQLiteStore, windows [][2]int64) {
	t.Helper()
	got, want := readEverything(t, rolled, DefaultTailnetID, windows), readEverything(t, plain, DefaultTailnetID, windows)
	for k, w := range want {
		if !reflect.DeepEqual(got[k], w) {
			t.Fatalf("%s: %s differs\nrolled: %#v\nminute: %#v", stage, k, got[k], w)
		}
	}
}

// Every reader returns what a store without rollups returns while hours are
// rolled ahead of the mark, take late writes, and are adopted by the mark.
func TestHoursAheadMatchMinuteReads(t *testing.T) {
	ctx := context.Background()
	rolled, plain := setupTestDB(t), setupTestDB(t)
	enableCache(t, rolled)
	write := func(rows []NodePairAggregate) {
		t.Helper()
		for _, s := range []*SQLiteStore{rolled, plain} {
			if err := s.upsertNodePairAggregates(ctx, DefaultTailnetID, rows); err != nil {
				t.Fatal(err)
			}
		}
	}
	windows := [][2]int64{
		{aheadAt(0), aheadAt(14)},
		{aheadAt(8), aheadAt(12)},
		{aheadAt(1) + 900, aheadAt(13) + 1500},
		{aheadAt(9) + 600, aheadAt(14)},
		{aheadAt(-40), aheadAt(14)},
	}
	if raceEnabled {
		windows = windows[:2]
	}

	write(aheadRows(1, 0, 3))
	write(aheadRows(2, 7, 14))
	// No mark yet.
	mustRollAhead(t, rolled, DefaultTailnetID, aheadAt(10)+60, aheadAt(13)+60)
	if got := listedAhead(t, rolled, DefaultTailnetID); !reflect.DeepEqual(got, []int64{11, 12}) {
		t.Fatalf("ahead = %v, want [11 12]", got)
	}
	assertSameReads(t, "no mark", rolled, plain, windows)

	if err := rolled.UpdatePollState(ctx, DefaultTailnetID, time.Unix(aheadAt(2), 0)); err != nil {
		t.Fatal(err)
	}
	mustRollAhead(t, rolled, DefaultTailnetID, aheadAt(0), aheadAt(10))
	mustRollAhead(t, rolled, DefaultTailnetID, aheadAt(11), aheadAt(13))
	if got := listedAhead(t, rolled, DefaultTailnetID); !reflect.DeepEqual(got, []int64{2, 7, 8, 9, 11, 12}) {
		t.Fatalf("ahead = %v", got)
	}
	plan, err := rolled.hourPlan(ctx, rolled.db, DefaultTailnetID, aheadAt(0), aheadAt(14), 0)
	if err != nil {
		t.Fatal(err)
	}
	wantHours := [][2]int64{{aheadAt(0), aheadAt(2)}, {aheadAt(2), aheadAt(3)}, {aheadAt(7), aheadAt(10)}, {aheadAt(11), aheadAt(13)}}
	wantMinutes := [][2]int64{{aheadAt(3), aheadAt(7)}, {aheadAt(10), aheadAt(11)}, {aheadAt(13), aheadAt(14)}}
	if !reflect.DeepEqual(plan.hours, wantHours) || !reflect.DeepEqual(plan.minutes, wantMinutes) {
		t.Fatalf("plan = %+v", plan)
	}
	assertSameReads(t, "ahead", rolled, plain, windows)

	// Late writes land behind the mark, in the gap and in hours ahead.
	write(aheadRows(3, 1, 13))
	assertSameReads(t, "late writes", rolled, plain, windows)

	// A pass that ends inside an hour rolled ahead stops before it.
	if err := rolled.backfillHourRollupTailnet(ctx, DefaultTailnetID, aheadAt(8)+1200); err != nil {
		t.Fatal(err)
	}
	if mark, _ := readHourMark(ctx, rolled.db, DefaultTailnetID); mark != aheadAt(8)-60 {
		t.Fatalf("mark = %d, want the end of hour 7", mark-aheadBase)
	}
	assertSameReads(t, "partly adopted", rolled, plain, windows)

	if err := rolled.UpdatePollState(ctx, DefaultTailnetID, time.Unix(aheadAt(14), 0)); err != nil {
		t.Fatal(err)
	}
	if got := listedAhead(t, rolled, DefaultTailnetID); len(got) != 0 {
		t.Fatalf("ahead after adoption = %v", got)
	}
	assertSameReads(t, "adopted", rolled, plain, windows)
}

func TestHoursAheadServeReadsAndHandleOddRows(t *testing.T) {
	store := setupTestDB(t)
	enableCache(t, store)
	rng := rand.New(rand.NewSource(3))
	var rows []rawNodePair
	for h := int64(0); h < 30; h++ {
		for _, tmpl := range manyHourTemplates() {
			for _, m := range []int64{0, 31} {
				row := tmpl
				row.tailnet = DefaultTailnetID
				row.bucket = manyHourBase + h*hourSeconds + m*60
				row.tx, row.rx, row.txPkts, row.flows = int64(10+rng.Intn(900)), int64(rng.Intn(300)), 1, 1
				rows = append(rows, row)
			}
		}
	}
	insertRawNodePairs(t, store, rows)
	mark := manyHourBase + 6*hourSeconds + 24*60
	rollFixtureTo(t, store, DefaultTailnetID, mark+60)
	mustRollAhead(t, store, DefaultTailnetID, manyHourBase, manyHourBase+28*hourSeconds)
	for pass := 0; pass < 2; pass++ {
		for _, w := range fixtureWindows(mark, 30) {
			assertSamePairAPI(t, store, DefaultTailnetID, time.Unix(w[0], 0).UTC(), time.Unix(w[1], 0).UTC())
		}
	}
	lateWrite(t, store, DefaultTailnetID, manyHourBase+20*hourSeconds, "tag:app", "tag:db", 77, 8080)
	start, end := time.Unix(manyHourBase+20*hourSeconds, 0).UTC(), time.Unix(manyHourBase+21*hourSeconds, 0).UTC()
	assertSamePairAPI(t, store, DefaultTailnetID, start, end)

	// The hour is served from the rollup: it survives losing its minutes.
	ctx := context.Background()
	kept, err := store.GetTopPairs(ctx, DefaultTailnetID, start, end, 50)
	if err != nil || len(kept) == 0 {
		t.Fatalf("top pairs = %v %v", kept, err)
	}
	if _, err := store.db.Exec(`DELETE FROM node_pairs WHERE bucket >= ? AND bucket < ?`, start.Unix(), end.Unix()); err != nil {
		t.Fatal(err)
	}
	still, err := store.GetTopPairs(ctx, DefaultTailnetID, start, end, 50)
	if err != nil || !reflect.DeepEqual(kept, still) {
		t.Fatalf("hour ahead was not read from the rollup: %v", err)
	}
}

func TestHoursAheadWithExistingFixture(t *testing.T) {
	store := setupTestDB(t)
	seedHourRollupFixture(t, store, aheadBase)
	ranges := rollupRanges(aheadBase)
	before := snapshotRollupQueries(t, store, DefaultTailnetID, aheadBase, ranges)
	mustRollAhead(t, store, DefaultTailnetID, aheadBase, aheadAt(60))
	if got := listedAhead(t, store, DefaultTailnetID); len(got) != 4 {
		t.Fatalf("ahead = %v", got)
	}
	if got := listedAhead(t, store, "other"); len(got) != 0 {
		t.Fatalf("other tailnet rolled: %v", got)
	}
	if after := snapshotRollupQueries(t, store, DefaultTailnetID, aheadBase, ranges); !reflect.DeepEqual(before, after) {
		t.Fatalf("queries differ\nbefore: %#v\nafter:  %#v", before, after)
	}
}

func TestStartupRollupStopsAtObjectStoreCursor(t *testing.T) {
	ctx := context.Background()
	store := setupTestDB(t)
	for _, tailnet := range []string{"backlog", "fresh"} {
		if err := store.CommitObjectIngest(ctx, tailnet, ObjectIngestResult{Key: "k", NodePairs: aheadRows(1, 0, 6)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.upsertNodePairAggregates(ctx, "api", aheadRows(1, 0, 6)); err != nil {
		t.Fatal(err)
	}
	if err := store.updatePollCursor(ctx, "backlog", time.Unix(aheadAt(2)+600, 0)); err != nil {
		t.Fatal(err)
	}
	mustRollAhead(t, store, "backlog", aheadAt(4), aheadAt(6))

	store = finishBackfillUpgrade(t, store)
	for tailnet, want := range map[string]int64{"backlog": aheadAt(2) - 60, "fresh": -1} {
		if mark, _ := readHourMark(ctx, store.db, tailnet); mark != want {
			t.Errorf("%s mark = %d, want %d", tailnet, mark, want)
		}
	}
	if mark, _ := readHourMark(ctx, store.db, "api"); mark < aheadAt(6)-60 {
		t.Errorf("api mark = %d, want everything rolled", mark)
	}
	if got := listedAhead(t, store, "backlog"); !reflect.DeepEqual(got, []int64{4, 5}) {
		t.Errorf("ahead after restart = %v", got)
	}
	if err := store.UpdatePollState(ctx, "backlog", time.Unix(aheadAt(6), 0)); err != nil {
		t.Fatal(err)
	}
	assertSamePairAPI(t, store, "backlog", time.Unix(aheadAt(0), 0), time.Unix(aheadAt(6), 0))
}

func TestRetentionPrunesHoursAhead(t *testing.T) {
	ctx := context.Background()
	store := setupTestDB(t)
	enableCache(t, store)
	retention := 5 * time.Hour
	cutoff := time.Now().Unix() - int64(retention.Seconds())
	// Keep the cutoff well inside an hour.
	if cutoff%hourSeconds < 120 || cutoff%hourSeconds > 3480 {
		retention += 30 * time.Minute
		cutoff -= 1800
	}
	boundary := floorHour(cutoff)
	var rows []NodePairAggregate
	for b := boundary - 2*hourSeconds; b < boundary+4*hourSeconds; b += 60 {
		rows = append(rows, NodePairAggregate{Bucket: b, SrcNodeID: "a", DstNodeID: "b", TrafficType: "virtual",
			TxBytes: 5, FlowCount: 1, Protocols: "[6]", ProtocolBytes: `{"6":5}`, Ports: "[]"})
	}
	if err := store.upsertNodePairAggregates(ctx, DefaultTailnetID, rows); err != nil {
		t.Fatal(err)
	}
	mustRollAhead(t, store, DefaultTailnetID, boundary-2*hourSeconds, boundary+4*hourSeconds)
	start, end := time.Unix(boundary-2*hourSeconds, 0), time.Unix(boundary+4*hourSeconds, 0)
	assertSamePairAPI(t, store, DefaultTailnetID, start, end)
	if _, err := store.Cleanup(ctx, DefaultTailnetID, retention); err != nil {
		t.Fatal(err)
	}
	left, err := readAheadHours(ctx, store.db, DefaultTailnetID, 0, math.MaxInt64)
	if err != nil || len(left) != 3 || left[0] != boundary+hourSeconds {
		t.Fatalf("ahead after cleanup = %v %v", left, err)
	}
	assertSamePairAPI(t, store, DefaultTailnetID, start, end)
	if err := store.UpdatePollState(ctx, DefaultTailnetID, end); err != nil {
		t.Fatal(err)
	}
	assertSamePairAPI(t, store, DefaultTailnetID, start, end)
}

// An interrupted cleanup leaves no hour rolled ahead over deleted minutes.
func TestCleanupSliceDropsHoursAhead(t *testing.T) {
	ctx := context.Background()
	store := setupTestDB(t)
	enableCache(t, store)
	if err := store.upsertNodePairAggregates(ctx, DefaultTailnetID, aheadRows(4, 0, 4)); err != nil {
		t.Fatal(err)
	}
	mustRollAhead(t, store, DefaultTailnetID, aheadAt(0), aheadAt(4))
	start, end := time.Unix(aheadAt(0), 0), time.Unix(aheadAt(4), 0)
	assertSamePairAPI(t, store, DefaultTailnetID, start, end)
	for i := 0; i < 15; i++ {
		if _, _, err := store.cleanupSlice(ctx, DefaultTailnetID, aheadAt(1)+1800); err != nil {
			t.Fatal(err)
		}
		assertSamePairAPI(t, store, DefaultTailnetID, start, end)
	}
	if got := listedAhead(t, store, DefaultTailnetID); !reflect.DeepEqual(got, []int64{2, 3}) {
		t.Fatalf("ahead = %v, want [2 3]", got)
	}
	if err := store.UpdatePollState(ctx, DefaultTailnetID, end); err != nil {
		t.Fatal(err)
	}
	assertSamePairAPI(t, store, DefaultTailnetID, start, end)
}
