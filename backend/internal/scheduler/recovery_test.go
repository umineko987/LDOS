package scheduler

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"ldos/backend/internal/store"
)

func TestStartupRecoversIncompleteTask(t *testing.T) {
	s, db := setup(t, runnerFunc(func(context.Context, string, RunRequest) (RunResult, error) {
		code := 0
		return RunResult{ExitCode: &code}, nil
	}), nil, nil)
	createTask(t, db, "task", "danbooru", "direct", 3, map[string]any{})
	ctx := context.Background()
	if _, err := db.ClaimTask(ctx, "task"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BeginAttempt(ctx, "task"); err != nil {
		t.Fatal(err)
	}
	startScheduler(t, s)
	row := waitTask(t, db, "task", succeeded)
	if row["attempt_count"] != int64(2) {
		t.Fatal(row)
	}
}

// Inject cancellation after the scheduler has read the final-state snapshot.
type cancellingStore struct {
	*store.Store
	cancelled atomic.Bool
}

func (s *cancellingStore) CompleteTask(ctx context.Context, id, status string, opts store.CompleteTaskOptions) (map[string]any, error) {
	if status == "succeeded" && s.cancelled.CompareAndSwap(false, true) {
		if _, err := s.Store.RequestCancel(ctx, id); err != nil {
			return nil, err
		}
	}
	return s.Store.CompleteTask(ctx, id, status, opts)
}

func TestCancelBetweenSnapshotAndCompletionWins(t *testing.T) {
	s, db := setup(t, runnerFunc(func(context.Context, string, RunRequest) (RunResult, error) {
		code := 0
		return RunResult{ExitCode: &code}, nil
	}), nil, nil)
	s.db = &cancellingStore{Store: db}
	createTask(t, db, "task", "danbooru", "direct", 1, map[string]any{})
	startScheduler(t, s)
	row := waitTask(t, db, "task", func(r map[string]any) bool { return r["status"] == "cancelled" })
	if row["last_error_class"] != "cancelled" || row["cancel_requested"] != true {
		t.Fatal(row)
	}
}

func TestSchedulerCanRestartAfterStop(t *testing.T) {
	s, db := setup(t, runnerFunc(func(context.Context, string, RunRequest) (RunResult, error) {
		code := 0
		return RunResult{ExitCode: &code}, nil
	}), nil, nil)
	startScheduler(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	createTask(t, db, "task", "danbooru", "direct", 1, map[string]any{})
	startScheduler(t, s)
	waitTask(t, db, "task", succeeded)
}
