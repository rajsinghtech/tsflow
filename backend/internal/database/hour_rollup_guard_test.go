package database

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// olderBuildStartup runs the startup steps of a build that predates
// hour_rollup_ahead: advance the protocol mark, then merge every minute
// after the rollup mark into node_pair_hours.
func olderBuildStartup(t *testing.T, store *SQLiteStore, tailnet string, through int64) {
	t.Helper()
	ctx := context.Background()
	var newest int64
	if err := store.db.QueryRow(`SELECT MAX(bucket) FROM node_pairs WHERE tailnet_id = ?`, tailnet).Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if err := store.markProtocolBackfill(ctx, store.db, tailnet, newest); err != nil {
		t.Fatal(err)
	}
	tx, err := store.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	mark, err := readHourMark(ctx, tx, tailnet)
	if err != nil {
		t.Fatal(err)
	}
	for h := aheadAt(0); h < through; h += hourSeconds {
		if h+hourSeconds <= mark+minuteSeconds {
			continue
		}
		if _, _, err := mergeMinutesIntoHour(ctx, tx, tailnet, h, max(mark, h-1), h+hourSeconds); err != nil {
			t.Fatal(err)
		}
	}
	if err := setHourMark(ctx, tx, tailnet, through-minuteSeconds); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestOlderBuildDoesNotDoubleCountHoursAhead(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name                  string
		withMark, withRestart bool
		markedBefore          bool
	}{
		{name: "no state"},
		{name: "with mark", withMark: true},
		{name: "protocol mark already past", withMark: true, markedBefore: true},
		{name: "after a restart of this build", withMark: true, withRestart: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := setupTestDB(t)
			for _, tailnet := range []string{DefaultTailnetID, "other"} {
				if err := store.CommitObjectIngest(ctx, tailnet, ObjectIngestResult{Key: "k", NodePairs: aheadRows(5, 0, 6)}); err != nil {
					t.Fatal(err)
				}
				if tc.withMark {
					if err := store.UpdatePollState(ctx, tailnet, time.Unix(aheadAt(1), 0)); err != nil {
						t.Fatal(err)
					}
				}
				if tc.markedBefore {
					if err := store.markProtocolBackfill(ctx, store.db, tailnet, aheadAt(10)); err != nil {
						t.Fatal(err)
					}
				}
				mustRollAhead(t, store, tailnet, aheadAt(3), aheadAt(6))
			}
			if tc.withRestart {
				store = finishBackfillUpgrade(t, store)
				store = finishBackfillUpgrade(t, store)
			}
			if got := listedAhead(t, store, DefaultTailnetID); !reflect.DeepEqual(got, []int64{3, 4, 5}) {
				t.Fatalf("ahead before rollback = %v", got)
			}
			olderBuildStartup(t, store, DefaultTailnetID, aheadAt(6))
			if got := listedAhead(t, store, DefaultTailnetID); len(got) != 0 {
				t.Fatalf("ahead after rollback = %v", got)
			}
			if got := listedAhead(t, store, "other"); len(got) != 3 {
				t.Fatalf("other tailnet ahead = %v", got)
			}
			start, end := time.Unix(aheadAt(0), 0), time.Unix(aheadAt(6), 0)
			assertSamePairAPI(t, store, DefaultTailnetID, start, end)
			store = finishBackfillUpgrade(t, store)
			assertSamePairAPI(t, store, DefaultTailnetID, start, end)
			assertSamePairAPI(t, store, "other", start, end)
		})
	}
}

func TestRerolledHourReplacesStaleCacheEntry(t *testing.T) {
	ctx := context.Background()
	for name, reroll := range map[string]func(*SQLiteStore){
		"mark": func(s *SQLiteStore) {
			if err := s.UpdatePollState(ctx, DefaultTailnetID, time.Unix(aheadAt(3), 0)); err != nil {
				t.Fatal(err)
			}
		},
		"ahead": func(s *SQLiteStore) { mustRollAhead(t, s, DefaultTailnetID, aheadAt(0), aheadAt(3)) },
	} {
		t.Run(name, func(t *testing.T) {
			store := setupTestDB(t)
			enableCache(t, store)
			if err := store.upsertNodePairAggregates(ctx, DefaultTailnetID, aheadRows(6, 0, 3)); err != nil {
				t.Fatal(err)
			}
			mustRollAhead(t, store, DefaultTailnetID, aheadAt(0), aheadAt(3))
			start, end := time.Unix(aheadAt(0), 0), time.Unix(aheadAt(3), 0)
			store.closedReadHook = func() {
				store.closedReadHook = nil
				if _, _, err := store.cleanupSlice(ctx, DefaultTailnetID, aheadAt(0)+600); err != nil {
					t.Error(err)
				}
			}
			if _, err := store.GetNodePairAggregates(ctx, DefaultTailnetID, start, end); err != nil {
				t.Fatal(err)
			}
			reroll(store)
			assertSamePairAPI(t, store, DefaultTailnetID, start, end)
		})
	}
}
