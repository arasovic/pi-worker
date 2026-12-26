package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/buildinfo"
)

const usageText = `usage: pi-worker version [--json]
       pi-worker models [--timeout <duration>] [--json] [--debug]
       pi-worker doctor [--timeout <duration>] [--json] [--debug]
       pi-worker config show [--json]
       pi-worker config set default-model <provider/model> [--debug] [--timeout <duration>]
       pi-worker config set max-model-workers <n>
       pi-worker skill install [--json]
       pi-worker skill status [--json]
       pi-worker skill receipt-path [--json]
       pi-worker runs list [--json]
       pi-worker runs prune --keep <n> [--yes] [--json]
       pi-worker runs status <id> [--json]
       pi-worker runs wait <id> [--timeout <duration>] [--debug] [--json]
       pi-worker runs cancel <id> [--json]
       pi-worker worktrees list [--json]
       pi-worker worktrees remove <name> [--yes] [--json]
       pi-worker run [--task <prompt> | --task-file <path>]... [--model <provider/model>] [--thinking <level>] [--data <paths>] [--writes <paths>] [--timeout <duration>] [--verify <command>] [--worktree <name>] [--background] [--json] [--debug] [--no-transcript]
Details for one command: pi-worker <command> --help
`

func useBuildInfo(t *testing.T, version, commit, buildDate string) {
	t.Helper()
	old := buildinfo.Current()
	buildinfo.Version, buildinfo.Commit, buildinfo.BuildDate = version, commit, buildDate
	t.Cleanup(func() {
		buildinfo.Version, buildinfo.Commit, buildinfo.BuildDate = old.Version, old.Commit, old.BuildDate
	})
}

// TestDispatchAndVersion requires the exit code and the exact text of command
// lines that do no work: the usage, an unknown command and both forms of the
// version.
func TestDispatchAndVersion(t *testing.T) {
	useBuildInfo(t, "v1.2.3", "abc123", "2026-08-11T00:00:00Z")
	const line = "pi-worker v1.2.3 (commit abc123, built 2026-08-11T00:00:00Z)\n"
	const document = `{"schemaVersion":1,"version":"v1.2.3","commit":"abc123","buildDate":"2026-08-11T00:00:00Z"}` + "\n"
	const badVersion = "pi-worker: invalid version syntax\n" + usageText
	for _, test := range []struct {
		args           []string
		code           int
		stdout, stderr string
	}{
		{args: nil, code: 2, stderr: usageText},
		{args: []string{"-h"}, stdout: usageText},
		{args: []string{"--help"}, stdout: usageText},
		{args: []string{"nope"}, code: 2, stderr: "pi-worker: unknown command \"nope\"\n" + usageText},
		{args: []string{"version"}, stdout: line},
		{args: []string{"--version"}, stdout: line},
		{args: []string{"version", "--json"}, stdout: document},
		{args: []string{"version", "extra"}, code: 2, stderr: badVersion},
		{args: []string{"version", "--json", "--json"}, code: 2, stderr: badVersion},
	} {
		code, stdout, stderr := newTestCLI().run(t, test.args, "")
		if code != test.code || stdout != test.stdout || stderr != test.stderr {
			t.Errorf("%q = (%d, %q, %q), want (%d, %q, %q)", test.args, code, stdout, stderr, test.code, test.stdout, test.stderr)
		}
	}
}

// fullDisk refuses the first write and has space again for the next one.
type fullDisk struct{ refused bool }

func (d *fullDisk) Write(p []byte) (int, error) {
	if d.refused {
		return len(p), nil
	}
	d.refused = true
	return 0, errors.New("no space left on device")
}

func TestLostOutputIsAFailure(t *testing.T) {
	for args, want := range map[string]int{"version": exitInternal, "skill status": exitNotReady} {
		var stderr bytes.Buffer
		code := newTestCLI().app(nil, &fullDisk{}, &stderr).run(strings.Fields(args))
		if code != want || stderr.String() != "pi-worker: no space left on device\n" {
			t.Errorf("%s = %d, %q, want %d and the reason", args, code, stderr.String(), want)
		}
	}
}

// TestCommandArgumentErrors requires that every command but run refuses a bad
// argument with exit 2, its reason and the usage, before it does anything.
func TestCommandArgumentErrors(t *testing.T) {
	cli := newTestCLI()
	cli.env.recordsDir = func() (string, error) { t.Fatal("a refused command looked for records"); return "", nil }
	cli.env.configPath = func() (string, error) { t.Fatal("a refused command read the configuration"); return "", nil }
	for _, test := range []struct{ args, reason string }{
		{"models --unknown", `unknown flag "--unknown"`},
		{"models extra", `unexpected argument "extra"`},
		{"models --json --json", "flag --json specified more than once"},
		{"models --timeout 1s --timeout 2s", "flag --timeout specified more than once"},
		{"doctor --debug=true", "flag --debug does not take a value"},
		{"doctor --timeout", "flag --timeout requires a value"},
		{"doctor --timeout 0s", `invalid timeout "0s": must be positive`},
		{"doctor --timeout=bad", `invalid timeout "bad": time: invalid duration "bad"`},

		{"config", "config requires a subcommand"},
		{"config drop", `unknown config subcommand "drop"`},
		{"config show extra", "invalid config show syntax"},
		{"config show --json extra", "invalid config show syntax"},
		{"config set", "invalid config set syntax"},
		{"config set default-model", "invalid config set syntax"},
		{"config set other acme/model", "invalid config set syntax"},
		{"config set default-model acme", `invalid model "acme": expected provider/model`},
		{"config set default-model acme/model --json", `unknown flag "--json"`},
		{"config set default-model acme/model --debug=1", "invalid flag --debug"},
		{"config set default-model acme/model --timeout 0s", `invalid timeout "0s"`},
		{"config set default-model acme/model --timeout x", `invalid timeout "x"`},
		{"config set max-model-workers", "invalid config set syntax"},
		{"config set max-model-workers 0", `invalid max-model-workers "0": must be a positive integer`},
		{"config set max-model-workers -1", `invalid max-model-workers "-1": must be a positive integer`},
		{"config set max-model-workers abc", `invalid max-model-workers "abc": must be a positive integer`},
		{"config set max-model-workers 99999999999999999999", `invalid max-model-workers "99999999999999999999": must be a positive integer`},
		{"config set max-model-workers 7 --debug", "invalid config set syntax"},

		{"skill", "skill requires a subcommand"},
		{"skill update", `unknown skill command "update"`},
		{"skill status --json extra", `unexpected argument "extra"`},
		{"skill receipt-path --bogus", `unknown flag "--bogus"`},
		{"skill receipt-path --json --json", "flag --json specified more than once"},

		{"runs", "runs requires a subcommand"},
		{"runs delete", `unknown runs command "delete"`},
		{"runs list --bogus", `unknown flag "--bogus"`},
		{"runs list extra", `unexpected argument "extra"`},
		{"runs list --json=1", "flag --json does not take a value"},
		{"runs list --json --json", "flag --json specified more than once"},
		{"runs list --keep 1", "flag --keep is not valid with runs list"},
		{"runs list --yes", "flag --yes is not valid with runs list"},
		{"runs status 20260830T101500Z-1 --debug", "flag --debug is not valid with runs status"},
		{"runs cancel 20260830T101500Z-1 --timeout 1s", "flag --timeout is not valid with runs cancel"},
		{"runs status", "runs status requires a run id"},
		{"runs wait a b", "runs wait takes one run id, got 2"},
		{"runs wait a --timeout 0s", `invalid timeout "0s": must be positive`},
		{"runs prune", "runs prune requires --keep <n>"},
		{"runs prune --keep", "flag --keep requires a value"},
		{"runs prune --keep abc", `invalid keep "abc": must be a non-negative integer`},
		{"runs prune --keep=-1", `invalid keep "-1": must be a non-negative integer`},
		{"runs prune --keep 1 --keep 1", "flag --keep specified more than once"},
		{"runs prune --keep 1 --yes=1", "flag --yes does not take a value"},
		{"runs prune --keep 1 extra", `unexpected argument "extra"`},

		{"worktrees", "worktrees requires a subcommand"},
		{"worktrees prune", `unknown worktrees command "prune"`},
		{"worktrees --json list", `unknown worktrees command "--json"`},
		{"worktrees list --bogus", `unknown flag "--bogus"`},
		{"worktrees list extra", `unexpected argument "extra"`},
		{"worktrees list --json=1", "flag --json does not take a value"},
		{"worktrees list --yes", "flag --yes is not valid with worktrees list"},
		{"worktrees remove", "worktrees remove requires a name"},
		{"worktrees remove --yes", "worktrees remove requires a name"},
		{"worktrees remove Bad", `invalid worktree name "Bad": use 1 to 64 characters of lowercase letters, digits and hyphens, starting and ending with a letter or digit`},
		{"worktrees remove alpha extra", `unexpected argument "extra"`},
		{"worktrees remove alpha --yes --yes", "flag --yes specified more than once"},
	} {
		code, stdout, stderr := cli.run(t, strings.Fields(test.args), "")
		if want := "pi-worker: " + test.reason + "\n" + usageText; code != 2 || stdout != "" || stderr != want {
			t.Errorf("%q = (%d, %q, %q), want (2, \"\", %q)", test.args, code, stdout, stderr, want)
		}
	}
}

// Answers, file names and the output of a check are printed as text, whatever a
// terminal would do with them. A JSON document keeps every character.
func TestOutputDoesNotControlTheTerminal(t *testing.T) {
	const text = "\x1b[2A\x1b[1;31mred\x1b[0m\x1b[K \x1b]0;title\a\rover\r\n\t\x7f\u009b2J é"
	const shown = `red \u001b]0;title\u0007\u000dover` + "\r\n\t" + `\u007f\u009b2J é`
	var stdout, stderr bytes.Buffer
	a := newTestCLI().app(nil, &stdout, &stderr)

	n, err := a.stdout.Write([]byte(text))
	if n != len(text) || err != nil || stdout.String() != shown {
		t.Errorf("stdout = %q, %d, %v, want %q, %d", stdout.String(), n, err, shown, len(text))
	}
	if a.fail("%s", text); stderr.String() != "pi-worker: "+shown+"\n" {
		t.Errorf("stderr = %q, want %q", stderr.String(), shown)
	}
	stdout.Reset()
	a.printJSON("text", text)
	var decoded string
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil || decoded != text || strings.ContainsAny(stdout.String(), "\x7f\u009b") {
		t.Errorf("document = %q (%v), want one that decodes to %q", stdout.String(), err, text)
	}
}

// The null device is a character device too and can never answer a question.
func TestNullDeviceIsNotATerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	t.Cleanup(func() {
		os.Stdin = stdin
		null.Close()
	})
	os.Stdin = null
	if systemEnvironment().isTerminal() {
		t.Error("the null device counts as a terminal")
	}
}
