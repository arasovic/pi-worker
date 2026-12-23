package cli

import (
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestRunHelp checks that `run --help` and `run -h` print the detailed run
// help on stdout and exit 0.
func TestRunHelp(t *testing.T) {
	cli := newTestCLI()
	for _, flag := range []string{"--help", "-h"} {
		t.Run(flag, func(t *testing.T) {
			code, stdout, stderr := cli.run(t, []string{"run", flag}, "")
			if code != 0 {
				t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
			const wantPrefix = "pi-worker run - hand tasks to Pi workers"
			if !strings.HasPrefix(stdout, wantPrefix) {
				t.Fatalf("stdout = %q, want prefix %q", stdout, wantPrefix)
			}
			const wantSection = "Outcome and exit code:"
			if !strings.Contains(stdout, wantSection) {
				t.Fatalf("stdout = %q, want it to contain %q", stdout, wantSection)
			}
		})
	}
}

// TestCommandHelp checks that every top-level command answers --help and -h
// with its detailed help on stdout and exit 0. A help request placed after a
// subcommand works too.
func TestCommandHelp(t *testing.T) {
	cli := newTestCLI()
	cases := []struct {
		args     []string
		wantLine string
	}{
		{[]string{"models", "--help"}, "pi-worker models - list the model selectors Pi reports"},
		{[]string{"doctor", "-h"}, "pi-worker doctor - check that this machine is ready"},
		{[]string{"config", "--help"}, "pi-worker config - show or set the personal defaults"},
		{[]string{"config", "set", "--help"}, "pi-worker config - show or set the personal defaults"},
		{[]string{"skill", "--help"}, "pi-worker skill - report on the installed agent skill"},
		{[]string{"skill", "status", "-h"}, "pi-worker skill - report on the installed agent skill"},
		{[]string{"runs", "--help"}, "pi-worker runs - list, follow and clean up runs"},
		{[]string{"runs", "wait", "--help"}, "pi-worker runs - list, follow and clean up runs"},
		{[]string{"worktrees", "remove", "--help"}, "pi-worker worktrees - list and remove the checkouts"},
		{[]string{"version", "--help"}, "pi-worker version - print which build this is"},
		{[]string{"--version", "--help"}, "pi-worker version - print which build this is"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			code, stdout, stderr := cli.run(t, tc.args, "")
			if code != 0 {
				t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
			if !strings.HasPrefix(stdout, tc.wantLine) {
				t.Fatalf("stdout = %q, want prefix %q", stdout, tc.wantLine)
			}
		})
	}
}

// TestRunTaskHelpIsNotHelpRequest pins that only the first argument after the
// command is a help request: a --help consumed as the value of --task is a
// task prompt, not a request for help.
func TestRunTaskHelpIsNotHelpRequest(t *testing.T) {
	cli := newTestCLI()
	_, tasks := cli.mustResolveRun(t, []string{"--task", "--help", "--model", "acme/m-1"}, "")
	if len(tasks) != 1 || tasks[0].Prompt != "--help" {
		t.Fatalf("tasks = %#v, want the prompt --help", tasks)
	}
	newGitWorkspace(t)
	cli.useFakePi(t, backgroundHappyScript("done"))
	_, stdout, _ := cli.run(t, []string{"run", "--task", "--help", "--model", "acme/m-1"}, "")
	const wantSection = "Outcome and exit code:"
	if strings.Contains(stdout, wantSection) {
		t.Fatalf("stdout = %q, want no %q", stdout, wantSection)
	}
}

// TestCommandHelpLinesFit checks that every command help stays readable at
// 80 columns.
func TestCommandHelpLinesFit(t *testing.T) {
	for command, text := range helpTexts() {
		for i, line := range strings.Split(text, "\n") {
			if len(line) > 80 {
				t.Errorf("%s help line %d is %d bytes, want at most 80: %q", command, i+1, len(line), line)
			}
		}
	}
}

// helpTexts is the help of every command by its name.
func helpTexts() map[string]string {
	texts := make(map[string]string, len(commands))
	for _, c := range commands {
		texts[c.name] = c.help
	}
	return texts
}

// TestCommandHelpKeys pins the command set, so a new command must add help
// before it can answer --help.
func TestCommandHelpKeys(t *testing.T) {
	want := []string{"config", "doctor", "models", "run", "runs", "skill", "version", "worktrees"}
	got := make([]string, 0, len(commands))
	for _, c := range commands {
		if c.help == "" || c.parse == nil {
			t.Errorf("command %s lacks help or parse", c.name)
		}
		got = append(got, c.name)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %v, want %v", got, want)
	}
}

// TestRunHelpCoversEveryRunFlag keeps the run help from going stale: every
// run flag literal in run_parse.go must appear in runHelp, and the set of
// such flags must match the literal list below. A new flag fails this test
// until the list and the help are both updated.
func TestRunHelpCoversEveryRunFlag(t *testing.T) {
	source, err := os.ReadFile("run_parse.go")
	if err != nil {
		t.Fatalf("read run_parse.go: %v", err)
	}
	flagLiteral := regexp.MustCompile(`"--[a-z][a-z-]*"`)
	got := make(map[string]bool)
	for _, match := range flagLiteral.FindAllString(string(source), -1) {
		flag := strings.Trim(match, `"`)
		// --help and --version are top-level dispatch tokens rather than
		// run flags, so they are not part of the run help surface.
		if flag == "--help" || flag == "--version" {
			continue
		}
		got[flag] = true
	}
	want := map[string]bool{
		"--background":    true,
		"--data":          true,
		"--debug":         true,
		"--json":          true,
		"--model":         true,
		"--no-transcript": true,
		"--task":          true,
		"--task-file":     true,
		"--thinking":      true,
		"--timeout":       true,
		"--verify":        true,
		"--worktree":      true,
		"--writes":        true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("run flags in run_parse.go = %v, want %v", got, want)
	}
	for flag := range want {
		if !strings.Contains(runHelp, flag) {
			t.Errorf("runHelp is missing run flag %s", flag)
		}
	}
}

// TestCommandHelpCoversEveryFlag keeps each command's help from going stale:
// every flag literal in a command's source files must appear in its
// help text, and the set of such flags must match the literal list
// below. A new flag fails this test until the list and the help are both
// updated.
func TestCommandHelpCoversEveryFlag(t *testing.T) {
	cases := []struct {
		help    string
		sources []string
		want    map[string]bool
	}{
		{"config", []string{"config.go"}, map[string]bool{"--debug": true, "--json": true, "--timeout": true}},
		{"doctor", []string{"inspect_args.go"}, map[string]bool{"--debug": true, "--json": true, "--timeout": true}},
		{"models", []string{"inspect_args.go"}, map[string]bool{"--debug": true, "--json": true, "--timeout": true}},
		{"runs", []string{"runs.go"}, map[string]bool{"--debug": true, "--json": true, "--keep": true, "--timeout": true, "--yes": true}},
		{"skill", []string{"skill.go"}, map[string]bool{"--json": true}},
		{"worktrees", []string{"worktrees.go"}, map[string]bool{"--json": true, "--yes": true}},
	}
	flagLiteral := regexp.MustCompile(`"--[a-z][a-z-]*"`)
	for _, tc := range cases {
		t.Run(tc.help, func(t *testing.T) {
			got := make(map[string]bool)
			for _, source := range tc.sources {
				data, err := os.ReadFile(source)
				if err != nil {
					t.Fatalf("read %s: %v", source, err)
				}
				for _, match := range flagLiteral.FindAllString(string(data), -1) {
					got[strings.Trim(match, `"`)] = true
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("%s flags in %v = %v, want %v", tc.help, tc.sources, got, tc.want)
			}
			for flag := range tc.want {
				if !strings.Contains(helpTexts()[tc.help], flag) {
					t.Errorf("%s help is missing flag %s", tc.help, flag)
				}
			}
		})
	}
}

// TestRunResultFieldsMatchSkill checks that the `run` help's Result
// paragraph and the skill's report paragraph name the same worker fields.
// The search is scoped to each paragraph so a field mentioned elsewhere does
// not mask its removal from the list.
func TestRunResultFieldsMatchSkill(t *testing.T) {
	fields := []string{"model", "thinkingLevel", "status", "explanation", "partialExplanation", "error", "warning", "transcript", "changes", "writes", "verification", "git", "leftoverProcesses", "dirtyBefore"}

	help := runHelp
	start := strings.Index(help, "Result (--json):")
	if start < 0 {
		t.Fatalf("runHelp has no Result (--json): paragraph")
	}
	rest := help[start:]
	end := strings.Index(rest, "\n\n")
	if end < 0 {
		t.Fatalf("runHelp Result (--json): paragraph has no trailing blank line")
	}
	helpPara := rest[:end]

	data, err := os.ReadFile("../../skills/pi-worker/SKILL.md")
	if err != nil {
		t.Fatalf("read skill: %v", err)
	}
	skillText := string(data)
	skillStart := strings.Index(skillText, "Whatever the outcome")
	if skillStart < 0 {
		t.Fatalf("skill has no report paragraph starting with Whatever the outcome")
	}
	skillRest := skillText[skillStart:]
	skillEnd := strings.Index(skillRest, "\n\n")
	if skillEnd < 0 {
		t.Fatalf("skill report paragraph has no trailing blank line")
	}
	skillPara := skillRest[:skillEnd]

	for _, field := range fields {
		matched, err := regexp.MatchString(`\b`+regexp.QuoteMeta(field)+`\b`, helpPara)
		if err != nil {
			t.Fatalf("match %s: %v", field, err)
		}
		if !matched {
			t.Errorf("runHelp Result (--json): paragraph lacks field %q", field)
		}
		if !strings.Contains(skillPara, "`"+field+"`") {
			t.Errorf("skill report paragraph lacks field %q", field)
		}
	}

	if !strings.Contains(helpPara, "zero counts") {
		t.Errorf("runHelp Result (--json): paragraph does not explain a dirtyBefore entry with zero counts")
	}

	rowStart := strings.Index(help, "\n  7  ")
	if rowStart < 0 {
		t.Fatalf("runHelp has no exit 7 row")
	}
	rowEnd := strings.Index(help[rowStart+1:], "\n  8  ")
	if rowEnd < 0 {
		t.Fatalf("runHelp exit 7 row has no following exit 8 row")
	}
	row := help[rowStart : rowStart+1+rowEnd]
	if !strings.Contains(row, "partialExplanation") {
		t.Errorf("runHelp exit 7 row lacks partialExplanation")
	}
}

// TestTopLevelHelpMentionsCommandHelp checks that the top-level usage points
// at `pi-worker <command> --help`.
func TestTopLevelHelpMentionsCommandHelp(t *testing.T) {
	cli := newTestCLI()
	code, stdout, stderr := cli.run(t, []string{"--help"}, "")
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	const want = "Details for one command: pi-worker <command> --help"
	if !strings.Contains(stdout, want) {
		t.Fatalf("stdout = %q, want it to contain %q", stdout, want)
	}
}
