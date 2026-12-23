package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/supervisor"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

// printed renders result as a finished `run` does and returns its exit code.
func printed(t *testing.T, result run.Result, format outputFormat) (int, string, string) {
	t.Helper()
	outcome, code := runOutcome(result)
	result.Outcome = outcome
	var stdout, stderr bytes.Buffer
	if failed := newTestCLI().app(nil, &stdout, &stderr).printResult(result, format); failed != 0 {
		t.Fatalf("printResult = %d", failed)
	}
	return code, stdout.String(), stderr.String()
}

// TestResultDocument pins the JSON a caller parses: every key of a full result
// and the keys that are absent from a small one.
func TestResultDocument(t *testing.T) {
	at := time.Date(2026, 8, 30, 10, 15, 0, 0, time.UTC)
	oneHour, reasoning := 5, 6
	full := run.Result{
		SchemaVersion: 1,
		Status:        contracts.RunPartial,
		Workers: []pi.WorkerResult{
			{
				Model: "acme/m-1", RequestedThinkingLevel: pi.ThinkingMax, ThinkingLevel: pi.ThinkingHigh, ThinkingFallback: true,
				Warning: "fell back", Explanation: "done", Status: pi.StatusCompleted, ContinuationAttempts: 1,
				DataFiles:  []pi.DataFile{{Path: "d.txt", Bytes: 3, SHA256: "abc"}},
				AcceptedAt: &at, StartedAt: &at, FinishedAt: &at, ExecutionTimeout: "30m0s",
				Usage: &pi.Usage{Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, CacheWrite1h: &oneHour, Reasoning: &reasoning, TotalTokens: 10,
					Cost: pi.UsageCost{Input: 0.1, Output: 0.2, CacheRead: 0.3, CacheWrite: 0.4, Total: 1}},
				CacheWarmUsage: &pi.Usage{},
				Transcript:     "/t.jsonl",
			},
			{Model: "acme/m-2", PartialExplanation: "half", Status: pi.StatusFailed, Error: "agent failed"},
		},
		Verification: &run.Verification{Argv: []string{"go", "test"}, ExitCode: 1, Output: "FAIL", Truncated: true, LogFile: "/v.log"},
		Git: &gitchange.StateChange{
			Before: gitchange.State{Head: "aaa", Branch: "main", Dirty: true, Stashes: 1, StashEntries: []string{"not shown"}},
			After:  gitchange.State{Head: "bbb"},
			Stash:  &gitchange.StashChange{Added: []string{"s1 new"}, Removed: []string{"s2 old"}},
		},
		Changes: &gitchange.Changes{TotalFiles: 1, Truncated: true, Files: []gitchange.FileChange{
			{Path: "a.go", Status: "modified", Added: 1, Deleted: 2, Directory: true, Binary: true, DirtyBefore: true, NoFinalNewline: true},
		}},
		Writes:            &gitchange.WriteCheck{Undeclared: []string{"a.go"}, UndeclaredCount: 1, Truncated: true},
		LeftoverProcesses: []run.LeftoverProcess{{PID: 7, Name: "node"}},
		Worktree:          &run.Worktree{Path: "/w", Branch: "run/w"},
	}
	code, stdout, stderr := printed(t, full, jsonOutput)
	const want = "" +
		`{"schemaVersion":1,"status":"partial","outcome":"partial","workers":[` +
		`{"model":"acme/m-1","requestedThinkingLevel":"max","thinkingLevel":"high","thinkingFallback":true,"warning":"fell back","explanation":"done",` +
		`"status":"completed","continuationAttempts":1,"data":[{"path":"d.txt","byteCount":3,"sha256":"abc"}],` +
		`"acceptedAt":"2026-08-30T10:15:00Z","startedAt":"2026-08-30T10:15:00Z","finishedAt":"2026-08-30T10:15:00Z","executionTimeout":"30m0s",` +
		`"usage":{"input":1,"output":2,"cacheRead":3,"cacheWrite":4,"cacheWrite1h":5,"reasoning":6,"totalTokens":10,` +
		`"cost":{"input":0.1,"output":0.2,"cacheRead":0.3,"cacheWrite":0.4,"total":1}},` +
		`"cacheWarmUsage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},` +
		`"transcript":"/t.jsonl"},` +
		`{"model":"acme/m-2","partialExplanation":"half","status":"failed","error":"agent failed"}],` +
		`"verification":{"argv":["go","test"],"exitCode":1,"output":"FAIL","truncated":true,"logFile":"/v.log"},` +
		`"git":{"before":{"head":"aaa","branch":"main","dirty":true,"stashes":1},"after":{"head":"bbb","dirty":false,"stashes":0},` +
		`"stash":{"added":["s1 new"],"removed":["s2 old"]}},` +
		`"changes":{"files":[{"path":"a.go","status":"modified","added":1,"deleted":2,"directory":true,"binary":true,"dirtyBefore":true,"noFinalNewline":true}],"totalFiles":1,"truncated":true},` +
		`"writes":{"undeclared":["a.go"],"undeclaredCount":1,"truncated":true},` +
		`"leftoverProcesses":[{"pid":7,"name":"node"}],"worktree":{"path":"/w","branch":"run/w"}}` + "\n"
	if code != 5 || stdout != want {
		t.Errorf("exit %d, document =\n%s\nwant exit 5 and\n%s", code, stdout, want)
	}
	if want := "pi-worker: worker 1: fell back\npi-worker: worker 2: agent failed\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}

	small := run.Result{SchemaVersion: 1, Status: contracts.RunCompleted,
		Workers: []pi.WorkerResult{{Model: "acme/m-1", Status: pi.StatusCompleted}},
		Changes: &gitchange.Changes{Omitted: "why"}, Writes: &gitchange.WriteCheck{Skipped: "why"}}
	code, stdout, stderr = printed(t, small, jsonOutput)
	const wantSmall = `{"schemaVersion":1,"status":"completed","outcome":"completed","workers":[{"model":"acme/m-1","status":"completed"}],"changes":{"omitted":"why","totalFiles":0},"writes":{"skipped":"why","undeclaredCount":0}}` + "\n"
	if code != 0 || stdout != wantSmall || stderr != "" {
		t.Errorf("exit %d, stderr %q, document =\n%s\nwant\n%s", code, stderr, stdout, wantSmall)
	}
}

func TestHumanSummary(t *testing.T) {
	files := func(count int) (changed []gitchange.FileChange) {
		for i := range count {
			changed = append(changed, gitchange.FileChange{Path: fmt.Sprintf("f%d", i+1), Added: 2, Deleted: 1})
		}
		return changed
	}
	mixed := files(7)
	mixed[0].Binary, mixed[0].Added, mixed[0].Deleted = true, 0, 0
	mixed[1].DirtyBefore, mixed[1].NoFinalNewline, mixed[6].NoFinalNewline = true, true, true
	var processes []run.LeftoverProcess
	for pid := range 12 {
		processes = append(processes, run.LeftoverProcess{PID: pid + 1, Name: "p"})
	}
	head := "8b970ca6db30a27c713aca1f1ee2974c31cfde3d"
	done := pi.WorkerResult{Status: pi.StatusCompleted, Explanation: "done"}
	for _, test := range []struct {
		name           string
		result         run.Result
		stdout, stderr string
	}{
		{
			name: "answers and clean checks",
			result: run.Result{Status: contracts.RunCompleted,
				Workers: []pi.WorkerResult{
					{Model: "acme/m-1", ThinkingLevel: pi.ThinkingHigh, Status: pi.StatusCompleted, Explanation: "one", Warning: "fell back"},
					{Status: pi.StatusCompleted, Explanation: "two", PartialExplanation: "never shown"},
				},
				Verification: &run.Verification{},
				Changes:      &gitchange.Changes{},
				Writes:       &gitchange.WriteCheck{},
				Git:          &gitchange.StateChange{Before: gitchange.State{Head: head}, After: gitchange.State{Head: head}},
			},
			stdout: "worker 1 [model=acme/m-1 thinking=high]: one\nworker 2: two\nverification: ok\nchanges: 0 files, +0/-0\nwrites: ok\noutcome=completed\n",
			stderr: "pi-worker: worker 1: fell back\n",
		},
		{
			name: "failed workers and unmeasured checks",
			result: run.Result{Status: contracts.RunFailed,
				Workers: []pi.WorkerResult{
					{Status: pi.StatusTimedOut, Error: "timed out", PartialExplanation: "half an answer"},
					{Status: pi.StatusFailed, Explanation: "gave up"},
					{Status: pi.StatusFailed},
				},
				Verification:      &run.Verification{ExitCode: 3, Output: "no newline", LogFile: "/v.log"},
				Changes:           &gitchange.Changes{Omitted: "measurement failed"},
				Writes:            &gitchange.WriteCheck{Skipped: "change manifest unavailable"},
				LeftoverProcesses: []run.LeftoverProcess{{PID: 8, Name: "node"}, {PID: 9}},
			},
			stdout: "worker 1 (incomplete): half an answer\nchanges: omitted: measurement failed\nwrites: skipped: change manifest unavailable\noutcome=task-failed\n",
			stderr: "pi-worker: worker 1: timed out\npi-worker: worker 2: gave up\npi-worker: worker 3: status \"failed\"\n" +
				"pi-worker: verification failed with exit code 3\nno newline\npi-worker: verification log: /v.log\n" +
				"pi-worker: warning: this run left processes running: node (pid 8), pid 9\n",
		},
		{
			name: "long lists are capped and counted from the true totals",
			result: run.Result{Status: contracts.RunCompleted, Workers: []pi.WorkerResult{done},
				Verification: &run.Verification{ExitCode: 1, Output: "a line\n"},
				Git: &gitchange.StateChange{
					Before: gitchange.State{Branch: "main"},
					After:  gitchange.State{Head: head},
					Stash:  &gitchange.StashChange{Removed: []string{head + " first", "bbb second", "ccc third", "ddd fourth", "eee fifth"}, Added: []string{head + " WIP on main"}},
				},
				Changes:           &gitchange.Changes{TotalFiles: 120, Truncated: true, Files: mixed},
				Writes:            &gitchange.WriteCheck{Undeclared: []string{"u1", "u2", "u3", "u4", "u5", "u6"}, UndeclaredCount: 120, Truncated: true},
				LeftoverProcesses: processes,
			},
			stdout: "worker 1: done\nchanges: 120 files, +12/-6 (1 already modified before the run) (2 without a final newline)\n" +
				"  f1  binary\n  f2  +2/-1\n  f3  +2/-1\n  f4  +2/-1\n  f5  +2/-1\n  and 115 more\noutcome=undeclared-writes\n",
			stderr: "pi-worker: verification failed with exit code 1\na line\n" +
				"pi-worker: warning: the run changed git state: HEAD (none) -> 8b970ca, branch main -> (none), stash removed: 8b970ca first; bbb second; ccc third; and 2 more, stash added: 8b970ca WIP on main\n" +
				"pi-worker: write check failed: 120 undeclared paths\n  u1\n  u2\n  u3\n  u4\n  u5\n  and 115 more\n" +
				"pi-worker: warning: this run left processes running: p (pid 1), p (pid 2), p (pid 3), p (pid 4), p (pid 5), p (pid 6), p (pid 7), p (pid 8), p (pid 9), p (pid 10) and 2 more\n",
		},
		{
			name: "one of each",
			result: run.Result{Status: contracts.RunCompleted, Workers: []pi.WorkerResult{done},
				Changes: &gitchange.Changes{TotalFiles: 1, Files: files(1)},
				Writes:  &gitchange.WriteCheck{Undeclared: []string{"u1"}, UndeclaredCount: 1},
			},
			stdout: "worker 1: done\nchanges: 1 file, +2/-1\n  f1  +2/-1\noutcome=undeclared-writes\n",
			stderr: "pi-worker: write check failed: 1 undeclared path\n  u1\n",
		},
	} {
		_, stdout, stderr := printed(t, test.result, humanOutput)
		if stdout != test.stdout || stderr != test.stderr {
			t.Errorf("%s:\nstdout = %q\nwant     %q\nstderr = %q\nwant     %q", test.name, stdout, test.stdout, stderr, test.stderr)
		}
	}
}

// TestRunOutcomePrecedence pins which failure names a run that has several.
func TestRunOutcomePrecedence(t *testing.T) {
	violation := &gitchange.WriteCheck{Undeclared: []string{"stray"}, UndeclaredCount: 1}
	failedCheck := &run.Verification{ExitCode: 3}
	workers := func(statuses ...pi.Status) (result []pi.WorkerResult) {
		for _, status := range statuses {
			result = append(result, pi.WorkerResult{Status: status})
		}
		return result
	}
	for _, test := range []struct {
		status  contracts.RunStatus
		workers []pi.WorkerResult
		writes  *gitchange.WriteCheck
		verify  *run.Verification
		code    int
		outcome contracts.Outcome
	}{
		{status: contracts.RunCompleted, writes: &gitchange.WriteCheck{}, verify: &run.Verification{}, code: 0, outcome: contracts.OutcomeCompleted},
		{status: contracts.RunCompleted, writes: &gitchange.WriteCheck{Skipped: "unknown", UndeclaredCount: 1}, code: 0, outcome: contracts.OutcomeCompleted},
		{status: contracts.RunCompleted, writes: violation, verify: failedCheck, code: 4, outcome: contracts.OutcomeUndeclaredWrites},
		{status: contracts.RunCompleted, verify: failedCheck, code: 6, outcome: contracts.OutcomeVerificationFailed},
		{status: contracts.RunTimedOut, writes: violation, verify: failedCheck, code: 7, outcome: contracts.OutcomeTimeout},
		{status: contracts.RunCancelled, writes: violation, verify: failedCheck, code: 8, outcome: contracts.OutcomeCancelled},
		{status: contracts.RunPartial, workers: workers(pi.StatusCompleted, pi.StatusError), writes: violation, code: 5, outcome: contracts.OutcomePartial},
		{status: contracts.RunFailed, workers: workers(pi.StatusFailed, pi.StatusUnavailable), writes: violation, code: 5, outcome: contracts.OutcomeTaskFailed},
		{status: contracts.RunFailed, workers: workers(pi.StatusUnavailable, pi.StatusUnavailable), verify: failedCheck, code: 3, outcome: contracts.OutcomeWorkersUnavailable},
		{status: contracts.RunFailed, workers: workers(pi.StatusUnavailable, pi.StatusError), code: 9, outcome: contracts.OutcomeInternalError},
	} {
		result := run.Result{Status: test.status, Workers: test.workers, Writes: test.writes, Verification: test.verify}
		if outcome, code := runOutcome(result); outcome != test.outcome || code != test.code {
			t.Errorf("runOutcome(%s, %v, %+v, %+v) = %s, %d, want %s, %d", test.status, test.workers, test.writes, test.verify, outcome, code, test.outcome, test.code)
		}
	}
}

func TestStartExitCode(t *testing.T) {
	for _, test := range []struct {
		err  error
		code int
	}{
		{supervisor.ErrRequestTooLarge, 2},
		{context.Canceled, 8},
		{context.DeadlineExceeded, 7},
		{errors.New("no supervisor"), 9},
	} {
		if code := startExitCode(fmt.Errorf("start: %w", test.err)); code != test.code {
			t.Errorf("startExitCode(%v) = %d, want %d", test.err, code, test.code)
		}
	}
}
