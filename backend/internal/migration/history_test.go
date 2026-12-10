package migration

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openeverest/plugin-migrations/backend/internal/engine"
	"github.com/openeverest/plugin-migrations/backend/internal/engine/pcsm"
	"github.com/openeverest/plugin-migrations/backend/internal/everest"
)

type statusInterceptController struct {
	engine.Controller
	status func(context.Context) (engine.Status, error)
}

func (c statusInterceptController) Status(ctx context.Context) (engine.Status, error) {
	return c.status(ctx)
}

func TestCompletedHistorySurvivesRestartWithoutWorkerOrEngine(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	h.service.Reconcile(ctx)
	h.controller.status = completedObservation().status
	h.service.Reconcile(ctx)
	saved, err := h.store.Get(ctx, "mig-1")
	if err != nil || saved.Completion == nil {
		t.Fatalf("completion not captured: %+v, %v", saved, err)
	}
	statusCalls, syncCalls := h.controller.statusCalls, h.workloads.syncCalls
	h.controller.err = errors.New("worker unavailable")
	h.workloads.state = WorkerState{Failed: true, Message: "worker unavailable"}
	disabled, err := engine.NewRegistry(engine.Registration{
		Engine: pcsm.New(), Runner: engine.RunnerConfig{Image: "pcsm", ImagePullPolicy: "IfNotPresent"},
	})
	if err != nil {
		t.Fatal(err)
	}
	restarted := NewService(disabled, h.store, h.workloads, h.everest, h.secrets)
	restarted.now = func() time.Time { t.Fatal("completed history used the live clock"); return time.Time{} }
	view, err := restarted.Get(ctx, "jwt", "mig-1")
	if err != nil || view.Phase != engine.PhaseCompleted || view.Message != saved.Completion.Message ||
		view.Error != saved.Completion.Error || !reflect.DeepEqual(view.Progress, saved.Completion.Progress) ||
		view.ObservedAt == nil || !view.ObservedAt.Equal(saved.Completion.CompletedAt) ||
		view.CompletedAt == nil || !view.CompletedAt.Equal(saved.Completion.CompletedAt) ||
		!reflect.DeepEqual(view.AllowedActions, []Action{ActionDelete}) {
		t.Fatalf("restarted view = %+v, %v", view, err)
	}
	restarted.storeObservation("mig-1", observation{status: engine.Status{Phase: engine.PhaseFailed}})
	list, err := restarted.List(ctx, "jwt")
	if err != nil || len(list) != 1 || !reflect.DeepEqual(list[0], view) {
		t.Fatalf("stale cache overrode completion: %+v, %v", list, err)
	}
	restarted.Reconcile(ctx)
	if _, err := restarted.Act(ctx, "jwt", "mig-1", ActionResume); KindOf(err) != KindConflict {
		t.Fatalf("completed action = %v", err)
	}
	if h.controller.statusCalls != statusCalls || h.workloads.syncCalls != syncCalls {
		t.Fatal("completed history contacted its worker")
	}
	*view.Progress.LastReplicatedAt = view.ObservedAt.Add(time.Hour)
	again, err := restarted.Get(ctx, "jwt", "mig-1")
	if err != nil || !reflect.DeepEqual(again.Progress, saved.Completion.Progress) {
		t.Fatalf("view mutation changed history: %+v, %v", again, err)
	}
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); KindOf(err) != KindConflict {
		t.Fatalf("completed record must still reserve destination: %v", err)
	}
	h.everest.denied["shop/orders"] = everest.ErrForbidden
	if _, err := restarted.Get(ctx, "jwt", "mig-1"); KindOf(err) != KindNotFound {
		t.Fatalf("history bypassed access check: %v", err)
	}
	if list, err := restarted.List(ctx, "jwt"); err != nil || len(list) != 0 {
		t.Fatalf("inaccessible history listed: %+v, %v", list, err)
	}
}

func TestGetCapturesCompletionAndSkipsLaterWorkerCalls(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	h.controller.status = completedObservation().status
	first, err := h.service.Get(ctx, "jwt", "mig-1")
	if err != nil {
		t.Fatal(err)
	}
	record, _ := h.store.Get(ctx, "mig-1")
	if record.Completion == nil {
		t.Fatal("Get did not persist completion")
	}
	h.controller.err = errors.New("worker disappeared")
	again, err := h.service.Get(ctx, "jwt", "mig-1")
	if err != nil || !reflect.DeepEqual(again, first) || h.controller.statusCalls != 1 || h.workloads.syncCalls != 1 {
		t.Fatalf("history still depends on worker: %+v, %v", again, err)
	}
}

func TestCompletionSaveFailureNeverCachesFinalHistory(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	h.controller.status = completedObservation().status
	h.service.store = updateInterceptStore{Store: h.store, update: func(context.Context, Record) (Record, error) {
		return Record{}, errors.New("storage unavailable")
	}}
	if _, err := h.service.Get(ctx, "jwt", "mig-1"); KindOf(err) != KindUnavailable {
		t.Fatalf("save failure = %v", err)
	}
	h.service.Reconcile(ctx)
	list, err := h.service.List(ctx, "jwt")
	if err != nil || len(list) != 1 || list[0].Phase == engine.PhaseCompleted {
		t.Fatalf("uncommitted completion presented as history: %+v, %v", list, err)
	}
	record, _ := h.store.Get(ctx, "mig-1")
	if record.Completion != nil {
		t.Fatal("failed write changed persisted record")
	}
	h.service.store = h.store
	view, err := h.service.Get(ctx, "jwt", "mig-1")
	if err != nil || view.Phase != engine.PhaseCompleted {
		t.Fatalf("completion was not retried: %+v, %v", view, err)
	}
}

func TestAcceptedCutoverDoesNotFailOrReplayOnCompletionSaveFailure(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	calls := 0
	h.engine.controller = statusInterceptController{Controller: h.controller, status: func(context.Context) (engine.Status, error) {
		calls++
		if calls == 1 {
			return engine.Status{Phase: engine.PhaseReplicating, Progress: engine.Progress{ReadyForCutover: true}}, nil
		}
		return completedObservation().status, nil
	}}
	h.service.store = updateInterceptStore{Store: h.store, update: func(ctx context.Context, record Record) (Record, error) {
		if record.Completion != nil {
			return Record{}, errors.New("storage unavailable")
		}
		return h.store.Update(ctx, record)
	}}
	view, err := h.service.Act(ctx, "jwt", "mig-1", ActionCutover)
	if err != nil || view.Phase != engine.PhaseUnknown || !strings.Contains(view.Message, "cutover request was accepted") ||
		!reflect.DeepEqual(h.controller.actions, []string{"cutover"}) {
		t.Fatalf("accepted command misreported: %+v, %v, actions %v", view, err, h.controller.actions)
	}
	record, _ := h.store.Get(ctx, "mig-1")
	if record.CutoverRequestedAt == nil || record.Completion != nil {
		t.Fatalf("accepted cutover timestamp/result = %+v", record)
	}
	h.service.store = h.store
	view, err = h.service.Get(ctx, "jwt", "mig-1")
	if err != nil || view.Phase != engine.PhaseCompleted || len(h.controller.actions) != 1 {
		t.Fatalf("read retry replayed command: %+v, %v", view, err)
	}
}

func TestNoncompletedMigrationsKeepLiveStatus(t *testing.T) {
	for _, phase := range []engine.Phase{engine.PhaseStarting, engine.PhaseFullLoad, engine.PhaseCatchingUp,
		engine.PhaseReplicating, engine.PhasePaused, engine.PhaseFinalizing, engine.PhaseFailed, engine.PhaseUnknown} {
		t.Run(string(phase), func(t *testing.T) {
			h := newHarness(t)
			ctx := context.Background()
			if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
				t.Fatal(err)
			}
			h.controller.status = engine.Status{Phase: phase, Message: "live status"}
			before, _ := h.store.Get(ctx, "mig-1")
			view, err := h.service.Get(ctx, "jwt", "mig-1")
			after, _ := h.store.Get(ctx, "mig-1")
			if err != nil || view.Phase != phase || view.Message != "live status" ||
				view.CompletedAt != nil ||
				after.Completion != nil || after.ResourceVersion != before.ResourceVersion {
				t.Fatalf("active behavior changed: %+v, %+v, %v", view, after, err)
			}
		})
	}
}

func TestInvalidCompletionStaysVisibleWithoutWorkerAccess(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	record, _ := h.store.Get(ctx, "mig-1")
	record.Completion = &Completion{Phase: engine.PhaseCompleted}
	if _, err := h.store.Update(ctx, record); err != nil {
		t.Fatal(err)
	}
	view, err := h.service.Get(ctx, "jwt", "mig-1")
	if err != nil || view.Phase != engine.PhaseUnknown || view.Error == "" || view.CompletedAt != nil {
		t.Fatalf("invalid snapshot trusted: %+v, %v", view, err)
	}
	list, err := h.service.List(ctx, "jwt")
	if err != nil || len(list) != 1 || list[0].Phase != engine.PhaseUnknown {
		t.Fatalf("invalid result hidden: %+v, %v", list, err)
	}
	h.service.Reconcile(ctx)
	if h.controller.statusCalls != 0 || h.workloads.syncCalls != 0 {
		t.Fatal("invalid snapshot triggered live worker operations")
	}
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); KindOf(err) != KindConflict {
		t.Fatalf("invalid result released destination: %v", err)
	}
}

func TestCompletedRecordDeletionStillCleansRunningWorker(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.engine.teardown = &teardownController{fakeController: h.controller}
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	h.service.Reconcile(ctx)
	h.controller.status = completedObservation().status
	if _, err := h.service.Get(ctx, "jwt", "mig-1"); err != nil {
		t.Fatal(err)
	}
	if err := h.service.Delete(ctx, "jwt", "mig-1", false); err != nil || h.engine.teardown.calls != 1 {
		t.Fatalf("existing deletion policy changed: %d calls, %v", h.engine.teardown.calls, err)
	}
}

func TestConcurrentRefreshCapturesOnceAndAllowsCanceledWaiter(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.service.Create(ctx, "jwt", externalRequest()); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	h.engine.controller = statusInterceptController{Controller: h.controller, status: func(context.Context) (engine.Status, error) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-release
		return completedObservation().status, nil
	}}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); h.service.Reconcile(ctx) }()
	<-entered
	waiting, cancel := context.WithCancel(ctx)
	getDone := make(chan error, 1)
	go func() { _, err := h.service.Get(waiting, "jwt", "mig-1"); getDone <- err }()
	cancel()
	if err := <-getDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting request could not be canceled: %v", err)
	}
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); h.service.Reconcile(ctx) }()
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("completed worker was observed %d times", calls.Load())
	}
	view, err := h.service.Get(ctx, "jwt", "mig-1")
	if err != nil || view.Phase != engine.PhaseCompleted {
		t.Fatalf("concurrent refresh lost result: %+v, %v", view, err)
	}
}

type blockingApplyWorkloads struct {
	*fakeWorkloads
	entered chan struct{}
	release chan struct{}
}

func (w blockingApplyWorkloads) Apply(ctx context.Context, record Record, spec engine.WorkerSpec) error {
	close(w.entered)
	<-w.release
	return w.fakeWorkloads.Apply(ctx, record, spec)
}

func TestGetCannotObservePartiallyProvisionedMigration(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	h.service.workloads = blockingApplyWorkloads{h.workloads, entered, release}
	created := make(chan error, 1)
	go func() { _, err := h.service.Create(ctx, "jwt", externalRequest()); created <- err }()
	<-entered
	waiting, cancel := context.WithCancel(ctx)
	read := make(chan error, 1)
	go func() { _, err := h.service.Get(waiting, "jwt", "mig-1"); read <- err }()
	cancel()
	err := <-read
	close(release)
	if createErr := <-created; createErr != nil {
		t.Fatal(createErr)
	}
	if !errors.Is(err, context.Canceled) || h.workloads.syncCalls != 0 {
		t.Fatalf("partially provisioned worker observed: %v, %d Sync calls", err, h.workloads.syncCalls)
	}
	if _, err := h.service.Get(ctx, "jwt", "mig-1"); err != nil {
		t.Fatalf("read after provisioning failed: %v", err)
	}
}
