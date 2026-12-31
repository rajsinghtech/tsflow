package accesslog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// Each parameter and argument has its own budget, so padding one cannot
// push another out of the line.
const (
	maxValue     = 256
	maxListItems = 20
	maxListItem  = 128
	maxOther     = 256
	maxOtherArgs = 8
)

// queryParams are the parameters the API routes read, in the order they are
// logged. list marks those that take several values, repeated or
// comma-separated. For the rest the routes read only the first value.
var queryParams = []struct {
	key  string
	list bool
}{
	{key: "tailnet"}, {key: "start"}, {key: "end"}, {key: "since"}, {key: "lookback"},
	{key: "user"}, {key: "actor", list: true}, {key: "target", list: true}, {key: "targetId", list: true},
	{key: "node"}, {key: "nodeId"}, {key: "ips", list: true}, {key: "me"}, {key: "q"},
	{key: "event", list: true}, {key: "action", list: true}, {key: "category", list: true},
	{key: "actorType", list: true}, {key: "targetType", list: true}, {key: "origin", list: true},
	{key: "failed"}, {key: "ephemeral"}, {key: "trafficTypes", list: true},
	{key: "sort"}, {key: "limit"}, {key: "offset"}, {key: "cursor"},
	{key: "format"}, {key: "live"}, {key: "tzOffset"},
}

// listArgs are the MCP arguments whose items may also be comma-separated.
var listArgs = map[string]bool{"actor": true, "target": true, "event": true, "category": true, "actorType": true}

var queryEscaper = strings.NewReplacer("%", "%25", "&", "%26", "=", "%3D")

// queryAttrs logs the known parameters in a fixed order. Others follow in a
// field of their own, so a parameter missing from queryParams is still seen.
func queryAttrs(attrs []slog.Attr, q url.Values) []slog.Attr {
	if len(q) == 0 {
		return attrs
	}
	var parts []string
	known := make(map[string]bool, len(queryParams))
	for _, p := range queryParams {
		known[p.key] = true
		vals := q[p.key]
		if len(vals) == 0 {
			continue
		}
		v := value(vals[0], maxValue)
		if p.list {
			v = strings.Join(listValues(vals, true), ",")
		}
		parts = append(parts, p.key+"="+queryEscaper.Replace(v))
	}
	if len(parts) > 0 {
		attrs = append(attrs, slog.String("query", strings.Join(parts, "&")))
	}
	other := url.Values{}
	for k, v := range q {
		if !known[k] {
			other[k] = v
		}
	}
	if len(other) > 0 {
		attrs = append(attrs, slog.String("query_other", clip(other.Encode(), maxOther)))
	}
	return attrs
}

func value(s string, n int) string {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "~"); ok {
		s = "~" + strings.TrimSpace(rest)
	}
	return clip(s, n)
}

// listValues trims and dedupes a list and ends an overlong one with the
// number left out.
func listValues(vals []string, split bool) []string {
	out := []string{}
	seen := map[string]bool{}
	omitted := 0
	addItem := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		if len(out) == maxListItems {
			omitted++
			return
		}
		out = append(out, value(v, maxListItem))
	}
	for _, v := range vals {
		if !split {
			addItem(v)
			continue
		}
		for part := range strings.SplitSeq(v, ",") {
			addItem(part)
		}
	}
	if omitted > 0 {
		out = append(out, fmt.Sprintf("...(%d more)", omitted))
	}
	return out
}

// argsAttr logs MCP arguments sorted by name. accepted, when set, limits
// them to the names the tool takes.
func argsAttr(attrs []slog.Attr, raw json.RawMessage, accepted map[string]bool, bounded bool) []slog.Attr {
	var args map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&args) != nil || len(args) == 0 {
		return attrs
	}
	var group []any
	omitted := 0
	for _, k := range slices.Sorted(maps.Keys(args)) {
		if (accepted != nil && !accepted[k]) || (bounded && len(group) == maxOtherArgs) {
			omitted++
			continue
		}
		group = append(group, slog.Any(clip(k, 64), argValue(k, args[k])))
	}
	if len(group) > 0 {
		attrs = append(attrs, slog.Group("mcp_args", group...))
	}
	if omitted > 0 {
		attrs = append(attrs, slog.Int("mcp_args_omitted", omitted))
	}
	return attrs
}

func argValue(key string, v any) any {
	switch v := v.(type) {
	case string:
		return value(v, maxValue)
	case bool, nil:
		return v
	case json.Number:
		if len(v) > 32 {
			return clip(string(v), 32)
		}
		return v
	case []any:
		items := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				items = append(items, s)
			} else {
				b, _ := json.Marshal(item)
				items = append(items, string(b))
			}
		}
		return listValues(items, listArgs[key])
	}
	b, _ := json.Marshal(v)
	return clip(string(b), maxValue)
}
