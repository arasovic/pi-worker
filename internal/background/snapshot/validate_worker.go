package snapshot

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

// workerProblems collects the rules one worker breaks, each named after it.
type workerProblems struct {
	id   int
	list []string
}

func (p *workerProblems) add(format string, args ...any) {
	p.list = append(p.list, fmt.Sprintf("worker[%d]: ", p.id)+fmt.Sprintf(format, args...))
}

// validateWorker reports the rules one worker breaks on its own.
func validateWorker(w Worker, accepted, updated time.Time) []string {
	p := &workerProblems{id: w.WorkerID}
	p.checkTimes(w, accepted, updated)
	p.checkExecutionTimeout(w.ExecutionTimeout)
	p.checkTask(w.Task)
	p.checkWritePaths(w.Task)
	p.checkData(w.Task.Data)
	if w.Process != nil && (w.Process.PID <= 0 || w.Process.CreateTime <= 0) {
		p.add("process pid and createTime must be positive")
	}
	p.checkActivity(w)
	p.checkState(w)
	return p.list
}

func (p *workerProblems) checkTimes(w Worker, accepted, updated time.Time) {
	if !w.AcceptedAt.Equal(accepted) {
		p.add("acceptedAt must equal snapshot acceptedAt")
	}
	if w.AcceptedAt.Location() != time.UTC {
		p.add("acceptedAt must be in UTC")
	}
	if !w.QueueDeadline.Equal(accepted.Add(run.QueueBudget)) {
		p.add("queueDeadline must be acceptedAt + 15m")
	}
	if w.QueueDeadline.Location() != time.UTC {
		p.add("queueDeadline must be in UTC")
	}
	if w.StartedAt != nil && w.StartedAt.Location() != time.UTC {
		p.add("startedAt must be in UTC")
	}
	if w.FinishedAt != nil && w.FinishedAt.Location() != time.UTC {
		p.add("finishedAt must be in UTC")
	}
	if w.StartedAt != nil && w.StartedAt.Before(w.AcceptedAt) {
		p.add("startedAt must be >= acceptedAt")
	}
	if w.FinishedAt == nil {
		return
	}
	earliest := w.AcceptedAt
	if w.StartedAt != nil {
		earliest = *w.StartedAt
	}
	if w.FinishedAt.Before(earliest) {
		p.add("finishedAt must be >= acceptedAt")
	}
	if w.FinishedAt.After(updated) {
		p.add("finishedAt must be <= updatedAt")
	}
}

func (p *workerProblems) checkExecutionTimeout(value string) {
	if value == "" {
		p.add("executionTimeout must not be empty")
		return
	}
	switch timeout, err := time.ParseDuration(value); {
	case err != nil:
		p.add("executionTimeout does not parse: %v", err)
	case timeout <= 0:
		p.add("executionTimeout must be positive")
	}
}

// checkTask checks the model, thinking level and prompt of a task.
func (p *workerProblems) checkTask(task run.TaskProjection) {
	if task.Model == "" {
		p.add("model must not be empty")
	} else if _, _, ok := pi.SplitModelSelector(task.Model); !ok {
		p.add("model must be provider/id with non-empty halves")
	}
	if task.ThinkingLevel != "" {
		if _, ok := pi.ParseThinkingLevel(task.ThinkingLevel); !ok {
			p.add("thinkingLevel is not a valid Pi thinking level")
		}
	}
	if !utf8.ValidString(task.Prompt) {
		p.add("prompt is not valid UTF-8")
	}
	if len(task.Prompt) > run.PromptCap {
		p.add("prompt exceeds %d bytes (%d)", run.PromptCap, len(task.Prompt))
	}
	if task.PromptTruncated && len(task.Prompt) > run.PromptCap {
		p.add("truncated prompt still exceeds limit")
	}
}

func (p *workerProblems) checkWritePaths(task run.TaskProjection) {
	if !task.WritesDeclared {
		if len(task.Writes) > 0 {
			p.add("writes must be empty when writesDeclared=false")
		}
		return
	}
	seen := make(map[string]bool, len(task.Writes))
	for _, path := range task.Writes {
		if strings.TrimSpace(path) == "" {
			p.add("write path must not be empty")
			continue
		}
		clean := filepath.Clean(path)
		if clean == "." {
			p.add("write path must not resolve to .")
		}
		if clean != path {
			p.add("write path must be clean")
		}
		if filepath.IsAbs(path) {
			p.add("write path must be relative")
		}
		if slices.Contains(strings.Split(path, "/"), "..") {
			p.add("write path must not contain .. segment")
		}
		if seen[path] {
			p.add("duplicate write path %q", path)
		}
		seen[path] = true
	}
}

func (p *workerProblems) checkData(files []pi.DataFile) {
	seen := make(map[string]bool, len(files))
	for _, file := range files {
		if file.Path == "" {
			p.add("data file path must not be empty")
		}
		if file.Bytes < 0 {
			p.add("data file byteCount must be >= 0")
		}
		if len(file.SHA256) != 64 {
			p.add("data file sha256 must be exactly 64 hex characters")
		} else if strings.Trim(file.SHA256, "0123456789abcdef") != "" {
			p.add("data file sha256 must be lowercase hex")
		}
		if seen[file.Path] {
			p.add("duplicate data path %q", file.Path)
		}
		seen[file.Path] = true
	}
}

// checkActivity allows a report only on a started worker. It is not ordered
// against the other timestamps, which come from another process's clock.
func (p *workerProblems) checkActivity(w Worker) {
	if w.Activity == nil {
		return
	}
	if w.StartedAt == nil {
		p.add("activity requires startedAt")
	}
	if w.Activity.LastEventAt.IsZero() {
		p.add("activity lastEventAt must not be zero")
	} else if w.Activity.LastEventAt.Location() != time.UTC {
		p.add("activity lastEventAt must be in UTC")
	}
	if w.Activity.ToolCalls < 0 {
		p.add("activity toolCalls must be >= 0")
	}
}

func (p *workerProblems) checkState(w Worker) {
	switch {
	case w.State == WorkerQueued:
		if w.StartedAt != nil || w.FinishedAt != nil || w.Process != nil || w.Result != nil {
			p.add("queued worker must not have startedAt, finishedAt, process, or result")
		}
	case w.State == WorkerRunning:
		if w.StartedAt == nil {
			p.add("running requires startedAt")
		}
		if w.Process == nil {
			p.add("running requires process")
		}
		if w.FinishedAt != nil {
			p.add("running must not have finishedAt")
		}
		if w.Result != nil {
			p.add("running must not have result")
		}
	case !w.State.Terminal():
		p.add("unknown worker state %q", w.State)
	default:
		if w.FinishedAt == nil {
			p.add("terminal worker requires finishedAt")
		}
		if w.Result != nil && string(w.Result.Status) != string(w.State) {
			p.add("result.status must equal worker state")
		}
	}
}
