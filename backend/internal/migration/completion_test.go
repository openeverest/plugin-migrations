package migration

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/openeverest/plugin-migrations/backend/internal/engine"
)

type updateInterceptStore struct {
	Store
	update func(context.Context, Record) (Record, error)
}

func (s updateInterceptStore) Update(ctx context.Context, record Record) (Record, error) {
	return s.update(ctx, record)
}

func completedObservation() observation {
	last := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	return observation{
		status: engine.Status{
			Phase: engine.PhaseCompleted, Message: "Completed with cleanup notes", Error: "a retained warning",
			Progress: engine.Progress{BytesTotal: 100, BytesCopied: 100, EventsApplied: 8, LagSeconds: 4,
				LastReplicatedAt: &last, ReadyForCutover: true},
		},
		at: last.Add(time.Second),
	}
}

func TestSaveCompletionKeepsFirstResultAndOwnsProgress(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	observed := completedObservation()
	wantLast := *observed.status.Progress.LastReplicatedAt
	saved, err := h.service.saveCompletion(ctx, "mig-1", observed)
	if err != nil {
		t.Fatal(err)
	}
	want := Completion{Phase: engine.PhaseCompleted, Message: observed.status.Message, Error: observed.status.Error,
		Progress:    engine.Progress{BytesTotal: 100, BytesCopied: 100, EventsApplied: 8, LagSeconds: 4, LastReplicatedAt: &wantLast},
		CompletedAt: observed.at}
	if !reflect.DeepEqual(saved.Completion, &want) {
		t.Fatalf("completion = %+v, want %+v", saved.Completion, want)
	}
	*observed.status.Progress.LastReplicatedAt = observed.at.Add(time.Hour)
	*saved.Completion.Progress.LastReplicatedAt = observed.at.Add(2 * time.Hour)
	observed.at = observed.at.Add(3 * time.Hour)
	observed.status.Message = "a later observation"
	again, err := h.service.saveCompletion(ctx, "mig-1", observed)
	if err != nil || !reflect.DeepEqual(again.Completion, &want) || again.ResourceVersion != saved.ResourceVersion {
		t.Fatalf("first result changed: %+v, %v", again.Completion, err)
	}
}

func TestSaveCompletionRetriesWithoutLosingLifecycleTimestamps(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	observed := completedObservation()
	started, cutover := observed.at.Add(-time.Minute), observed.at.Add(-time.Second)
	calls := 0
	h.service.store = updateInterceptStore{Store: h.store, update: func(ctx context.Context, record Record) (Record, error) {
		calls++
		if calls == 1 {
			concurrent, _ := h.store.Get(ctx, record.ID)
			concurrent.StartedAt, concurrent.CutoverRequestedAt = &started, &cutover
			if _, err := h.store.Update(ctx, concurrent); err != nil {
				t.Fatal(err)
			}
		}
		return h.store.Update(ctx, record)
	}}
	saved, err := h.service.saveCompletion(ctx, "mig-1", observed)
	if err != nil || calls != 2 || saved.StartedAt == nil || !saved.StartedAt.Equal(started) ||
		saved.CutoverRequestedAt == nil || !saved.CutoverRequestedAt.Equal(cutover) || !saved.Completion.CompletedAt.Equal(observed.at) {
		t.Fatalf("save after conflict = %+v, calls %d, %v", saved, calls, err)
	}
	updated, err := h.service.updateRecord(ctx, "mig-1", func(record *Record) bool {
		record.CutoverRequestedAt = &started
		return true
	})
	if err != nil || !reflect.DeepEqual(updated.Completion, saved.Completion) {
		t.Fatalf("timestamp update lost completion: %+v, %v", updated, err)
	}
}

func TestSaveCompletionAdoptsConcurrentWinner(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	observed := completedObservation()
	winner := &Completion{Phase: engine.PhaseCompleted, Message: "first writer", CompletedAt: observed.at.Add(-time.Second)}
	calls := 0
	h.service.store = updateInterceptStore{Store: h.store, update: func(ctx context.Context, record Record) (Record, error) {
		calls++
		current, _ := h.store.Get(ctx, record.ID)
		current.Completion = winner
		if _, err := h.store.Update(ctx, current); err != nil {
			t.Fatal(err)
		}
		return h.store.Update(ctx, record)
	}}
	saved, err := h.service.saveCompletion(ctx, "mig-1", observed)
	if err != nil || calls != 1 || !reflect.DeepEqual(saved.Completion, winner) {
		t.Fatalf("concurrent result = %+v, calls %d, %v", saved.Completion, calls, err)
	}
}

func TestSaveCompletionReadsBackLostAcknowledgment(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	h.service.store = updateInterceptStore{Store: h.store, update: func(ctx context.Context, record Record) (Record, error) {
		if _, err := h.store.Update(ctx, record); err != nil {
			t.Fatal(err)
		}
		return Record{}, errors.New("response lost")
	}}
	saved, err := h.service.saveCompletion(ctx, "mig-1", completedObservation())
	if err != nil || saved.Completion == nil {
		t.Fatalf("committed result was not recovered: %+v, %v", saved, err)
	}
}

func TestSaveCompletionFailures(t *testing.T) {
	for _, scenario := range []string{"write failure", "conflict limit", "deleted", "not completed", "missing time", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			h := newHarness(t)
			ctx := context.Background()
			if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
				t.Fatal(err)
			}
			observed := completedObservation()
			calls := 0
			failure := errors.New("storage unavailable")
			h.service.store = updateInterceptStore{Store: h.store, update: func(ctx context.Context, record Record) (Record, error) {
				calls++
				switch scenario {
				case "write failure":
					return Record{}, failure
				case "conflict limit":
					return Record{}, newError(KindConflict, "stale")
				case "deleted":
					if err := h.store.Delete(ctx, record.ID); err != nil {
						t.Fatal(err)
					}
					return h.store.Update(ctx, record)
				default:
					t.Fatal("invalid snapshot/context reached Update")
					return Record{}, nil
				}
			}}
			switch scenario {
			case "not completed":
				observed.status.Phase = engine.PhasePaused
			case "missing time":
				observed.at = time.Time{}
			case "canceled":
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			if _, err := h.service.saveCompletion(ctx, "mig-1", observed); err == nil {
				t.Fatal("save succeeded")
			} else if scenario == "write failure" && !errors.Is(err, failure) {
				t.Fatalf("error = %v", err)
			} else if scenario == "deleted" && KindOf(err) != KindNotFound {
				t.Fatalf("error = %v", err)
			} else if scenario == "conflict limit" && (KindOf(err) != KindConflict || calls != 3) {
				t.Fatalf("retry limit: %d calls, %v", calls, err)
			}
			stored, err := h.store.Get(context.Background(), "mig-1")
			if scenario == "deleted" {
				if KindOf(err) != KindNotFound {
					t.Fatalf("deleted record recreated: %+v, %v", stored, err)
				}
			} else if err != nil || stored.Completion != nil {
				t.Fatalf("failed save changed record: %+v, %v", stored, err)
			}
		})
	}
}
