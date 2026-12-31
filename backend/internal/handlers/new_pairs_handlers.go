package handlers

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rajsinghtech/tsflow/backend/internal/database"
)

type newPairMetadata struct {
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	Tailnet      string    `json:"tailnet"`
	Lookback     string    `json:"lookback"`
	Limit        int       `json:"limit"`
	Offset       int       `json:"offset"`
	Count        int       `json:"count"`
	HasMore      bool      `json:"hasMore"`
	TrafficTypes []string  `json:"trafficTypes,omitempty"`
	// LookbackStart is start minus the lookback. DataStart is the oldest
	// stored minute. LookbackComplete is false when stored data begins after
	// LookbackStart or part of the lookback is not ingested yet: a pair seen
	// only in the missing time cannot be ruled out, so some listed pairs may
	// not be new.
	LookbackStart    time.Time   `json:"lookbackStart"`
	DataStart        *time.Time  `json:"dataStart,omitempty"`
	LookbackComplete bool        `json:"lookbackComplete"`
	HourlyOnly       *HourlyOnly `json:"hourlyOnly,omitempty"`
}

// GetNewPairs lists src/dst pairs first seen in the selected window.
func (h *Handlers) GetNewPairs(c *gin.Context) {
	tn, ok := h.bindTailnet(c)
	if !ok {
		return
	}
	if h.store == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Database not configured"})
		return
	}
	startTime, endTime, err := h.parseStoredRange(c, tn.id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	query, lookbackLabel, err := parseNewPairQuery(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	scope, ok := h.viewerScope(c)
	if !ok {
		return
	}
	if scope.active {
		query.User = scope.login
		query.ExactUser = true
	}
	query.Aliases = newPairAliases(tn.poller)

	ctx, cancel := context.WithTimeout(c.Request.Context(), DefaultQueryTimeout)
	defer cancel()
	lookbackStart, dataStart, lookbackComplete := h.lookbackCoverage(ctx, tn.id, startTime, query.Lookback)
	pairs, hasMore, err := h.store.ListNewPairs(ctx, tn.id, startTime, endTime, query)
	if err != nil {
		if writeContextError(c, err) {
			return
		}
		log.Printf("ERROR GetNewPairs: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch new pairs"})
		return
	}
	if pairs == nil {
		pairs = []database.NewPair{}
	}
	pairs = h.resolveNewPairs(tn.poller, query.Aliases, pairs)
	labelNewPairs(pairs)
	c.JSON(http.StatusOK, gin.H{
		"pairs": pairs,
		"metadata": newPairMetadata{
			Start:            startTime,
			End:              endTime,
			Tailnet:          tn.id,
			Lookback:         lookbackLabel,
			Limit:            query.Limit,
			Offset:           query.Offset,
			Count:            len(pairs),
			HasMore:          hasMore,
			TrafficTypes:     query.TrafficTypes,
			LookbackStart:    lookbackStart,
			DataStart:        dataStart,
			LookbackComplete: lookbackComplete,
			HourlyOnly:       hourlyOnlyOf(c),
		},
	})
}

func parseNewPairQuery(c *gin.Context) (database.NewPairQuery, string, error) {
	lookback, label, err := parseLookback(c.Query("lookback"))
	if err != nil {
		return database.NewPairQuery{}, "", err
	}
	query := database.NewPairQuery{
		Lookback: lookback,
		Limit:    database.RankDefaultLimit,
	}
	if raw := c.Query("limit"); raw != "" {
		limit, convErr := strconv.Atoi(raw)
		if convErr != nil || limit <= 0 || limit > database.RankMaxLimit {
			return query, "", fmt.Errorf("limit must be a positive integer no larger than %d", database.RankMaxLimit)
		}
		query.Limit = limit
	}
	if raw := c.Query("offset"); raw != "" {
		offset, convErr := strconv.Atoi(raw)
		if convErr != nil || offset < 0 || offset > database.RankMaxOffset {
			return query, "", fmt.Errorf("offset must be a non-negative integer no larger than %d", database.RankMaxOffset)
		}
		query.Offset = offset
	}
	trafficTypes, err := parseBandwidthTrafficTypes(c.Query("trafficTypes"))
	if err != nil {
		return query, "", err
	}
	query.TrafficTypes = trafficTypes
	return query, label, nil
}

func parseLookback(raw string) (time.Duration, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return database.NewPairDefaultLookback, formatLookback(database.NewPairDefaultLookback), nil
	}
	var lookback time.Duration
	if strings.HasSuffix(raw, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(raw, "d"))
		// Check the day count before multiplying so a huge value cannot wrap
		// around into the allowed range.
		if err != nil || days <= 0 || days > int(database.NewPairMaxLookback/(24*time.Hour)) {
			return 0, "", fmt.Errorf("lookback must be between %s and %s", database.NewPairMinLookback, database.NewPairMaxLookback)
		}
		lookback = time.Duration(days) * 24 * time.Hour
	} else {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return 0, "", fmt.Errorf("lookback must be between %s and %s", database.NewPairMinLookback, database.NewPairMaxLookback)
		}
		lookback = parsed
	}
	if lookback < database.NewPairMinLookback || lookback > database.NewPairMaxLookback {
		return 0, "", fmt.Errorf("lookback must be between %s and %s", database.NewPairMinLookback, database.NewPairMaxLookback)
	}
	return lookback, formatLookback(lookback), nil
}

func formatLookback(lookback time.Duration) string {
	if lookback%(24*time.Hour) == 0 {
		return fmt.Sprintf("%dd", int(lookback/(24*time.Hour)))
	}
	if lookback%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(lookback/time.Hour))
	}
	return lookback.String()
}

func labelNewPairs(pairs []database.NewPair) {
	for i := range pairs {
		if name, ok := derpRelayLabel(pairs[i].SrcNodeID); ok {
			pairs[i].SrcHostname = name
		}
		if name, ok := derpRelayLabel(pairs[i].DstNodeID); ok {
			pairs[i].DstHostname = name
		}
	}
}

// LookbackCoverage is lookbackCoverage for callers outside this package,
// so the MCP new_connections tool reports the same coverage as this route.
func (h *Handlers) LookbackCoverage(ctx context.Context, tailnetID string, start time.Time, lookback time.Duration) (time.Time, *time.Time, bool) {
	return h.lookbackCoverage(ctx, tailnetID, start, lookback)
}

// lookbackCoverage reports where a new-pair lookback begins, the oldest
// stored minute, and whether stored data covers the whole lookback.
func (h *Handlers) lookbackCoverage(ctx context.Context, tailnetID string, start time.Time, lookback time.Duration) (time.Time, *time.Time, bool) {
	lookbackStart := start.Add(-lookback)
	var dataStart *time.Time
	if dataRange, err := h.store.GetDataRange(ctx, tailnetID); err != nil {
		log.Printf("WARN new pairs data range: %v", err)
	} else if dataRange != nil && dataRange.Count > 0 {
		earliest := dataRange.Earliest
		dataStart = &earliest
	}
	complete := dataStart != nil && !dataStart.After(lookbackStart) &&
		!h.pollerFor(tailnetID).IngestProgress().Missing(lookbackStart, start)
	return lookbackStart, dataStart, complete
}
