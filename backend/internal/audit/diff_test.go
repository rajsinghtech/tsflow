package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
)

func TestUnifiedDiff(t *testing.T) {
	var lines []string
	for i := 1; i <= 20; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	before := strings.Join(lines, "\n") + "\n"
	edited := append([]string(nil), lines...)
	edited[9] = "changed"
	got := UnifiedDiff(before, strings.Join(edited, "\n")+"\n")
	want := "--- old\n+++ new\n@@ -7,7 +7,7 @@\n line 7\n line 8\n line 9\n-line 10\n+changed\n line 11\n line 12\n line 13\n"
	if got.Text != want || got.Added != 1 || got.Removed != 1 {
		t.Fatalf("diff = %+v\n%s", got, got.Text)
	}

	edited[0], edited[19] = "first", "last"
	got = UnifiedDiff(before, strings.Join(edited, "\n"))
	if n := strings.Count(got.Text, "@@ -"); n != 3 {
		t.Fatalf("hunks = %d, want 3:\n%s", n, got.Text)
	}

	if got := UnifiedDiff(before, before); got != (Diff{}) {
		t.Fatalf("identical texts diff = %+v", got)
	}
	if got := UnifiedDiff("", "a\nb"); got.Text != "--- old\n+++ new\n@@ -0,0 +1,2 @@\n+a\n+b\n" {
		t.Fatalf("creation diff = %q", got.Text)
	}
}

func TestDiffScriptRebuildsBothSides(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	gen := func(n, alphabet int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprint(rng.Intn(alphabet))
		}
		return out
	}
	for i := 0; i < 200; i++ {
		a, b := gen(rng.Intn(30), 6), gen(rng.Intn(30), 6)
		if len(a) == 0 || len(b) == 0 {
			continue
		}
		got := UnifiedDiff(strings.Join(a, "\n"), strings.Join(b, "\n"))
		added, removed := LineDiffStats(strings.Join(a, "\n"), strings.Join(b, "\n"))
		if got.Added != added || got.Removed != removed {
			t.Fatalf("diff of %v -> %v = +%d -%d, want +%d -%d", a, b, got.Added, got.Removed, added, removed)
		}
	}
}

// Edits far apart in a large file, and more edits than the Myers bound,
// still produce a minimal diff.
func TestUnifiedDiffLargeFiles(t *testing.T) {
	a := make([]string, 20000)
	for i := range a {
		a[i] = fmt.Sprintf(`"host-%d": "10.0.%d.%d",`, i, i/256, i%256)
	}
	b := append([]string(nil), a...)
	b[5], b[19990] = "one", "two"
	got := UnifiedDiff(strings.Join(a, "\n"), strings.Join(b, "\n"))
	if got.Added != 2 || got.Removed != 2 || !strings.Contains(got.Text, "+two\n") {
		t.Fatalf("far apart edits = +%d -%d", got.Added, got.Removed)
	}
	b = append([]string(nil), a...)
	for i := 0; i < 800; i++ {
		b[i*20] = fmt.Sprintf("edit %d", i)
	}
	got = UnifiedDiff(strings.Join(a, "\n"), strings.Join(b, "\n"))
	if got.Added != 800 || got.Removed != 800 {
		t.Fatalf("many edits = +%d -%d, want 800 each", got.Added, got.Removed)
	}
}

func TestEventDiffIndentsCompactJSON(t *testing.T) {
	quote := func(s string) json.RawMessage { b, _ := json.Marshal(s); return b }
	got := EventDiff(quote(`{"groups":{"a":["x"]},"hosts":{"h":"10.0.0.1"}}`), quote(`{"groups":{"a":["x"]},"hosts":{"h":"10.0.0.2"}}`))
	if got.Added != 1 || got.Removed != 1 || !strings.Contains(got.Text, `+    "h": "10.0.0.2"`) {
		t.Fatalf("compact diff = %+v", got)
	}
	got = EventDiff(json.RawMessage(`["tag:a"]`), json.RawMessage(`["tag:a","tag:b"]`))
	if !strings.Contains(got.Text, `+  "tag:b"`) {
		t.Fatalf("array diff = %q", got.Text)
	}
}

func TestNodesNamed(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	events := mustParse(t,
		record(base, "ada@example.com", "CREATE", "NODE", "n1", "web_1.example.ts.net", "", nil, nil),
		record(base.Add(time.Hour), "ada@example.com", "CREATE", "NODE", "n2", "web_1.example.ts.net", "", nil, nil),
		record(base, "ada@example.com", "CREATE", "NODE", "n3", "webx1.example.ts.net", "", nil, nil),
		record(base, "ada@example.com", "CREATE", "NODE", "n4", "web_10.example.ts.net", "", nil, nil),
		record(base, "ada@example.com", "CREATE", "API_KEY", "k1", "web_1", "", nil, nil),
	)
	if _, err := s.Insert(ctx, "t", "test", events, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"web_1", "WEB_1", "web_1.example.ts.net", "web_1.example.ts.net."} {
		nodes, err := s.NodesNamed(ctx, "t", name, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(nodes) != 2 || nodes[0].ID != "n2" || nodes[1].ID != "n1" {
			t.Fatalf("NodesNamed(%q) = %+v", name, nodes)
		}
	}
	if nodes, _ := s.NodesNamed(ctx, "other", "web_1", 10); len(nodes) != 0 {
		t.Fatalf("other tailnet = %+v", nodes)
	}
}

func TestPolicyChangesCountsMatchEventDiff(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	a := make([]string, 3000)
	for i := range a {
		a[i] = fmt.Sprintf("line %d", i)
	}
	b := append([]string(nil), a...)
	b[50], b[2950] = "one", "two"
	base := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	events := mustParse(t,
		record(base, "ada@example.com", "UPDATE", "TAILNET", "t", "example.com", "ACL", strings.Join(a, "\n"), strings.Join(b, "\n")),
		record(base.Add(time.Minute), "ada@example.com", "UPDATE", "TAILNET", "t", "example.com", "ACL", `{"a":1,"b":2}`, `{"a":1,"b":3,"c":4}`),
	)
	if _, err := s.Insert(ctx, "t", "test", events, nil); err != nil {
		t.Fatal(err)
	}
	changes, err := s.PolicyChanges(ctx, Filter{TailnetID: "t"}, 10)
	if err != nil || len(changes) != 2 {
		t.Fatalf("changes = %+v err %v", changes, err)
	}
	if changes[1].Added != 2 || changes[1].Removed != 2 {
		t.Fatalf("far apart edits counted +%d -%d", changes[1].Added, changes[1].Removed)
	}
	if d := EventDiff(events[1].Old, events[1].New); changes[0].Added != d.Added || changes[0].Removed != d.Removed {
		t.Fatalf("compact edit counted +%d -%d, diff has +%d -%d", changes[0].Added, changes[0].Removed, d.Added, d.Removed)
	}
}
