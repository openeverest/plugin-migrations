package migration

import (
	"context"
	"errors"
	"time"

	"github.com/openeverest/plugin-migrations/backend/internal/engine"
)

// Completion is the first durably observed final result, independent of a worker.
// CompletedAt is the backend observation time, not the engine's cutover time.
type Completion struct {
	Phase       engine.Phase    `json:"phase"`
	Message     string          `json:"message"`
	Error       string          `json:"error"`
	Progress    engine.Progress `json:"progress"`
	CompletedAt time.Time       `json:"completedAt"`
}

func (c Completion) validate() error {
	if c.Phase != engine.PhaseCompleted || c.CompletedAt.IsZero() {
		return errors.New("invalid migration completion snapshot")
	}
	return nil
}

func cloneProgress(progress engine.Progress) engine.Progress {
	if progress.LastReplicatedAt != nil {
		at := *progress.LastReplicatedAt
		progress.LastReplicatedAt = &at
	}
	return progress
}

func (s *Service) saveCompletion(ctx context.Context, id string, observed observation) (Record, error) {
	completion := &Completion{
		Phase: observed.status.Phase, Message: observed.status.Message, Error: observed.status.Error,
		Progress: cloneProgress(observed.status.Progress), CompletedAt: observed.at.UTC(),
	}
	if err := completion.validate(); err != nil {
		return Record{}, err
	}
	completion.Progress.ReadyForCutover = false
	record, err := s.updateRecord(ctx, id, func(record *Record) bool {
		if record.Completion != nil {
			return false
		}
		record.Completion = completion
		return true
	})
	if err != nil {
		// The API may have committed the update before its response was lost.
		if ctx.Err() == nil {
			if saved, readErr := s.store.Get(ctx, id); readErr == nil && saved.Completion != nil && saved.Completion.validate() == nil {
				return saved, nil
			}
		}
		return Record{}, err
	}
	if err := record.Completion.validate(); err != nil {
		return Record{}, err
	}
	return record, nil
}

// updateRecord retries only persistence, so an accepted worker command is never
// replayed because a concurrent lifecycle timestamp changed the record.
func (s *Service) updateRecord(ctx context.Context, id string, mutate func(*Record) bool) (Record, error) {
	var err error
	for range 3 {
		if err := ctx.Err(); err != nil {
			return Record{}, err
		}
		record, readErr := s.store.Get(ctx, id)
		if readErr != nil {
			return Record{}, readErr
		}
		if !mutate(&record) {
			return record, nil
		}
		var updated Record
		updated, err = s.store.Update(ctx, record)
		if err == nil {
			return updated, nil
		}
		if KindOf(err) != KindConflict {
			return Record{}, err
		}
	}
	return Record{}, err
}
