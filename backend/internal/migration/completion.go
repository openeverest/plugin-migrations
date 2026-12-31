package migration

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/openeverest/plugin-migrations/backend/internal/engine"
)

// Completion is the first durably observed successful result, independent of a worker.
// CompletedAt is the backend observation time, not the engine's cutover time.
type Completion struct {
	Message         string           `json:"message"`
	Progress        engine.Progress  `json:"progress"`
	CompletedAt     time.Time        `json:"completedAt"`
	Warnings        []engine.Warning `json:"warnings"`
	OmittedWarnings int              `json:"omittedWarnings,omitempty"`
}

func (c Completion) validate() error {
	if c.CompletedAt.IsZero() {
		return errors.New("invalid migration completion snapshot")
	}
	return nil
}

func (c Completion) observation() observation {
	if err := c.validate(); err != nil {
		return observation{status: engine.Status{Phase: engine.PhaseUnknown, Error: "The saved migration result could not be read"}}
	}
	return observation{
		status: engine.Status{
			Phase: engine.PhaseCompleted, Message: c.Message,
			Progress: c.Progress, Warnings: c.Warnings,
		},
		at: c.CompletedAt, omittedWarnings: c.OmittedWarnings,
	}
}

// A deleted migration's ID can be reused. Only retry against the same ConfigMap.
type completionKey struct {
	id, uid string
}

// Only a successfully persisted result may replace live status with completed
// history; concurrent observations adopt the first saved result.
func (s *Service) refresh(ctx context.Context, record Record) (Record, observation, error) {
	if record.Completion != nil {
		return record, record.Completion.observation(), nil
	}

	// A finalized PCSM checkpoint omits the index report after a worker
	// restart. Retry the first report before asking the worker again.
	key := completionKey{record.ID, record.UID}

	s.cacheMu.RLock()
	observed, pending := s.pending[key]
	s.cacheMu.RUnlock()

	if !pending {
		observed = s.observe(ctx, record)

		if observed.status.Phase != engine.PhaseCompleted {
			return record, observed, nil
		}

		s.cacheMu.Lock()

		if first, exists := s.pending[key]; exists {
			observed = first
		} else if len(observed.status.Warnings) > 0 {
			s.pending[key] = observed
		}

		s.cacheMu.Unlock()
	}
	saved, err := s.saveCompletion(ctx, record, observed)

	if len(observed.status.Warnings) > 0 && (err == nil || KindOf(err) == KindNotFound) {
		s.cacheMu.Lock()
		delete(s.pending, key)
		s.cacheMu.Unlock()
	}

	if err != nil {
		if KindOf(err) == KindNotFound {
			return record, observation{}, err
		}

		log.Printf("migration %s: save completion: %v", record.ID, err)

		return record, observation{}, newError(KindUnavailable, "The completed migration result could not be saved; retry reading its status")
	}

	return saved, saved.Completion.observation(), nil
}

func (s *Service) saveCompletion(ctx context.Context, original Record, observed observation) (Record, error) {
	if observed.status.Phase != engine.PhaseCompleted {
		return Record{}, errors.New("cannot save completion for a migration that has not completed")
	}
	completion := &Completion{
		Message:     observed.status.Message,
		Progress:    observed.status.Progress,
		CompletedAt: observed.at.UTC(),
		Warnings:    observed.status.Warnings,
	}
	if err := completion.validate(); err != nil {
		return Record{}, err
	}
	completion.Progress.ReadyForCutover = false
	if completion.Warnings == nil {
		completion.Warnings = []engine.Warning{}
	}

	record, err := s.updateRecord(ctx, original.ID, func(record *Record) bool {
		if record.UID != original.UID || record.Completion != nil {
			return false
		}
		record.Completion = completion
		return true
	})
	if err != nil {
		// The API may have committed the update before its response was lost.
		if ctx.Err() == nil {
			saved, readErr := s.store.Get(ctx, original.ID)
			if readErr == nil && saved.UID == original.UID && saved.Completion != nil && saved.Completion.validate() == nil {
				return saved, nil
			}
		}
		return Record{}, err
	}
	if record.UID != original.UID {
		return Record{}, newError(KindNotFound, "migration not found")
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
