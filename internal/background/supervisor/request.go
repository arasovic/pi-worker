// Package supervisor runs one background run in a process of its own. Start is
// the side of the command that asks for the run, and Serve is the child that
// owns it.
//
// Start sends one Request. The child stores the run, takes its admission
// tickets and answers. From an accepting answer on, the run belongs to the
// child, which drives it to a terminal snapshot whether or not anyone listens.
package supervisor

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// requestLimit bounds an encoded Request, and with it the prompts and --data
// files of a run. No later step may refuse their size, because other tasks of
// the run can already be going by then.
const requestLimit = 64 << 20

// ErrRequestTooLarge reports a run whose prompts and --data files encode to more
// than requestLimit.
var ErrRequestTooLarge = errors.New("start request too large")

// ErrNotUTF8 reports a path or an argument that the JSON of a run cannot carry.
var ErrNotUTF8 = errors.New("not valid UTF-8")

// Request is one run as handed to a supervisor. It carries everything the
// supervisor needs, so it derives nothing from the process that started it.
type Request struct {
	RunID            string
	AcceptedAt       time.Time // UTC, the time RunID is named after
	Workspace        string
	Tasks            []run.Task
	Verify           []string
	ExecutionTimeout time.Duration // per worker
	BackgroundRoot   string
	AdmissionRoot    string
	MaxModelWorkers  int
	Worktree         *worktree.Prepared
	PiExecutable     string
	Debug            bool
	NoTranscript     bool // the zero value keeps each worker's transcript
}

// validateRequest applies to both directions of the wire.
func validateRequest(req Request) error {
	if req.AcceptedAt.IsZero() {
		return fmt.Errorf("acceptedAt is required")
	}
	if req.AcceptedAt.Location() != time.UTC {
		return fmt.Errorf("acceptedAt must be in UTC, got %s", req.AcceptedAt.Location())
	}
	if err := runlog.ValidateRunID(req.RunID, req.AcceptedAt); err != nil {
		return err
	}
	if req.Workspace == "" {
		return fmt.Errorf("workspace is required")
	}
	if req.BackgroundRoot == "" {
		return fmt.Errorf("backgroundRoot is required")
	}
	if req.AdmissionRoot == "" {
		return fmt.Errorf("admissionRoot is required")
	}
	if req.PiExecutable == "" {
		return fmt.Errorf("piExecutable is required")
	}
	if req.ExecutionTimeout <= 0 {
		return fmt.Errorf("executionTimeout must be positive, got %s", req.ExecutionTimeout)
	}
	if req.MaxModelWorkers <= 0 {
		return fmt.Errorf("maxModelWorkers must be positive, got %d", req.MaxModelWorkers)
	}
	if err := validateTasks(req.Tasks); err != nil {
		return err
	}
	if err := validateUTF8(req); err != nil {
		return err
	}
	return validateWorktree(req.Worktree)
}

// validateUTF8 refuses what JSON would change on the way. The run would work with
// another path than the one it was given.
func validateUTF8(req Request) error {
	values := append([]string{req.Workspace, req.BackgroundRoot}, req.Verify...)
	for _, task := range req.Tasks {
		values = append(values, task.Writes.Paths...)
	}
	for _, value := range values {
		if !utf8.ValidString(value) {
			return fmt.Errorf("%w: %q", ErrNotUTF8, value)
		}
	}
	return nil
}

func validateTasks(tasks []run.Task) error {
	if len(tasks) == 0 {
		return fmt.Errorf("at least one task is required")
	}
	if len(tasks) > run.MaxTasks {
		return fmt.Errorf("at most %d tasks are supported, got %d", run.MaxTasks, len(tasks))
	}
	for i, task := range tasks {
		if err := validateTask(task); err != nil {
			return fmt.Errorf("task %d: %w", i+1, err)
		}
	}
	return run.ValidateWrites(tasks)
}

func validateTask(task run.Task) error {
	if task.Model == "" {
		return fmt.Errorf("model is required")
	}
	if _, _, ok := pi.SplitModelSelector(task.Model); !ok {
		return fmt.Errorf("model must be provider/id with non-empty halves")
	}
	if task.ThinkingLevel != "" {
		if _, ok := pi.ParseThinkingLevel(string(task.ThinkingLevel)); !ok {
			return fmt.Errorf("thinkingLevel is not a valid Pi thinking level")
		}
	}
	if !utf8.ValidString(task.Prompt) {
		return fmt.Errorf("prompt is not valid UTF-8")
	}
	if strings.TrimSpace(task.Prompt) == "" {
		return fmt.Errorf("prompt must not be blank")
	}
	if !task.Writes.Declared && len(task.Writes.Paths) > 0 {
		return fmt.Errorf("write paths require writesDeclared")
	}
	for _, file := range task.Data {
		if file.Path == "" {
			return fmt.Errorf("data path is required")
		}
	}
	return nil
}

func validateWorktree(w *worktree.Prepared) error {
	if w == nil {
		return nil
	}
	if !worktree.ValidName(w.Name) {
		return fmt.Errorf("worktree: invalid name %q", w.Name)
	}
	if want := worktree.BranchFor(w.Name); w.Branch != want {
		return fmt.Errorf("worktree: branch must be %s, got %q", want, w.Branch)
	}
	if w.Path == "" {
		return fmt.Errorf("worktree: path is required")
	}
	if w.Head == "" {
		return fmt.Errorf("worktree: head is required")
	}
	return nil
}
