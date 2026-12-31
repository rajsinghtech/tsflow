package handlers

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

const hourSeconds = 3600

// HourlyOnly tells a caller that part of the window it asked for is stored
// only as hourly totals.
type HourlyOnly struct {
	Until          time.Time `json:"until" jsonschema:"Before this time only hourly totals are stored."`
	RequestedStart time.Time `json:"requestedStart" jsonschema:"Window start that was asked for."`
	RequestedEnd   time.Time `json:"requestedEnd" jsonschema:"Window end that was asked for."`
	Start          time.Time `json:"start" jsonschema:"Start of the window the result covers, widened to a whole hour."`
	End            time.Time `json:"end" jsonschema:"End of the window the result covers."`
	Note           string    `json:"note"`
}

// HourlyOnlyWindow returns the window a read of [start, end) covers. The
// result is nil, and the window unchanged, when minute data covers it.
func (h *Handlers) HourlyOnlyWindow(ctx context.Context, tailnetID string, start, end time.Time) (time.Time, time.Time, *HourlyOnly) {
	if h == nil || h.store == nil {
		return start, end, nil
	}
	ctx, cancel := context.WithTimeout(ctx, ShortQueryTimeout)
	defer cancel()
	w, ok, err := h.store.TieredWindow(ctx, tailnetID, start, end)
	if err != nil {
		log.Printf("WARN retention tier for %s: %v", tailnetID, err)
		return start, end, nil
	}
	if !ok {
		return start, end, nil
	}
	return w.Start, w.End, hourlyOnly(w, start, end)
}

func hourlyOnly(w database.HourlyWindow, start, end time.Time) *HourlyOnly {
	return &HourlyOnly{
		Until: w.Until, RequestedStart: start, RequestedEnd: end, Start: w.Start, End: w.End,
		Note: fmt.Sprintf("Only hourly data is stored before %s. This result covers whole hours there, from %s to %s.",
			w.Until.UTC().Format(time.RFC3339), w.Start.UTC().Format(time.RFC3339), w.End.UTC().Format(time.RFC3339)),
	}
}

const hourlyOnlyKey = "tsflow.hourlyOnly"

// parseStoredRange is parseTimeRange for routes that read stored flows. It
// widens a window that reaches into hourly-only data.
func (h *Handlers) parseStoredRange(c *gin.Context, tailnetID string) (time.Time, time.Time, error) {
	start, end, err := h.parseTimeRange(c)
	if err != nil {
		return start, end, err
	}
	start, end, only := h.HourlyOnlyWindow(c.Request.Context(), tailnetID, start, end)
	if only != nil {
		c.Set(hourlyOnlyKey, only)
	}
	return start, end, nil
}

func hourlyOnlyOf(c *gin.Context) *HourlyOnly {
	v, _ := c.Get(hourlyOnlyKey)
	only, _ := v.(*HourlyOnly)
	return only
}

// withHourlyOnly adds the hourlyOnly field to response metadata.
func withHourlyOnly(c *gin.Context, meta gin.H) gin.H {
	if only := hourlyOnlyOf(c); only != nil {
		meta["hourlyOnly"] = only
	}
	return meta
}

func storedBucketSize(c *gin.Context, start, end time.Time) int64 {
	size := bucketSizeForRange(start, end)
	if hourlyOnlyOf(c) != nil {
		return max(size, hourSeconds)
	}
	return size
}
