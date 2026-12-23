package snapshot

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// problems collects every rule a snapshot breaks, in rule order.
type problems []string

func (p *problems) add(format string, args ...any) {
	*p = append(*p, fmt.Sprintf(format, args...))
}

// Validate reports every way s is inconsistent. It does not change s.
func (s Snapshot) Validate() error {
	var p problems
	s.checkVersionAndTimes(&p)
	s.checkWorktree(&p)
	s.checkRunFields(&p)
	s.checkWorkerList(&p)
	s.checkLifecycle(&p)
	for _, w := range s.Workers {
		p = append(p, validateWorker(w, s.AcceptedAt, s.UpdatedAt)...)
	}
	s.checkWrites(&p)
	if len(p) == 0 {
		return nil
	}
	return errors.New(strings.Join(p, "; "))
}

func (s Snapshot) checkVersionAndTimes(p *problems) {
	if s.SchemaVersion != SchemaVersion {
		p.add("schemaVersion must be 1")
	}
	if s.AcceptedAt.IsZero() {
		p.add("acceptedAt must not be zero")
	} else {
		if s.AcceptedAt.Location() != time.UTC {
			p.add("acceptedAt must be in UTC")
		}
		if err := runlog.ValidateRunID(s.RunID, s.AcceptedAt); err != nil {
			p.add("runId: %v", err)
		}
	}
	if s.UpdatedAt.IsZero() {
		p.add("updatedAt must not be zero")
	}
	if s.UpdatedAt.Location() != time.UTC {
		p.add("updatedAt must be in UTC")
	}
	if s.UpdatedAt.Before(s.AcceptedAt) {
		p.add("updatedAt must be >= acceptedAt")
	}
}

func (s Snapshot) checkWorktree(p *problems) {
	wt := s.Worktree
	if wt == nil {
		return
	}
	if !worktree.ValidName(wt.Name) {
		p.add("worktree name is invalid")
	}
	if wt.Branch != worktree.BranchFor(wt.Name) {
		p.add("worktree branch must be run/<name>")
	}
	if wt.Path == "" {
		p.add("worktree path must not be empty")
	}
	if wt.Head == "" {
		p.add("worktree head must not be empty")
	}
}

func (s Snapshot) checkRunFields(p *problems) {
	switch s.State {
	case RunAccepted, RunRunning, RunCompleted, RunPartial, RunFailed, RunTimedOut, RunCancelled:
	default:
		p.add("state is not a defined run state")
	}
	if s.Workspace == "" {
		p.add("workspace must not be empty")
	}
	if s.Supervisor.PID <= 0 || s.Supervisor.CreateTime <= 0 {
		p.add("supervisor pid and createTime must be positive")
	}
}

func (s Snapshot) checkWorkerList(p *problems) {
	if len(s.Workers) == 0 {
		p.add("at least one worker required")
	}
	if len(s.Workers) > run.MaxTasks {
		p.add("too many workers: at most %d allowed, got %d", run.MaxTasks, len(s.Workers))
	}
	for i, w := range s.Workers {
		if w.WorkerID != i+1 {
			p.add("worker[%d] id=%d, want %d", i, w.WorkerID, i+1)
		}
	}
}

// checkLifecycle checks what each run state allows. A state that is neither
// accepted nor running is held to the terminal rules.
func (s Snapshot) checkLifecycle(p *problems) {
	switch s.State {
	case RunAccepted:
		s.checkNotEnded(p)
		s.checkNothingStarted(p)
	case RunRunning:
		s.checkNotEnded(p)
		if !slices.ContainsFunc(s.Workers, func(w Worker) bool {
			return w.State == WorkerRunning || w.State.Terminal()
		}) {
			p.add("running: at least one worker must be running or terminal")
		}
	default:
		s.checkEnded(p)
	}
}

func (s Snapshot) checkNotEnded(p *problems) {
	if s.Terminal {
		p.add("%s: terminal must be false", s.State)
	}
	if s.Status != nil {
		p.add("%s: status must be nil", s.State)
	}
	if s.Outcome != nil {
		p.add("%s: outcome must be nil", s.State)
	}
	if s.Result != nil {
		p.add("%s: result must be nil", s.State)
	}
	if s.Error != "" {
		p.add("%s: error must be empty", s.State)
	}
}

func (s Snapshot) checkNothingStarted(p *problems) {
	for _, w := range s.Workers {
		if w.State != WorkerQueued {
			p.add("worker[%d]: must be queued in accepted", w.WorkerID)
		}
	}
	for _, w := range s.Workers {
		if w.StartedAt != nil {
			p.add("worker[%d]: startedAt must be nil in accepted", w.WorkerID)
		}
		if w.FinishedAt != nil {
			p.add("worker[%d]: finishedAt must be nil in accepted", w.WorkerID)
		}
		if w.Process != nil {
			p.add("worker[%d]: process must be nil in accepted", w.WorkerID)
		}
		if w.Result != nil {
			p.add("worker[%d]: result must be nil in accepted", w.WorkerID)
		}
	}
}

func (s Snapshot) checkEnded(p *problems) {
	if !s.Terminal {
		p.add("%s: terminal must be true", s.State)
	}
	if s.Status == nil {
		p.add("%s: status must not be nil", s.State)
	} else if *s.Status != contracts.RunStatus(s.State) {
		p.add("%s: status must equal state", s.State)
	}
	if s.Outcome == nil || !definedOutcome(*s.Outcome) {
		p.add("%s: outcome must be a defined non-usage value", s.State)
	}
	if s.Result != nil {
		if string(s.Result.Status) != string(s.State) {
			p.add("result.status mismatch with snapshot state")
		}
		if s.Outcome != nil && s.Result.Outcome != *s.Outcome {
			p.add("result.outcome mismatch with snapshot outcome")
		}
	}
	for _, w := range s.Workers {
		if !w.State.Terminal() {
			p.add("worker[%d]: must be terminal", w.WorkerID)
		}
	}
}

// definedOutcome reports whether o is an outcome a run can end with.
func definedOutcome(o contracts.Outcome) bool {
	switch o {
	case contracts.OutcomeWorkersUnavailable, contracts.OutcomeUndeclaredWrites,
		contracts.OutcomeTaskFailed, contracts.OutcomePartial,
		contracts.OutcomeVerificationFailed, contracts.OutcomeTimeout,
		contracts.OutcomeCancelled, contracts.OutcomeInternalError,
		contracts.OutcomeCompleted:
		return true
	}
	return false
}

// checkWrites checks the declarations of all workers together: a limit on the
// total, all-or-none declaration and no overlap between workers. The CLI
// enforces the same rules before a run exists.
func (s Snapshot) checkWrites(p *problems) {
	declared := 0
	for _, w := range s.Workers {
		declared += len(w.Task.Writes)
	}
	overLimit := declared > run.MaxDeclaredWritePaths
	if overLimit {
		p.add("write declarations total %d paths; at most %d allowed", declared, run.MaxDeclaredWritePaths)
	}
	if len(s.Workers) < 2 {
		return
	}
	s.checkAllDeclare(p)
	// The overlap search is quadratic, so a hand-edited snapshot over the
	// limit is not searched.
	if !overLimit {
		s.checkOverlaps(p)
	}
}

func (s Snapshot) checkAllDeclare(p *problems) {
	if !slices.ContainsFunc(s.Workers, func(w Worker) bool { return w.Task.WritesDeclared }) {
		return
	}
	for _, w := range s.Workers {
		if !w.Task.WritesDeclared {
			p.add("worker[%d]: declared no writes while another worker declared: the declaration is all-or-none", w.WorkerID)
		}
	}
}

// maxOverlapProblems keeps the error text bounded however many pairs overlap.
const maxOverlapProblems = 10

func (s Snapshot) checkOverlaps(p *problems) {
	paths := make(map[int][]string)
	for _, w := range s.Workers {
		paths[w.WorkerID] = w.Task.Writes
	}
	ids := slices.Sorted(maps.Keys(paths))
	found := 0
	for i, first := range ids {
		for _, second := range ids[i+1:] {
			for _, pair := range overlappingPairs(paths[first], paths[second]) {
				if found == maxOverlapProblems {
					p.add("... and more overlaps")
					return
				}
				p.add("worker[%d]/worker[%d]: paths %q and %q overlap", first, second, pair[0], pair[1])
				found++
			}
		}
	}
}

func overlappingPairs(first, second []string) [][2]string {
	var pairs [][2]string
	for _, a := range first {
		for _, b := range second {
			if run.PathsOverlap(filepath.Clean(a), filepath.Clean(b)) {
				pairs = append(pairs, [2]string{a, b})
			}
		}
	}
	return pairs
}
