package handlers

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/access"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
	"github.com/rajsinghtech/tsflow/backend/internal/services"
)

// DataCoverage says whether stored flows cover a query window.
type DataCoverage struct {
	DataStart        *time.Time  `json:"dataStart,omitempty" jsonschema:"Oldest stored minute for this tailnet. Absent when nothing is stored."`
	DataEnd          *time.Time  `json:"dataEnd,omitempty" jsonschema:"End of the newest stored minute for this tailnet. Absent when nothing is stored."`
	Complete         bool        `json:"complete" jsonschema:"False when part of the window has no stored data because it is older than dataStart or has not been ingested yet. An empty or small result then does not mean there was no traffic."`
	IncompleteReason string      `json:"incompleteReason,omitempty" jsonschema:"Why complete is false."`
	HourlyOnly       *HourlyOnly `json:"hourlyOnly,omitempty" jsonschema:"Present when part of the window is stored only as hourly totals. The result then covers whole hours in that part."`
}

func (h *Handlers) pollerFor(tailnetID string) *services.Poller {
	if h == nil {
		return nil
	}
	if h.registry != nil {
		if entry, ok := h.registry.Get(tailnetID); ok && entry != nil {
			return entry.Poller
		}
		return nil
	}
	if tailnetID == database.DefaultTailnetID {
		return h.poller
	}
	return nil
}

// IngestSnapshot is every poller's progress at one moment. Take it before
// reading flows: a backlog that finishes during the read would otherwise
// make a partial answer look complete.
type IngestSnapshot map[string]services.IngestProgress

func (h *Handlers) IngestSnapshot() IngestSnapshot {
	snap := IngestSnapshot{}
	if h == nil {
		return snap
	}
	if h.registry == nil {
		snap[database.DefaultTailnetID] = h.poller.IngestProgress()
		return snap
	}
	for _, entry := range h.registry.List() {
		if entry != nil {
			snap[entry.ID] = entry.Poller.IngestProgress()
		}
	}
	return snap
}

// WindowCoverage reports whether stored flows cover [start, end) for a
// tailnet. before is the snapshot taken before the flows were read.
func (h *Handlers) WindowCoverage(ctx context.Context, before IngestSnapshot, tailnetID string, start, end time.Time) DataCoverage {
	if h == nil || h.store == nil {
		return DataCoverage{IncompleteReason: "No database is configured."}
	}
	ctx, cancel := context.WithTimeout(ctx, ShortQueryTimeout)
	defer cancel()
	dataRange, err := h.store.GetDataRange(ctx, tailnetID)
	if err != nil {
		log.Printf("WARN data coverage for %s: %v", tailnetID, err)
		return DataCoverage{IncompleteReason: "The stored data range could not be read."}
	}
	return windowCoverage(dataRange, before[tailnetID], h.pollerFor(tailnetID).IngestProgress(), start, end)
}

func windowCoverage(dataRange *database.DataRange, before, after services.IngestProgress, start, end time.Time) DataCoverage {
	if dataRange == nil || dataRange.Count == 0 {
		return DataCoverage{IncompleteReason: "No flow data is stored for this tailnet."}
	}
	earliest, latest := dataRange.Earliest, dataRange.Latest
	out := DataCoverage{DataStart: &earliest, DataEnd: &latest}
	var reasons []string
	if earliest.After(start) {
		reasons = append(reasons, fmt.Sprintf("Stored data starts at %s, after the window starts.", earliest.UTC().Format(time.RFC3339)))
	}
	for _, g := range []services.IngestProgress{before, after} {
		if g.Missing(start, end) {
			reasons = append(reasons, fmt.Sprintf("Flow logs between %s and %s have not all been ingested yet.",
				g.Unfilled.Start.UTC().Format(time.RFC3339), g.Unfilled.End.UTC().Format(time.RFC3339)))
			break
		}
	}
	out.Complete = len(reasons) == 0
	out.IncompleteReason = strings.Join(reasons, " ")
	return out
}

// SkipCacheWhileUnfilled wraps a caching middleware so that browsers do not
// keep answers for a window whose logs are still being ingested. With
// lookback set, the routes also read time before the window.
func (h *Handlers) SkipCacheWhileUnfilled(cache gin.HandlerFunc, lookback bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		ident, restricted := access.FromGin(c)
		binding, err := h.BindTailnet(restricted, ident.Allow, c.Query("tailnet"))
		if err == nil {
			if gap := binding.Poller.IngestProgress().Unfilled; gap != nil {
				start, end, err := h.parseTimeRange(c)
				if err == nil && (gap.Overlaps(start, end) || lookback && gap.Start.Before(end)) {
					c.Header("Cache-Control", "no-store")
					c.Next()
					return
				}
			}
		}
		cache(c)
	}
}
