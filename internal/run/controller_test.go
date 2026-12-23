package run

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
)

func TestWorkersRunTogetherAndKeepTaskOrder(t *testing.T) {
	started, finished := make(chan struct{}, 3), make(chan int, 3)
	release := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	worker := workerFunc(func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
		started <- struct{}{}
		<-release[req.WorkerID-1]
		finished <- req.WorkerID
		return completed(req)
	})
	done := start(context.Background(), New(worker, admitted(t, 3)), validRequest("a", "b", "c"))

	for range 3 {
		receive(t, started)
	}
	for i := 2; i >= 0; i-- {
		close(release[i])
		if got := receive(t, finished); got != i+1 {
			t.Fatalf("worker %d finished, want %d", got, i+1)
		}
	}

	got := receive(t, done)
	if got.err != nil || got.result.Status != contracts.RunCompleted {
		t.Fatalf("status = %q, %v, want completed", got.result.Status, got.err)
	}
	for i, want := range []string{"done:a", "done:b", "done:c"} {
		if got := got.result.Workers[i].Explanation; got != want {
			t.Errorf("worker %d = %q, want %q", i+1, got, want)
		}
	}
}

func TestEachWorkerGetsItsTaskAndEachResultItsTimeline(t *testing.T) {
	requests := make([]pi.WorkerRequest, 3)
	deadlines := make([]bool, 3)
	worker := workerFunc(func(ctx context.Context, req pi.WorkerRequest) pi.WorkerResult {
		requests[req.WorkerID-1] = req
		_, deadlines[req.WorkerID-1] = ctx.Deadline()
		return completed(req)
	})
	sink := pi.NewDebugSink(io.Discard)
	req := Request{Workspace: "/workspace", Debug: sink, OnProcessStart: func(int, int) {}, OnActivity: func(int, pi.Activity) {}, Tasks: []Task{
		{Prompt: "a", Model: "acme/m-1", ThinkingLevel: pi.ThinkingOff},
		{Prompt: "b", Model: "acme/m-2", ThinkingLevel: pi.ThinkingMax},
		{Prompt: "c", Model: "acme/m-3"},
	}}
	accepted := admitted(t, 3)

	result, err := New(worker, accepted).Run(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}

	for i, task := range req.Tasks {
		got := requests[i]
		if got.Model != task.Model || got.ThinkingLevel != task.ThinkingLevel || got.Prompt != task.Prompt ||
			got.Workspace != req.Workspace || got.Debug != sink || got.OnProcessStart == nil || got.OnActivity == nil || !deadlines[i] {
			t.Errorf("request %d = %+v, deadline %v, want task %+v", i+1, got, deadlines[i], task)
		}
		w := result.Workers[i]
		if w.AcceptedAt == nil || w.StartedAt == nil || w.FinishedAt == nil {
			t.Fatalf("result %d lacks a time: %+v", i+1, w)
		}
		if !w.AcceptedAt.Equal(accepted.AcceptedAt) || w.StartedAt.Before(*w.AcceptedAt) || w.FinishedAt.Before(*w.StartedAt) {
			t.Errorf("result %d times = %v, %v, %v, want them in order from %v", i+1, w.AcceptedAt, w.StartedAt, w.FinishedAt, accepted.AcceptedAt)
		}
		if w.AcceptedAt.Location() != time.UTC || w.StartedAt.Location() != time.UTC || w.FinishedAt.Location() != time.UTC {
			t.Errorf("result %d times are not UTC", i+1)
		}
		if w.ExecutionTimeout != "1h0m0s" {
			t.Errorf("result %d executionTimeout = %q, want 1h0m0s", i+1, w.ExecutionTimeout)
		}
	}
}

func TestCancelledRunWaitsForEveryWorker(t *testing.T) {
	started, stopping := make(chan struct{}, 3), make(chan struct{}, 3)
	stopped := make(chan struct{})
	worker := workerFunc(func(ctx context.Context, req pi.WorkerRequest) pi.WorkerResult {
		started <- struct{}{}
		<-ctx.Done()
		stopping <- struct{}{}
		<-stopped
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusCancelled}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := start(ctx, New(worker, admitted(t, 3)), validRequest("a", "b", "c"))
	for range 3 {
		receive(t, started)
	}

	cancel()
	for range 3 {
		receive(t, stopping)
	}
	select {
	case <-done:
		t.Fatal("Run returned while every worker was still stopping")
	case <-time.After(50 * time.Millisecond):
	}
	close(stopped)

	if got := receive(t, done); got.err != nil || got.result.Status != contracts.RunCancelled {
		t.Errorf("status = %q, %v, want cancelled", got.result.Status, got.err)
	}
}

func TestAggregateStatus(t *testing.T) {
	live := context.Background()
	expired, cancel := context.WithDeadline(live, time.Unix(0, 0))
	defer cancel()
	cancelled, stop := context.WithCancel(live)
	stop()
	const ok, failed, late = pi.StatusCompleted, pi.StatusFailed, pi.StatusTimedOut

	for _, test := range []struct {
		name    string
		ctx     context.Context
		workers []pi.Status
		want    contracts.RunStatus
	}{
		{"all completed", live, []pi.Status{ok, ok, ok}, contracts.RunCompleted},
		{"one completed", live, []pi.Status{ok, failed}, contracts.RunPartial},
		{"none completed", live, []pi.Status{failed, pi.StatusUnavailable, pi.StatusError}, contracts.RunFailed},
		{"all timed out", live, []pi.Status{late, late}, contracts.RunTimedOut},
		{"some timed out", live, []pi.Status{late, failed}, contracts.RunFailed},
		{"expired run outranks its workers", expired, []pi.Status{ok, ok}, contracts.RunTimedOut},
		{"cancelled run outranks its workers", cancelled, []pi.Status{ok, ok}, contracts.RunCancelled},
	} {
		workers := make([]pi.WorkerResult, len(test.workers))
		for i, status := range test.workers {
			workers[i].Status = status
		}
		if got := aggregateStatus(test.ctx, workers); got != test.want {
			t.Errorf("%s: status = %q, want %q", test.name, got, test.want)
		}
	}
}
