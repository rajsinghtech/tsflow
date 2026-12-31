package audit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const (
	diffContext = 3
	// maxDiffEdits bounds the Myers search, whose trace grows with the
	// square of the edit count.
	maxDiffEdits = 1000
	// maxDiffFailures is how many searches may give up before the rest of
	// the diff splits on anchors alone.
	maxDiffFailures = 4
)

// Diff is a unified line diff between two texts.
type Diff struct {
	Text    string
	Added   int
	Removed int
}

// EventDiff diffs an event's old and new values. Text is empty when they
// have the same lines. JSON written on one line is indented first, so a
// small edit does not show up as one replaced line.
func EventDiff(oldValue, newValue json.RawMessage) Diff {
	return eventDiff(oldValue, newValue, true)
}

func eventDiff(oldValue, newValue json.RawMessage, text bool) Diff {
	before, after := jsonText(oldValue), jsonText(newValue)
	if compactJSON(before) || compactJSON(after) {
		b, okB := indentJSON(before)
		a, okA := indentJSON(after)
		if okB && okA {
			before, after = b, a
		}
	}
	return unifiedDiff(before, after, text)
}

func compactJSON(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && (s[0] == '{' || s[0] == '[') && !strings.Contains(s, "\n") && json.Valid([]byte(s))
}

func indentJSON(s string) (string, bool) {
	if strings.TrimSpace(s) == "" {
		return "", true
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(strings.TrimSpace(s)), "", "  "); err != nil {
		return "", false
	}
	return buf.String(), true
}

type diffOp struct {
	kind byte // ' ', '-' or '+'
	line string
}

// UnifiedDiff returns the unified diff from before to after with three
// lines of context around each change.
func UnifiedDiff(before, after string) Diff {
	return unifiedDiff(before, after, true)
}

func unifiedDiff(before, after string, text bool) Diff {
	a, b := diffLines(before), diffLines(after)
	ids := map[string]int{}
	intern := func(lines []string) []int {
		out := make([]int, len(lines))
		for i, l := range lines {
			id, ok := ids[l]
			if !ok {
				id = len(ids)
				ids[l] = id
			}
			out[i] = id
		}
		return out
	}
	d := differ{a: intern(a), b: intern(b), aText: a, bText: b}
	d.run(0, len(a), 0, len(b))

	var out Diff
	for _, op := range d.ops {
		switch op.kind {
		case '+':
			out.Added++
		case '-':
			out.Removed++
		}
	}
	if text && out.Added+out.Removed > 0 {
		out.Text = formatUnified(d.ops)
	}
	return out
}

func diffLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

type differ struct {
	a, b         []int
	aText, bText []string
	ops          []diffOp
	failures     int
}

func (d *differ) keep(i int)   { d.ops = append(d.ops, diffOp{' ', d.aText[i]}) }
func (d *differ) remove(i int) { d.ops = append(d.ops, diffOp{'-', d.aText[i]}) }
func (d *differ) add(j int)    { d.ops = append(d.ops, diffOp{'+', d.bText[j]}) }

func (d *differ) run(a0, a1, b0, b1 int) {
	for a0 < a1 && b0 < b1 && d.a[a0] == d.b[b0] {
		d.keep(a0)
		a0++
		b0++
	}
	tail := 0
	for a1 > a0 && b1 > b0 && d.a[a1-1] == d.b[b1-1] {
		a1--
		b1--
		tail++
	}
	switch {
	case a0 == a1 || b0 == b1:
		d.replace(a0, a1, b0, b1)
	case d.myers(a0, a1, b0, b1):
	default:
		// Too many edits for Myers: split on lines unique to both sides.
		anchors := d.anchors(a0, a1, b0, b1)
		if len(anchors) == 0 {
			d.replace(a0, a1, b0, b1)
			break
		}
		for _, an := range anchors {
			d.run(a0, an[0], b0, an[1])
			d.keep(an[0])
			a0, b0 = an[0]+1, an[1]+1
		}
		d.run(a0, a1, b0, b1)
	}
	for i := 0; i < tail; i++ {
		d.keep(a1 + i)
	}
}

func (d *differ) replace(a0, a1, b0, b1 int) {
	for ; a0 < a1; a0++ {
		d.remove(a0)
	}
	for ; b0 < b1; b0++ {
		d.add(b0)
	}
}

// myers appends a shortest edit script for the ranges, or reports false
// and appends nothing when it needs more than maxDiffEdits edits.
func (d *differ) myers(a0, a1, b0, b1 int) bool {
	n, m := a1-a0, b1-b0
	limit := min(n+m, maxDiffEdits)
	if n-m > limit || m-n > limit || d.failures >= maxDiffFailures {
		return false
	}
	off := limit + 1
	v := make([]int, 2*off+1)
	var trace [][]int
	found := -1
	for e := 0; e <= limit && found < 0; e++ {
		trace = append(trace, append([]int(nil), v[off-e-1:off+e+2]...))
		for k := -e; k <= e; k += 2 {
			var x int
			if k == -e || (k != e && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && d.a[a0+x] == d.b[b0+y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				found = e
				break
			}
		}
	}
	if found < 0 {
		d.failures++
		return false
	}
	start := len(d.ops)
	x, y := n, m
	for e := found; e > 0; e-- {
		prev := trace[e]
		at := func(k int) int { return prev[k+e+1] }
		k := x - y
		pk := k - 1
		if k == -e || (k != e && at(k-1) < at(k+1)) {
			pk = k + 1
		}
		px := at(pk)
		py := px - pk
		for x > px && y > py {
			x--
			y--
			d.keep(a0 + x)
		}
		if x == px {
			y--
			d.add(b0 + y)
		} else {
			x--
			d.remove(a0 + x)
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		d.keep(a0 + x)
	}
	seg := d.ops[start:]
	for i, j := 0, len(seg)-1; i < j; i, j = i+1, j-1 {
		seg[i], seg[j] = seg[j], seg[i]
	}
	// Show removals before additions inside each changed run.
	for i := 0; i < len(seg); {
		if seg[i].kind == ' ' {
			i++
			continue
		}
		j := i
		for j < len(seg) && seg[j].kind != ' ' {
			j++
		}
		run := seg[i:j]
		sort.SliceStable(run, func(p, q int) bool { return run[p].kind == '-' && run[q].kind == '+' })
		i = j
	}
	return true
}

// anchors returns the longest increasing run of lines that occur exactly
// once on each side, as (a, b) index pairs.
func (d *differ) anchors(a0, a1, b0, b1 int) [][2]int {
	type seen struct{ na, nb, ia, ib int }
	counts := map[int]*seen{}
	get := func(id int) *seen {
		s := counts[id]
		if s == nil {
			s = &seen{}
			counts[id] = s
		}
		return s
	}
	for i := a0; i < a1; i++ {
		s := get(d.a[i])
		s.na++
		s.ia = i
	}
	for j := b0; j < b1; j++ {
		s := get(d.b[j])
		s.nb++
		s.ib = j
	}
	var pairs [][2]int
	for i := a0; i < a1; i++ {
		if s := counts[d.a[i]]; s.na == 1 && s.nb == 1 {
			pairs = append(pairs, [2]int{i, s.ib})
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	var tails []int
	back := make([]int, len(pairs))
	for i, p := range pairs {
		pos := sort.Search(len(tails), func(t int) bool { return pairs[tails[t]][1] >= p[1] })
		back[i] = -1
		if pos > 0 {
			back[i] = tails[pos-1]
		}
		if pos == len(tails) {
			tails = append(tails, i)
		} else {
			tails[pos] = i
		}
	}
	out := make([][2]int, len(tails))
	for i, k := tails[len(tails)-1], len(tails)-1; k >= 0; k-- {
		out[k] = pairs[i]
		i = back[i]
	}
	return out
}

func formatUnified(ops []diffOp) string {
	var b strings.Builder
	b.WriteString("--- old\n+++ new\n")
	// aLine[i] and bLine[i] count the lines consumed before ops[i].
	aLine := make([]int, len(ops)+1)
	bLine := make([]int, len(ops)+1)
	for i, op := range ops {
		aLine[i+1], bLine[i+1] = aLine[i], bLine[i]
		if op.kind != '+' {
			aLine[i+1]++
		}
		if op.kind != '-' {
			bLine[i+1]++
		}
	}
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := max(0, i-diffContext)
		last := i
		for j := i + 1; j < len(ops) && j-last <= 2*diffContext+1; j++ {
			if ops[j].kind != ' ' {
				last = j
			}
		}
		end := min(len(ops), last+diffContext+1)
		fmt.Fprintf(&b, "@@ -%s +%s @@\n", hunkRange(aLine[start], aLine[end]-aLine[start]), hunkRange(bLine[start], bLine[end]-bLine[start]))
		for _, op := range ops[start:end] {
			b.WriteByte(op.kind)
			b.WriteString(op.line)
			b.WriteByte('\n')
		}
		i = end
	}
	return b.String()
}

func hunkRange(before, count int) string {
	if count == 0 {
		return fmt.Sprintf("%d,0", before)
	}
	return fmt.Sprintf("%d,%d", before+1, count)
}
