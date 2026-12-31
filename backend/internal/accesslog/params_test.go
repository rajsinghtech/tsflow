package accesslog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"testing"
)

func logged(attrs []slog.Attr) map[string]any {
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).LogAttrs(context.Background(), slog.LevelInfo, "access", attrs...)
	var m map[string]any
	_ = json.Unmarshal(buf.Bytes(), &m)
	return m
}

func TestQueryPaddingCannotHideFilters(t *testing.T) {
	pad := strings.Repeat("x", 3000)
	spaces := strings.Repeat("+", 3000)
	q, _ := url.ParseQuery("pad=" + pad + "&q=" + pad + "&user=" + spaces + "eve@example.com&user=ignored" +
		"&actor=,,%20,~" + spaces + "bob&actor=ada@example.com,ada@example.com&cursor=a%26user%3Dfake")
	m := logged(queryAttrs(nil, q))
	want := "user=eve@example.com&actor=~bob,ada@example.com&q=" + pad[:maxValue] + "...&cursor=a%26user%3Dfake"
	if m["query"] != want {
		t.Errorf("query = %v\nwant %s", m["query"], want)
	}
	if other, _ := m["query_other"].(string); !strings.HasPrefix(other, "pad=") || len(other) > maxOther+3 {
		t.Errorf("query_other = %q", other)
	}
}

func TestLongListSaysHowManyWereLeftOut(t *testing.T) {
	var vals []string
	for i := range maxListItems + 5 {
		vals = append(vals, fmt.Sprint(i))
	}
	got := listValues(vals, false)
	if len(got) != maxListItems+1 || got[maxListItems] != "...(5 more)" {
		t.Errorf("list = %v", got)
	}
}

func TestArgPaddingCannotHideFilters(t *testing.T) {
	raw := json.RawMessage(`{"query":"` + strings.Repeat("x", 3000) + `","actor":["", ",,ada@example.com"],"limit":5,"zzz":1}`)
	m := logged(argsAttr(nil, raw, map[string]bool{"query": true, "actor": true, "limit": true}, false))
	args, _ := m["mcp_args"].(map[string]any)
	if actor, _ := args["actor"].([]any); len(actor) != 1 || actor[0] != "ada@example.com" || args["limit"] != 5.0 {
		t.Errorf("args = %v", args)
	}
	if _, ok := args["zzz"]; ok || m["mcp_args_omitted"] != 1.0 {
		t.Errorf("unknown arg kept: %v", m)
	}

	many := map[string]int{}
	for i := range 20 {
		many[fmt.Sprint("k", i)] = i
	}
	raw, _ = json.Marshal(many)
	m = logged(argsAttr(nil, raw, nil, true))
	if args, _ := m["mcp_args"].(map[string]any); len(args) != maxOtherArgs || m["mcp_args_omitted"] != 12.0 {
		t.Errorf("unbounded args: %v", m)
	}
}
