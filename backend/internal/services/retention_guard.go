package services

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rajsinghtech/tsflow/backend/internal/config"
)

// RetentionStore is the part of the store the retention guard uses.
type RetentionStore interface {
	RetentionReviewPending(ctx context.Context, tailnetID string) (bool, error)
	SettleRetentionReview(ctx context.Context, tailnetID string) error
	HasIngestedObjects(ctx context.Context, tailnetID string) (bool, error)
	OldestFlow(ctx context.Context, tailnetID string) (time.Time, error)
}

// CheckRetentionDefault runs before any cleanup, once for each tailnet that
// holds data from an earlier release. Those releases kept data forever when
// the process backend was S3 or GCS. If the default retention would now
// delete such data and the operator has not chosen a retention, it returns
// an error asking for one.
//
// The earlier configuration is unknown, so stored objects count as evidence
// whatever the backend is now. Other tailnets already had this default.
func CheckRetentionDefault(ctx context.Context, store RetentionStore, cfg *config.Config, specs []config.TailnetSpec, base PollerConfig, now time.Time) error {
	objectStore := base.FlowBackend == config.FlowBackendS3 || base.FlowBackend == config.FlowBackendGCS
	var found, settle []string
	for _, spec := range specs {
		pending, err := store.RetentionReviewPending(ctx, spec.ID)
		if err != nil {
			return err
		}
		if !pending {
			continue
		}
		if spec.SetupError != nil && spec.SetupError.SettingsUnknown {
			// Not cleaned up until its settings are fixed; review it then.
			continue
		}
		settle = append(settle, spec.ID)
		if strings.TrimSpace(cfg.Retention) != "" || spec.Retention != nil {
			continue
		}
		if !objectStore {
			objects, err := store.HasIngestedObjects(ctx, spec.ID)
			if err != nil {
				return err
			}
			if !objects {
				continue
			}
		}
		oldest, err := store.OldestFlow(ctx, spec.ID)
		if err != nil {
			return err
		}
		if !oldest.IsZero() && oldest.Before(now.Add(-base.Retention)) {
			found = append(found, fmt.Sprintf("%s since %s", spec.ID, oldest.Format("2006-01-02")))
		}
	}
	if len(found) > 0 {
		keep := fmt.Sprintf("%dh", int(base.Retention.Hours()))
		return fmt.Errorf("the default retention of %s would delete flow data stored by an earlier release: %s. "+
			"No flow data was deleted. Set TSFLOW_RETENTION to choose: %s applies the default, 0 keeps everything, or give another duration",
			keep, strings.Join(found, ", "), keep)
	}
	for _, id := range settle {
		if err := store.SettleRetentionReview(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
