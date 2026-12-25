package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// defaultRunTimeout bounds one worker of a run given no --timeout.
const defaultRunTimeout = 30 * time.Minute

// runOptions is what the run flags say, before any file or setting is read.
type runOptions struct {
	tasks    []taskArg
	model    perTask[string]
	thinking perTask[pi.ThinkingLevel]
	writes   perTask[run.WriteDeclaration]
	data     perTask[run.DataDeclaration]

	timeout  time.Duration
	verify   []string
	worktree string

	format              outputFormat
	debug, noTranscript bool
	// background returns as soon as the run is accepted.
	background bool
}

// taskArg is one --task or --task-file.
type taskArg struct {
	value    string
	fromFile bool
}

func parseRunArgs(args []string) (runOptions, error) {
	opts := runOptions{
		model:    newPerTask[string]("--model"),
		thinking: newPerTask[pi.ThinkingLevel]("--thinking"),
		writes:   newPerTask[run.WriteDeclaration]("--writes"),
		data:     newPerTask[run.DataDeclaration]("--data"),
		timeout:  defaultRunTimeout,
	}
	s := scanArgs(args)
	for s.scan() {
		if err := opts.apply(s); err != nil {
			return opts, err
		}
	}
	return opts, opts.check()
}

// apply reads the flag the scanner is on.
func (o *runOptions) apply(s *argScanner) (err error) {
	switch s.name {
	case "--task", "--task-file", "--model", "--thinking", "--writes", "--data":
		value, err := s.value()
		if err != nil {
			return err
		}
		return o.applyPositional(s.name, value)
	case "--timeout":
		o.timeout, err = s.timeout()
	case "--verify":
		var command string
		if command, err = s.valueOnce(); err == nil {
			o.verify, err = parseVerifyCommand(command)
		}
	case "--worktree":
		if o.worktree, err = s.valueOnce(); err == nil && !worktree.ValidName(o.worktree) {
			err = invalidWorktreeNameError(o.worktree)
		}
	case "--json":
		o.format = jsonOutput
		err = s.boolean()
	case "--debug":
		o.debug = true
		err = s.boolean()
	case "--background":
		o.background = true
		err = s.boolean()
	case "--no-transcript":
		o.noTranscript = true
		err = s.boolean()
	default:
		err = s.unexpected()
	}
	return err
}

// applyPositional reads a flag that names a task or belongs to the one before it.
func (o *runOptions) applyPositional(flag, value string) error {
	// task is the index of the last task so far, negative before the first.
	task := len(o.tasks) - 1
	switch flag {
	case "--model":
		return o.setModel(task, value)
	case "--thinking":
		return o.setThinking(task, value)
	case "--writes":
		return o.writes.bindParsed(task, value, parseWritesDeclaration)
	case "--data":
		return o.data.bindParsed(task, value, parseDataDeclaration)
	default:
		o.tasks = append(o.tasks, taskArg{value: value, fromFile: flag == "--task-file"})
		return nil
	}
}

// setModel takes a --model: the run-level one before the first task, at most
// once, and else the task's own.
func (o *runOptions) setModel(task int, model string) error {
	if _, set := o.model.runLevel(); set && task < 0 {
		return repeatedFlag(o.model.flag)
	}
	return o.model.bind(task, model)
}

// setThinking is setModel for --thinking. A repeated run-level flag is reported
// before a bad level, a repeated per-task flag after it.
func (o *runOptions) setThinking(task int, value string) error {
	if _, set := o.thinking.runLevel(); set && task < 0 {
		return repeatedFlag(o.thinking.flag)
	}
	level, ok := pi.ParseThinkingLevel(value)
	if !ok {
		return fmt.Errorf("invalid thinking level %q: expected off, minimal, low, medium, high, xhigh, or max", value)
	}
	return o.thinking.bind(task, level)
}

// check validates what only the whole command line shows. The order of the
// checks is the order in which a command line with several faults reports them.
func (o runOptions) check() error {
	if model, set := o.model.runLevel(); set {
		if err := validateModel(model); err != nil {
			return err
		}
	}
	for i := range o.tasks {
		if model, set := o.model.of(i); set {
			if err := validateModel(model); err != nil {
				return err
			}
		}
	}
	for _, task := range o.tasks {
		if task.fromFile != o.tasks[0].fromFile {
			return fmt.Errorf("specify exactly one input source: --task or --task-file, not both")
		}
	}
	if len(o.tasks) > run.MaxTasks {
		return fmt.Errorf("at most %d tasks per run, got %d", run.MaxTasks, len(o.tasks))
	}
	for i, task := range o.tasks {
		switch {
		case strings.TrimSpace(task.value) != "":
		case task.fromFile:
			return fmt.Errorf("task file %d path is empty", i+1)
		default:
			return fmt.Errorf("task %d is empty", i+1)
		}
	}
	return nil
}

// needsRunModel reports whether some task falls back to the run-level model. A
// prompt from stdin always does.
func (o runOptions) needsRunModel() bool {
	for i := range o.tasks {
		if _, set := o.model.of(i); !set {
			return true
		}
	}
	return len(o.tasks) == 0
}

// parseWritesDeclaration splits a --writes value into paths in their shortest
// form, the only one that a run record accepts. A blank value declares that the
// task writes nothing. No path is spelled that way.
func parseWritesDeclaration(value string) (run.WriteDeclaration, error) {
	declaration := run.WriteDeclaration{Declared: true}
	if strings.TrimSpace(value) == "" {
		return declaration, nil
	}
	paths, ok := splitPaths(value)
	if !ok {
		return declaration, fmt.Errorf("invalid writes %q: empty element between commas", value)
	}
	for _, path := range paths {
		declaration.Paths = append(declaration.Paths, filepath.Clean(path))
	}
	return declaration, nil
}

// parseDataDeclaration splits a --data value into paths. A blank value is
// refused: leaving the flag out already means no material.
func parseDataDeclaration(value string) (run.DataDeclaration, error) {
	declaration := run.DataDeclaration{Declared: true}
	if strings.TrimSpace(value) == "" {
		return declaration, fmt.Errorf("invalid data %q: empty value", value)
	}
	paths, ok := splitPaths(value)
	if !ok {
		return declaration, fmt.Errorf("invalid data %q: empty element between commas", value)
	}
	declaration.Paths = paths
	return declaration, nil
}

// splitPaths splits a comma list and trims each path. ok is false for an empty
// element.
func splitPaths(value string) (paths []string, ok bool) {
	paths = strings.Split(value, ",")
	for i, path := range paths {
		if paths[i] = strings.TrimSpace(path); paths[i] == "" {
			return nil, false
		}
	}
	return paths, true
}

// parseVerifyCommand splits a --verify value on white space into argv. No shell
// runs it, so a value with a shell character is refused, not mis-executed.
func parseVerifyCommand(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, fmt.Errorf("invalid verify command %q: empty or whitespace-only", value)
	}
	for _, char := range value {
		if strings.ContainsRune("|&;<>$`\n'\"\\", char) {
			return nil, fmt.Errorf("invalid verify command %q: shell character %q is not supported", value, char)
		}
	}
	return strings.Fields(value), nil
}
