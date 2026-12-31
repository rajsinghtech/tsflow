package mcpserver

import (
	"context"
	"crypto/rand"
	"reflect"
	"strings"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/handlers"
)

// widenedPrefix marks a start time the wrapper widened to a whole hour.
// Such a window may run past maxWindow by the widening. The random part
// keeps callers from asking for that themselves.
var widenedPrefix = "widened-" + rand.Text() + ":"

// widenedSlack is the most that widening both ends adds.
const widenedSlack = 2 * time.Hour

func splitWidened(raw string) (string, time.Duration) {
	if rest, ok := strings.CutPrefix(raw, widenedPrefix); ok {
		return rest, widenedSlack
	}
	return raw, 0
}

// widenInput replaces the window of a tool's input with the whole hours the
// store will read when part of it has only hourly data. Input it cannot
// read is passed on for the tool to reject.
func widenInput[In any](ctx context.Context, s *Service, v Viewer, in In) (In, *handlers.HourlyOnly) {
	val := reflect.ValueOf(&in).Elem()
	if val.Kind() != reflect.Struct {
		return in, nil
	}
	tailnet, start, end := val.FieldByName("Tailnet"), val.FieldByName("Start"), val.FieldByName("End")
	for _, f := range []reflect.Value{tailnet, start, end} {
		if !f.IsValid() || f.Kind() != reflect.String || !f.CanSet() {
			return in, nil
		}
	}
	binding, err := s.bind(v, tailnet.String())
	if err != nil {
		return in, nil
	}
	from, to, err := parseWindow(start.String(), end.String())
	if err != nil {
		return in, nil
	}
	wFrom, wTo, only := s.h.HourlyOnlyWindow(ctx, binding.ID, from, to)
	if only == nil {
		return in, nil
	}
	start.SetString(widenedPrefix + wFrom.UTC().Format(time.RFC3339Nano))
	end.SetString(wTo.UTC().Format(time.RFC3339Nano))
	return in, only
}
