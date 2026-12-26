package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

const thinkingLevels = "off, minimal, low, medium, high, xhigh, or max"

// TestRunCommandLineErrors requires that a bad run command line is refused
// with exit 2, its reason and the usage, without reading the configuration or
// stdin.
func TestRunCommandLineErrors(t *testing.T) {
	cli := newTestCLI()
	cli.env.configPath = func() (string, error) { t.Fatal("a refused command line read the configuration"); return "", nil }
	for _, test := range []struct {
		args   string
		reason string
	}{
		{"--bogus", `unknown flag "--bogus"`},
		{"extra", `unexpected argument "extra"`},
		{"--model", "flag --model requires a value"},
		{"--timeout", "flag --timeout requires a value"},
		{"--timeout 1m --timeout 2m", "flag --timeout specified more than once"},
		{"--timeout soon", `invalid timeout "soon": time: invalid duration "soon"`},
		{"--timeout 0s", `invalid timeout "0s": must be positive`},
		{"--json --json", "flag --json specified more than once"},
		{"--debug=true", "flag --debug does not take a value"},
		{"--background --background", "flag --background specified more than once"},
		{"--no-transcript=1", "flag --no-transcript does not take a value"},
		{"--model a/b --model a/c", "flag --model specified more than once"},
		{"--thinking low --thinking max", "flag --thinking specified more than once"},
		{"--thinking MAX", `invalid thinking level "MAX": expected ` + thinkingLevels},
		{"--thinking=", `invalid thinking level "": expected ` + thinkingLevels},
		{"--task a --model a/b --model a/c", "--model specified more than once for task 1"},
		{"--task a --thinking low --thinking high", "--thinking specified more than once for task 1"},
		{"--model acme --task go", `invalid model "acme": expected provider/model`},
		{"--task go --model acme/", `invalid model "acme/": expected provider/model`},
		{"--model /m --task go", `invalid model "/m": expected provider/model`},
		{"--model= --task go", `invalid model "": expected provider/model`},
		{"--task a --task-file b", "specify exactly one input source: --task or --task-file, not both"},
		{"--task a --task b --task c --task d", "at most 3 tasks per run, got 4"},
		{"--task=", "task 1 is empty"},
		{"--task-file a --task-file=", "task file 2 path is empty"},
		{"--verify=  ", `invalid verify command "": empty or whitespace-only`},
		{"--verify true --verify true", "flag --verify specified more than once"},
		{"--verify=a|b", `invalid verify command "a|b": shell character '|' is not supported`},
		{"--worktree Bad", `invalid worktree name "Bad": use 1 to 64 characters of lowercase letters, digits and hyphens, starting and ending with a letter or digit`},
		{"--worktree a --worktree b", "flag --worktree specified more than once"},
		{"--task a --writes a,,b", `invalid writes "a,,b": empty element between commas`},
		{"--task a --data=", `invalid data "": empty value`},
		{"--task a --data a,,b", `invalid data "a,,b": empty element between commas`},
	} {
		stdin := &unreadableInput{}
		code, stdout, stderr := cli.runReader(t, append([]string{"run"}, strings.Fields(test.args)...), stdin)
		if want := "pi-worker: " + test.reason + "\n" + usageText; code != 2 || stdout != "" || stderr != want || stdin.read {
			t.Errorf("run %s = (%d, %q, %q), stdin read %v, want (2, \"\", %q)", test.args, code, stdout, stderr, stdin.read, want)
		}
	}
}

// TestVerifyCommandRefusesShellCharacters keeps a command that needs a shell
// from running without one.
func TestVerifyCommandRefusesShellCharacters(t *testing.T) {
	for _, char := range "|&;<>$`\n'\"\\" {
		argv, err := parseVerifyCommand("check " + string(char))
		if err == nil || !strings.Contains(err.Error(), "shell character "+strconv.QuoteRune(char)+" is not supported") {
			t.Errorf("parseVerifyCommand with %q = (%q, %v), want a refusal", char, argv, err)
		}
	}
}

// TestRunInputErrors requires that input the command line names is refused
// with exit 2, its reason and the usage, before anything starts.
func TestRunInputErrors(t *testing.T) {
	cli := newTestCLI()
	cli.useConfigPath(filepath.Join(t.TempDir(), "config.json"))
	cli.env.recordsDir = func() (string, error) { t.Fatal("refused input started a run"); return "", nil }
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	empty, binary := filepath.Join(dir, "empty"), filepath.Join(dir, "binary")
	writeFile(t, empty, "  \n")
	writeFile(t, binary, "\xff\xfe")
	half, huge := filepath.Join(dir, "half"), filepath.Join(dir, "huge")
	for path, size := range map[string]int64{half: background.MaxInputBytes/2 + 1, huge: background.MaxInputBytes + 1} {
		writeFile(t, path, "")
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
	}
	const tooLarge = " is too large: the prompts and data files of a run have a limit of 64 MiB together"
	_, missingErr := os.ReadFile(missing)
	leading := func(flag string) string {
		return flag + " must follow the --task or --task-file it declares: with more than one task, a " + flag +
			" that precedes them all is ambiguous; place each " + flag + " directly after its task"
	}
	for _, test := range []struct {
		args   []string
		stdin  string
		reason string
	}{
		{stdin: " \n", reason: "no prompt provided on stdin"},
		{stdin: "\xff", reason: "task 1: prompt is not valid UTF-8"},
		{args: []string{"--task", "a", "--task", "\xff"}, reason: "task 2: prompt is not valid UTF-8"},
		{args: []string{"--task-file", binary}, reason: "task 1: task file " + strconv.Quote(binary) + " is not valid UTF-8"},
		{args: []string{"--background", "--task-file", empty}, reason: "task file " + strconv.Quote(empty) + " is empty"},
		{args: []string{"--task-file", missing}, reason: "read task file: " + missingErr.Error()},
		{args: []string{"--task-file", huge}, reason: "read task file: " + strconv.Quote(huge) + tooLarge},
		{args: []string{"--task-file", half, "--data", half}, reason: "task 1: read data file: " + strconv.Quote(half) + tooLarge},
		{args: []string{"--task", "a", "--data", missing}, reason: "task 1: read data file: " + missingErr.Error()},
		{args: []string{"--task", "a", "--data", empty + "," + binary}, reason: "task 1: data file " + strconv.Quote(binary) + " is not valid UTF-8"},
		{args: []string{"--task", "a", "--data", empty + ", " + empty}, reason: "task 1: data file " + strconv.Quote(empty) + " is named more than once"},
		{args: []string{"--writes", "a", "--task", "one", "--task", "two"}, reason: leading("--writes")},
		{args: []string{"--data", "a", "--task", "one", "--task", "two"}, reason: leading("--data")},
		{args: []string{"--writes", "a", "--task", "one", "--writes", "b"}, reason: "--writes specified more than once for task 1"},
		{args: []string{"--writes", "a", "--writes", "b"}, stdin: "go", reason: "--writes specified more than once for task 1"},
		{args: []string{"--task", "a", "--data", "a", "--data", "b"}, reason: "--data specified more than once for task 1"},
		// The spaces around a comma are no part of a path.
		{args: []string{"--task", "one", "--writes", "docs/a.md, src/x", "--task", "two", "--writes", "src/x"},
			reason: `task 1 and task 2 declare overlapping write paths "src/x" and "src/x"`},
		{args: []string{"--task", "one", "--writes", "a", "--task", "two"},
			reason: "task 2 declared no writes while another task declared: the declaration is all-or-none; declare this task's paths, or declare the empty set if it writes nothing"},
	} {
		args := append([]string{"run", "--model", "acme/m-1"}, test.args...)
		code, stdout, stderr := cli.run(t, args, test.stdin)
		if want := "pi-worker: " + test.reason + "\n" + usageText; code != 2 || stdout != "" || stderr != want {
			t.Errorf("%q = (%d, %q, %q), want (2, \"\", %q)", args, code, stdout, stderr, want)
		}
	}
}

// An input can be without end, so nothing is read past the limit.
func TestRunStopsReadingAtTheLimit(t *testing.T) {
	cli := newTestCLI()
	cli.useConfigPath(filepath.Join(t.TempDir(), "config.json"))
	atLimit := strings.NewReader(strings.Repeat("a", background.MaxInputBytes+1))
	past := iotest.ErrReader(errors.New("read past the limit"))

	code, _, stderr := cli.runReader(t, []string{"run", "--model", "acme/m-1"}, io.MultiReader(atLimit, past))

	if code != 2 || !strings.Contains(stderr, "read prompt from stdin: the prompt is too large") {
		t.Errorf("run = (%d, %q), want exit 2 for a prompt that is too large", code, stderr)
	}
}

// TestRunWithoutAModelAnswersWithTheRemedy requires that a run with no model
// anywhere is refused before stdin is read, with the way to fix it and no
// usage, because the command line was legal.
func TestRunWithoutAModelAnswersWithTheRemedy(t *testing.T) {
	const want = "pi-worker: missing required flag --model and no configured default model\n" +
		"pass --model <provider/model> on this run, or set a default once with: pi-worker config set default-model <provider/model>\n" +
		"pi-worker models lists the exact selectors both accept\n"
	absent := filepath.Join(t.TempDir(), "config.json")
	empty := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, empty, `{"schemaVersion":2,"maxModelWorkers":3}`)
	for _, path := range []string{absent, empty} {
		cli := newTestCLI()
		cli.useConfigPath(path)
		stdin := &unreadableInput{}
		code, stdout, stderr := cli.runReader(t, []string{"run"}, stdin)
		if code != 2 || stdout != "" || stderr != want || stdin.read {
			t.Errorf("run = (%d, %q, %q), stdin read %v, want (2, \"\", %q)", code, stdout, stderr, stdin.read, want)
		}
	}
}

// TestRunWithUnreadableConfigurationExits9 covers a run that needs the
// configured default and one that does not: every run takes the worker limit
// from the file.
func TestRunWithUnreadableConfigurationExits9(t *testing.T) {
	invalid := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, invalid, `{"schemaVersion":1,"unknown":true}`)
	dangling := filepath.Join(t.TempDir(), "config.json")
	target := filepath.Join(t.TempDir(), "gone", "config.json")
	if err := os.Symlink(target, dangling); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, test := range []struct{ path, want string }{
		{invalid, "pi-worker: load config " + invalid + ": "},
		{dangling, "pi-worker: load config: open " + dangling + ": config path is a symbolic link"},
		{"", "pi-worker: determine config path: "},
	} {
		for _, args := range [][]string{{"run", "--task", "a"}, {"run", "--task", "a", "--model", "acme/m-1"}} {
			cli := newTestCLI()
			cli.useConfigPath(test.path)
			if test.path == "" {
				cli.env.configPath = func() (string, error) { return "", os.ErrPermission }
			}
			cli.env.recordsDir = func() (string, error) { t.Fatal("started a run"); return "", nil }
			code, stdout, stderr := cli.run(t, args, "")
			if code != 9 || stdout != "" || !strings.Contains(stderr, test.want) || strings.Contains(stderr, "usage:") {
				t.Errorf("%q with %q = (%d, %q, %q), want exit 9 naming %q", args, test.path, code, stdout, stderr, test.want)
			}
		}
	}
	requireExist(t, false, target)
	if got, err := os.Readlink(dangling); err != nil || got != target {
		t.Fatalf("Readlink = (%q, %v), want the link kept", got, err)
	}
}

// resolve returns what a run command line starts.
func resolve(t *testing.T, cli *testCLI, args []string, stdin io.Reader) runRequest {
	t.Helper()
	request, err := cli.app(stdin, io.Discard, io.Discard).readRunRequest(args)
	if err != nil {
		t.Fatalf("readRunRequest(%q): %v", args, err)
	}
	return request
}

// TestRunTasksAsStarted pins which prompt, model, thinking level, write set and
// data each worker gets from a command line.
func TestRunTasksAsStarted(t *testing.T) {
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one"), filepath.Join(dir, "two")
	writeFile(t, one, "first\n")
	writeFile(t, two, "second")
	configPath := filepath.Join(dir, "config.json")
	writeFile(t, configPath, `{"schemaVersion":2,"defaultModel":"acme/default","maxModelWorkers":5}`)
	writes := func(paths ...string) run.WriteDeclaration {
		return run.WriteDeclaration{Declared: true, Paths: paths}
	}
	fileData := []run.DataFile{{Path: one, Content: []byte("first\n")}, {Path: two, Content: []byte("second")}}
	for _, test := range []struct {
		name  string
		args  []string
		stdin string
		want  []run.Task
	}{
		{name: "the configured default for every task", args: []string{"--task", "a", "--task", "b"},
			want: []run.Task{{Prompt: "a", Model: "acme/default"}, {Prompt: "b", Model: "acme/default"}}},
		{name: "run level and per task do not leak",
			args: []string{"--model", "acme/run", "--thinking", "high", "--task", "a", "--model", "acme/own", "--thinking", "off", "--task", "b"},
			want: []run.Task{
				{Prompt: "a", Model: "acme/own", ThinkingLevel: pi.ThinkingOff},
				{Prompt: "b", Model: "acme/run", ThinkingLevel: pi.ThinkingHigh},
			}},
		{name: "a task level without a run level", args: []string{"--task", "a", "--thinking", "low", "--task", "b"},
			want: []run.Task{{Prompt: "a", Model: "acme/default", ThinkingLevel: pi.ThinkingLow}, {Prompt: "b", Model: "acme/default"}}},
		// Only the shape of a name is checked here: the catalog answers for the rest.
		{name: "a colon, a slash and a space in the id", args: []string{"--task", "a", "--model", "acme/m:free", "--task", "b", "--model", "acme/up/stream", "--task", "c", "--model", "acme/mo del"},
			want: []run.Task{{Prompt: "a", Model: "acme/m:free"}, {Prompt: "b", Model: "acme/up/stream"}, {Prompt: "c", Model: "acme/mo del"}}},
		{name: "task files in order", args: []string{"--task-file", one, "--task-file", two},
			want: []run.Task{{Prompt: "first\n", Model: "acme/default"}, {Prompt: "second", Model: "acme/default"}}},
		{name: "declarations before the stdin prompt", args: []string{"--writes", "src/a", "--data", one + " , " + two}, stdin: "go\n",
			want: []run.Task{{Prompt: "go\n", Model: "acme/default", Writes: writes("src/a"), Data: fileData}}},
		{name: "declarations before the only task", args: []string{"--writes", "src/a", "--data", one + "," + two, "--task", "go"},
			want: []run.Task{{Prompt: "go", Model: "acme/default", Writes: writes("src/a"), Data: fileData}}},
		{name: "a declared empty write set", args: []string{"--task", "a", "--writes", "", "--task", "b", "--writes", "b, c"},
			want: []run.Task{{Prompt: "a", Model: "acme/default", Writes: writes()}, {Prompt: "b", Model: "acme/default", Writes: writes("b", "c")}}},
		{name: "write paths in other spellings", args: []string{"--task", "a", "--writes", "src/a/, ./b, c//d, x/../e"},
			want: []run.Task{{Prompt: "a", Model: "acme/default", Writes: writes("src/a", "b", "c/d", "e")}}},
		{name: "--help as a prompt", args: []string{"--task", "--help"},
			want: []run.Task{{Prompt: "--help", Model: "acme/default"}}},
	} {
		cli := newTestCLI()
		cli.useConfigPath(configPath)
		got := resolve(t, cli, test.args, strings.NewReader(test.stdin)).tasks
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: tasks = %+v, want %+v", test.name, got, test.want)
		}
	}

	cli := newTestCLI()
	cli.useConfigPath(configPath)
	for _, level := range []pi.ThinkingLevel{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
		if got := resolve(t, cli, []string{"--task", "a", "--thinking", string(level)}, nil).tasks[0].ThinkingLevel; got != level {
			t.Errorf("--thinking %s gave %q", level, got)
		}
	}
}

// TestRunSettingsAndOptions pins the worker limit and admission root a run
// takes from the configuration and what its flags turn on.
func TestRunSettingsAndOptions(t *testing.T) {
	dir := t.TempDir()
	cli := newTestCLI()
	cli.useConfigPath(filepath.Join(dir, "config.json"))
	plain := resolve(t, cli, []string{"--model", "acme/m-1", "--task", "a"}, nil)
	want := runSettings{maxModelWorkers: 3, admissionRoot: filepath.Join(dir, "admission")}
	if plain.settings != want {
		t.Errorf("settings without a file = %+v, want %+v", plain.settings, want)
	}
	if opts := plain.opts; opts.timeout != 30*time.Minute || opts.verify != nil || opts.worktree != "" || opts.format != humanOutput || opts.debug || opts.background || opts.noTranscript {
		t.Errorf("options without flags = %+v", opts)
	}

	writeFile(t, filepath.Join(dir, "config.json"), `{"schemaVersion":2,"defaultModel":"acme/default","maxModelWorkers":5}`)
	full := resolve(t, cli, []string{"--task=a", "--timeout=90s", "--verify", "go  test ./...", "--worktree", "w-1", "--json", "--debug", "--background", "--no-transcript"}, nil)
	want.defaultModel, want.maxModelWorkers = "acme/default", 5
	if full.settings != want {
		t.Errorf("settings = %+v, want %+v", full.settings, want)
	}
	if opts := full.opts; opts.timeout != 90*time.Second || !reflect.DeepEqual(opts.verify, []string{"go", "test", "./..."}) || opts.worktree != "w-1" ||
		opts.format != jsonOutput || !opts.debug || !opts.background || !opts.noTranscript {
		t.Errorf("options = %+v", opts)
	}
}
