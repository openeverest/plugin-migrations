package migration

import (
	"context"
	"encoding/json"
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
			Phase: engine.PhaseCompleted, Message: "Completed with cleanup notes",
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
	original, err := h.store.Get(ctx, "mig-1")
	if err != nil {
		t.Fatal(err)
	}
	observed := completedObservation()
	observed.status.Warnings = []engine.Warning{{Code: "unsuccessfulIndex", Message: "index build failed", Details: json.RawMessage(`{"indexName":"unique_idx"}`)}}
	wantLast := *observed.status.Progress.LastReplicatedAt
	saved, err := h.service.saveCompletion(ctx, original, observed)
	if err != nil {
		t.Fatal(err)
	}
	want := Completion{Message: observed.status.Message,
		Progress:    engine.Progress{BytesTotal: 100, BytesCopied: 100, EventsApplied: 8, LagSeconds: 4, LastReplicatedAt: &wantLast},
		CompletedAt: observed.at,
		Warnings:    []engine.Warning{{Code: "unsuccessfulIndex", Message: "index build failed", Details: json.RawMessage(`{"indexName":"unique_idx"}`)}},
	}
	if !reflect.DeepEqual(saved.Completion, &want) {
		t.Fatalf("completion = %+v, want %+v", saved.Completion, want)
	}
	*observed.status.Progress.LastReplicatedAt = observed.at.Add(time.Hour)
	*saved.Completion.Progress.LastReplicatedAt = observed.at.Add(2 * time.Hour)
	observed.status.Warnings[0].Details[0] = 'x'
	saved.Completion.Warnings[0].Details[0] = 'x'
	observed.at = observed.at.Add(3 * time.Hour)
	observed.status.Message = "a later observation"
	again, err := h.service.saveCompletion(ctx, original, observed)
	if err != nil || !reflect.DeepEqual(again.Completion, &want) || again.ResourceVersion != saved.ResourceVersion {
		t.Fatalf("first result changed: %+v, %v", again.Completion, err)
	}
}

func TestCompletionRetryCannotWriteToReplacementRecord(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	first, err := h.store.Get(ctx, "mig-1")
	if err != nil {
		t.Fatal(err)
	}
	observed := completedObservation()
	observed.status.Warnings = []engine.Warning{{Code: "unsuccessfulIndex", Message: "original report"}}
	h.controller.status = observed.status
	h.service.store = updateInterceptStore{Store: h.store, update: func(context.Context, Record) (Record, error) {
		return Record{}, errors.New("failed write")
	}}
	if _, err := h.service.Get(ctx, "jwt", first.ID); KindOf(err) != KindUnavailable {
		t.Fatalf("expected a failed write, got %v", err)
	}
	h.service.store = h.store
	if err := h.store.Delete(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	replacement, err := h.store.Create(ctx, Record{ID: first.ID, Engine: first.Engine, Target: first.Target})
	if err != nil || replacement.UID == first.UID {
		t.Fatalf("replace migration: %+v, %v", replacement, err)
	}
	if _, _, err := h.service.refresh(ctx, first); KindOf(err) != KindNotFound {
		t.Fatalf("stale retry reached replacement migration: %v", err)
	}
	h.controller.status = engine.Status{Phase: engine.PhaseReplicating}
	view, err := h.service.Get(ctx, "jwt", replacement.ID)
	if err != nil || view.Phase != engine.PhaseReplicating || len(view.Warnings) != 0 {
		t.Fatalf("replacement inherited previous result: %+v, %v", view, err)
	}
}

func TestSaveCompletionRetriesWithoutLosingLifecycleTimestamps(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	original, err := h.store.Get(ctx, "mig-1")
	if err != nil {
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
	saved, err := h.service.saveCompletion(ctx, original, observed)
	if err != nil || calls != 2 || saved.StartedAt == nil || !saved.StartedAt.Equal(started) ||
		saved.CutoverRequestedAt == nil || !saved.CutoverRequestedAt.Equal(cutover) || !saved.Completion.CompletedAt.Equal(observed.at) {
		t.Fatalf("save after conflict = %+v, calls %d, %v", saved, calls, err)
	}
	encoded, err := json.Marshal(saved.Completion)
	if err != nil {
		t.Fatal(err)
	}
	var completionFields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &completionFields); err != nil || string(completionFields["warnings"]) != "[]" {
		t.Fatalf("completion without warnings: %s, %v", encoded, err)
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
	original, err := h.store.Get(ctx, "mig-1")
	if err != nil {
		t.Fatal(err)
	}
	observed := completedObservation()
	winner := &Completion{Message: "first writer", CompletedAt: observed.at.Add(-time.Second)}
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
	saved, err := h.service.saveCompletion(ctx, original, observed)
	if err != nil || calls != 1 || !reflect.DeepEqual(saved.Completion, winner) {
		t.Fatalf("concurrent result = %+v, calls %d, %v", saved.Completion, calls, err)
	}
	view := newView(saved, saved.Completion.observation())
	if view.Warnings == nil || len(view.Warnings) != 0 {
		t.Fatalf("expected an empty warnings array for a legacy result, got %#v", view.Warnings)
	}
}

func TestSaveCompletionReadsBackLostAcknowledgment(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	original, err := h.store.Get(ctx, "mig-1")
	if err != nil {
		t.Fatal(err)
	}
	h.service.store = updateInterceptStore{Store: h.store, update: func(ctx context.Context, record Record) (Record, error) {
		if _, err := h.store.Update(ctx, record); err != nil {
			t.Fatal(err)
		}
		return Record{}, errors.New("response lost")
	}}
	saved, err := h.service.saveCompletion(ctx, original, completedObservation())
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
			original, err := h.store.Get(ctx, "mig-1")
			if err != nil {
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
			if _, err := h.service.saveCompletion(ctx, original, observed); err == nil {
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
