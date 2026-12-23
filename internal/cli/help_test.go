package cli

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// helpTexts is the help of every command by its name.
func helpTexts() map[string]string {
	texts := make(map[string]string, len(commands))
	for _, c := range commands {
		texts[c.name] = c.help
	}
	return texts
}

// TestCommandHelp requires that -h and --help answer with the command's help
// on stdout and exit 0, also after a subcommand.
func TestCommandHelp(t *testing.T) {
	for _, test := range []struct{ args, command string }{
		{"run --help", "run"},
		{"run -h", "run"},
		{"models --help", "models"},
		{"doctor -h", "doctor"},
		{"config --help", "config"},
		{"config set --help", "config"},
		{"skill --help", "skill"},
		{"skill status -h", "skill"},
		{"runs --help", "runs"},
		{"runs wait --help", "runs"},
		{"worktrees remove --help", "worktrees"},
		{"version --help", "version"},
		{"--version --help", "version"},
	} {
		code, stdout, stderr := newTestCLI().run(t, strings.Fields(test.args), "")
		want := helpTexts()[test.command]
		if code != 0 || stderr != "" || stdout != want || !strings.HasPrefix(want, "pi-worker "+test.command+" - ") {
			t.Errorf("%s = (%d, %q, %q), want the %s help", test.args, code, stdout, stderr, test.command)
		}
	}
}

// TestHelpAfterARunFlagIsItsValue pins that run takes --help as a request only
// as its first argument: here it is the prompt of --task.
func TestHelpAfterARunFlagIsItsValue(t *testing.T) {
	cli := newTestCLI()
	cli.env.recordsDir = func() (string, error) { return "", os.ErrPermission }
	code, stdout, stderr := cli.run(t, []string{"run", "--task", "--help", "--model", "acme/m-1"}, "")
	if code != 9 || stdout != "" {
		t.Fatalf("run = (%d, %q, %q), want the run to be started", code, stdout, stderr)
	}
}

// TestCommandHelpLinesFit keeps every help readable at 80 columns.
func TestCommandHelpLinesFit(t *testing.T) {
	for command, text := range helpTexts() {
		for i, line := range strings.Split(text, "\n") {
			if len(line) > 80 {
				t.Errorf("%s help line %d is %d bytes, want at most 80: %q", command, i+1, len(line), line)
			}
		}
	}
}

// TestCommandHelpCoversEveryFlag keeps the help of each command from going
// stale: the flag literals of its parser must be the listed set, and its help
// must name each one.
func TestCommandHelpCoversEveryFlag(t *testing.T) {
	flagLiteral := regexp.MustCompile(`"(--[a-z][a-z-]*)"`)
	for _, test := range []struct{ command, source, flags string }{
		{"run", "run_parse.go", "--background --data --debug --json --model --no-transcript --task --task-file --thinking --timeout --verify --worktree --writes"},
		{"config", "config.go", "--debug --json --timeout"},
		{"doctor", "inspect_args.go", "--debug --json --timeout"},
		{"models", "inspect_args.go", "--debug --json --timeout"},
		{"runs", "runs.go", "--debug --json --keep --timeout --yes"},
		{"skill", "skill.go", "--json"},
		{"worktrees", "worktrees.go", "--json --yes"},
	} {
		source, err := os.ReadFile(test.source)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, match := range flagLiteral.FindAllStringSubmatch(string(source), -1) {
			got = append(got, match[1])
		}
		slices.Sort(got)
		got = slices.Compact(got)
		if !slices.Equal(got, strings.Fields(test.flags)) {
			t.Errorf("flags in %s = %v, want %s", test.source, got, test.flags)
		}
		for _, flag := range got {
			if !strings.Contains(helpTexts()[test.command], flag) {
				t.Errorf("%s help is missing flag %s", test.command, flag)
			}
		}
	}
}

// TestCommandHelpKeys pins the command set, so that a new command is added to
// the help tests.
func TestCommandHelpKeys(t *testing.T) {
	var got []string
	for name := range helpTexts() {
		got = append(got, name)
	}
	slices.Sort(got)
	want := []string{"config", "doctor", "models", "run", "runs", "skill", "version", "worktrees"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %v, want %v", got, want)
	}
}

// TestRunResultFieldsMatchSkill keeps the report fields named by `run --help`
// and by the skill the same. Each search stays in its own paragraph, so that a
// mention elsewhere does not hide a removal.
func TestRunResultFieldsMatchSkill(t *testing.T) {
	section := func(text, start, end string) string {
		t.Helper()
		from := strings.Index(text, start)
		if from < 0 {
			t.Fatalf("no %q", start)
		}
		length := strings.Index(text[from+1:], end)
		if length < 0 {
			t.Fatalf("no %q after %q", end, start)
		}
		return text[from : from+1+length]
	}
	skill, err := os.ReadFile("../../skills/pi-worker/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	helpPara := section(runHelp, "Result (--json):", "\n\n")
	skillPara := section(string(skill), "Whatever the outcome", "\n\n")
	for _, field := range strings.Fields("model thinkingLevel status explanation partialExplanation error warning transcript changes writes verification git leftoverProcesses dirtyBefore") {
		if !regexp.MustCompile(`\b` + field + `\b`).MatchString(helpPara) {
			t.Errorf("runHelp Result (--json): paragraph lacks field %q", field)
		}
		if !strings.Contains(skillPara, "`"+field+"`") {
			t.Errorf("skill report paragraph lacks field %q", field)
		}
	}
	if !strings.Contains(helpPara, "zero counts") {
		t.Error("runHelp does not explain a dirtyBefore entry with zero counts")
	}
	if !strings.Contains(section(runHelp, "\n  7  ", "\n  8  "), "partialExplanation") {
		t.Error("runHelp exit 7 row lacks partialExplanation")
	}
}
