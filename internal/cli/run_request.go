package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/run"
)

// errNoRunModel refuses a run that needs a run-level model and has neither
// --model nor a configured default. It is answered with the remedy.
var errNoRunModel = errors.New("missing required flag --model and no configured default model")

// runRequest is a run command line resolved into what starts.
type runRequest struct {
	opts     runOptions
	settings runSettings
	// tasks are complete: each carries its effective model and level.
	tasks []run.Task
}

// readRunRequest parses a run command line and reads everything it names: the
// prompts, the settings and the data files. All refusals happen here, before
// anything starts.
func (a *app) readRunRequest(args []string) (runRequest, error) {
	opts, err := parseRunArgs(args)
	if err != nil {
		return runRequest{}, err
	}
	request := runRequest{opts: opts}
	runModel, modelGiven := opts.model.runLevel()
	// A run that needs the configured default looks it up before the prompt
	// is read, so that a missing one is refused without waiting on stdin.
	// Every other run reads the prompt first.
	needsDefault := !modelGiven && opts.needsRunModel()
	if needsDefault {
		if request.settings, err = a.runSettings(); err != nil {
			return runRequest{}, err
		}
		if runModel = request.settings.defaultModel; runModel == "" {
			return runRequest{}, errNoRunModel
		}
	}
	prompts, err := readPrompts(opts.tasks, a.stdin)
	if err != nil {
		return runRequest{}, err
	}
	if err := opts.writes.bindLeading(len(prompts)); err != nil {
		return runRequest{}, err
	}
	if err := opts.data.bindLeading(len(prompts)); err != nil {
		return runRequest{}, err
	}
	// Every run needs the worker limit, whatever its models.
	if !needsDefault {
		if request.settings, err = a.runSettings(); err != nil {
			return runRequest{}, err
		}
	}
	for i, prompt := range prompts {
		task, err := opts.newTask(i, prompt, runModel)
		if err != nil {
			return runRequest{}, err
		}
		request.tasks = append(request.tasks, task)
	}
	// Overlap is a rule between tasks, so it needs them all.
	return request, run.ValidateWrites(request.tasks)
}

// newTask builds task i. The task's own model and thinking level win over the
// run-level ones.
func (o runOptions) newTask(i int, prompt, runModel string) (run.Task, error) {
	task := run.Task{Prompt: prompt, Model: runModel}
	if model, ok := o.model.of(i); ok {
		task.Model = model
	}
	task.ThinkingLevel, _ = o.thinking.runLevel()
	if level, ok := o.thinking.of(i); ok {
		task.ThinkingLevel = level
	}
	task.Writes, _ = o.writes.of(i)
	data, _ := o.data.of(i)
	files, err := readDataFiles(data.Paths)
	if err != nil {
		return run.Task{}, fmt.Errorf("task %d: %v", i+1, err)
	}
	task.Data = files
	return task, nil
}

// readPrompts returns one prompt per task: the --task values, the task files in
// order, or else all of stdin as the only task.
func readPrompts(tasks []taskArg, stdin io.Reader) ([]string, error) {
	if len(tasks) == 0 {
		return readStdinPrompt(stdin)
	}
	prompts := make([]string, 0, len(tasks))
	for i, task := range tasks {
		prompt := task.value
		if task.fromFile {
			data, err := os.ReadFile(task.value)
			if err != nil {
				return nil, fmt.Errorf("read task file: %v", err)
			}
			prompt = string(data)
		}
		if !utf8.ValidString(prompt) {
			if task.fromFile {
				return nil, fmt.Errorf("task %d: task file %q is not valid UTF-8", i+1, task.value)
			}
			return nil, notUTF8Error(i)
		}
		if task.fromFile && strings.TrimSpace(prompt) == "" {
			return nil, fmt.Errorf("task file %q is empty", task.value)
		}
		prompts = append(prompts, prompt)
	}
	return prompts, nil
}

func readStdinPrompt(stdin io.Reader) ([]string, error) {
	data, err := io.ReadAll(stdin)
	if err != nil {
		return nil, fmt.Errorf("read prompt from stdin: %v", err)
	}
	prompt := string(data)
	if !utf8.ValidString(prompt) {
		return nil, notUTF8Error(0)
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, fmt.Errorf("no prompt provided on stdin")
	}
	return []string{prompt}, nil
}

func notUTF8Error(task int) error {
	return fmt.Errorf("task %d: prompt is not valid UTF-8", task+1)
}

// readDataFiles reads the files of one --data declaration, whole and once,
// before any worker starts, so that tasks naming one path get the same bytes
// even if a worker rewrites it. Size is not limited: only the caller knows the
// model and its budget. The paths may be absolute. A repeated path cannot be
// stored in a run record, and only UTF-8 can become part of a prompt.
func readDataFiles(paths []string) ([]run.DataFile, error) {
	if paths == nil {
		return nil, nil
	}
	files := make([]run.DataFile, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		if seen[path] {
			return nil, fmt.Errorf("data file %q is named more than once", path)
		}
		seen[path] = true
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read data file %q: %v", path, err)
		}
		if !utf8.Valid(content) {
			return nil, fmt.Errorf("data file %q is not valid UTF-8", path)
		}
		files = append(files, run.DataFile{Path: path, Content: content})
	}
	return files, nil
}
