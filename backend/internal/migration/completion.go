package migration

import (
	"context"
	"errors"
	"log"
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

func (c Completion) observation() observation {
	if err := c.validate(); err != nil {
		return observation{status: engine.Status{Phase: engine.PhaseUnknown, Error: "The saved migration result could not be read"}}
	}
	return observation{
		status: engine.Status{Phase: c.Phase, Message: c.Message, Error: c.Error, Progress: cloneProgress(c.Progress)},
		at:     c.CompletedAt,
	}
}

// refresh is called with the record's lifecycle lock held. Only a successfully
// persisted result may replace live status with completed history.
func (s *Service) refresh(ctx context.Context, record Record) (Record, observation, error) {
	if record.Completion != nil {
		return record, record.Completion.observation(), nil
	}
	observed := s.observe(ctx, record)
	if observed.status.Phase != engine.PhaseCompleted {
		return record, observed, nil
	}
	saved, err := s.saveCompletion(ctx, record.ID, observed)
	if err != nil {
		if KindOf(err) == KindNotFound {
			return record, observation{}, err
		}
		log.Printf("migration %s: save completion: %v", record.ID, err)
		return record, observation{}, newError(KindUnavailable, "The completed migration result could not be saved; retry reading its status")
	}
	return saved, saved.Completion.observation(), nil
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
