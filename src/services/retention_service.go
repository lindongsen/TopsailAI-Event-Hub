package services

import (
	"context"
	"fmt"
	"time"

	"event_hub/src/utils"
)

// RetentionStore is the persistence seam the retention sweep depends on.
//
// It is an interface so the sweep can be verified without a live database, and
// so the concrete repository stays the only component that knows the SQL.
type RetentionStore interface {
	DeleteOlderThan(ctx context.Context, cutoffMs int64, batchSize int) (int, error)
}

// RetentionRecorder receives the number of events a sweep removed. It is
// optional: a service built without metrics keeps working.
type RetentionRecorder interface {
	IncEventsDeleted(count int64)
}

// RetentionService removes stored events older than the configured window.
//
// The service exists because an event store that only grows is a defect: every
// intake path writes rows and nothing else ever removes them. The sweep is the
// matching removal path, and it is bounded in both time and batch size so it
// cannot hold the write lock for an unbounded time.
type RetentionService struct {
	store     RetentionStore
	retention time.Duration
	batchSize int
	now       func() int64

	// recorder receives the removed-event count. It is optional.
	recorder RetentionRecorder
}

// NewRetentionService builds the retention service over the store.
func NewRetentionService(store RetentionStore, retention time.Duration, batchSize int) *RetentionService {
	return &RetentionService{
		store:     store,
		retention: retention,
		batchSize: batchSize,
		now:       func() int64 { return time.Now().UTC().UnixMilli() },
	}
}

// WithRecorder attaches a recorder so removed events are counted.
func (s *RetentionService) WithRecorder(recorder RetentionRecorder) *RetentionService {
	s.recorder = recorder
	return s
}

// Sweep removes every event older than the retention window, in bounded batches,
// and returns the total number removed.
//
// The loop stops when a batch removes nothing, which is the normal end state:
// either no expired event remains, or the remaining expired events still have a
// pending delivery and are skipped by the repository. A bounded iteration count
// is kept as a second guard, so a repository that always reports a full batch
// cannot spin forever.
func (s *RetentionService) Sweep(ctx context.Context) (int, error) {
	if s.store == nil {
		return 0, nil
	}
	if s.retention <= 0 {
		return 0, fmt.Errorf("retention window must be positive")
	}

	cutoffMs := s.now() - s.retention.Milliseconds()
	total := 0

	const maxBatches = 1000
	for batch := 0; batch < maxBatches; batch++ {
		if err := ctx.Err(); err != nil {
			return total, nil
		}

		removed, err := s.store.DeleteOlderThan(ctx, cutoffMs, s.batchSize)
		if err != nil {
			utils.Error("retention sweep failed", map[string]any{
				"cutoff_ms": cutoffMs,
				"removed":   total,
				"error":     err.Error(),
			})
			return total, fmt.Errorf("delete expired events: %w", err)
		}
		total += removed
		if removed < s.batchSize {
			break
		}
	}

	if total > 0 {
		if s.recorder != nil {
			s.recorder.IncEventsDeleted(int64(total))
		}
		utils.Info("retention sweep removed expired events", map[string]any{
			"cutoff_ms": cutoffMs,
			"removed":   total,
		})
	}
	return total, nil
}
