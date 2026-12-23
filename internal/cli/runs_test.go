package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// writeListRecord writes one hand-built record file into dir: a start
// line carrying the pid, started-at, workspace, and task count the
// test chose, and — when withFinish is true — a finish line carrying
// either a result with the outcome resultOutcome or, when
// resultOutcome is empty, the error text errorText, matching the
// writer's exactly-one-of-the-two invariant. The pid is chosen by the
// test; interrupted-run-list liveness runs against the real process
// table, so unfinished records carry either this process's pid or the
// provably-dead deadPID.
func writeListRecord(t *testing.T, dir, runID string, pid int, startedAt, workspace string, tasks int, withFinish bool, resultOutcome, errorText string) string {
	t.Helper()
	start := map[string]any{
		"schemaVersion": 1,
		"event":         "start",
		"runId":         runID,
		"startedAt":     startedAt,
		"workspace":     workspace,
		"pid":           pid,
	}
	if tasks > 0 {
		list := make([]map[string]any, tasks)
		for i := range list {
			list[i] = map[string]any{"model": "acme/m-1"}
		}
		start["tasks"] = list
	}
	lines := []map[string]any{start}
	if withFinish {
		line := map[string]any{
			"schemaVersion": 1,
			"event":         "finish",
			"runId":         runID,
			"finishedAt":    startedAt,
		}
		if resultOutcome != "" {
			line["result"] = map[string]any{"schemaVersion": 1, "outcome": resultOutcome}
		} else {
			line["error"] = errorText
		}
		lines = append(lines, line)
	}
	var record strings.Builder
	for _, line := range lines {
		data, err := json.Marshal(line)
		if err != nil {
			t.Fatalf("marshal record line: %v", err)
		}
		record.Write(data)
		record.WriteByte('\n')
	}
	path := filepath.Join(dir, runID+".jsonl")
	if err := os.WriteFile(path, []byte(record.String()), 0o600); err != nil {
		t.Fatalf("write record: %v", err)
	}
	return path
}

// failingReader is the unreadable-stdin script: every Read fails, so
// the prompt counts it as no answer.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

// TestRunsListHumanEndToEnd drives the real runs list command against
// records written by the test — one finished, one still running (this
// test process's pid), one interrupted (a provably-dead pid) — and
// pins the human output: the header row, one line per run, the columns
// aligned by tabwriter, newest first. It also proves the command is
// read-only: the records directory holds exactly the records the test
// wrote, and no reported.json marker appeared.
func TestRunsListHumanEndToEnd(t *testing.T) {
	cli := newTestCLI()
	dir := t.TempDir()
	cli.useRecordsDir(t, dir)
	completedPath := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-alpha", 2, true, "completed", "")
	runningPath := writeListRecord(t, dir, "20260830T102000Z-2", os.Getpid(), "2026-08-30T10:20:00Z", "/ws-beta", 1, false, "", "")
	interruptedPath := writeListRecord(t, dir, "20260830T103000Z-3", deadPID, "2026-08-30T10:30:00Z", "/ws-gamma", 3, false, "", "")

	code, stdout, stderr := cli.run(t, []string{"runs", "list"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("runs list = (%d, %q, %q), want exit 0 with empty stderr", code, stdout, stderr)
	}
	const want = "RUN ID                STARTED                 OUTCOME        TASKS    WORKSPACE\n" +
		"20260830T103000Z-3    2026-08-30T10:30:00Z    interrupted    3        /ws-gamma\n" +
		"20260830T102000Z-2    2026-08-30T10:20:00Z    running        1        /ws-beta\n" +
		"20260830T101500Z-1    2026-08-30T10:15:00Z    completed      2        /ws-alpha\n"
	if stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read records dir: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("records dir entries = %d, want exactly the 3 written records; the list must write nothing", len(entries))
	}
	if _, err := os.Stat(filepath.Join(dir, "reported.json")); !os.IsNotExist(err) {
		t.Fatalf("reported.json exists after runs list; the command must not touch it: %v", err)
	}
	for _, path := range []string{completedPath, runningPath, interruptedPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("record %s vanished: %v", path, err)
		}
	}
}

// TestRunsListJSONEndToEnd drives the real runs list --json command
// against the same records and pins the document: one line, the exact
// shape, the runs newest first. The expected document is built from
// the test's own chosen values and paths, never read out of the
// command's output.
func TestRunsListJSONEndToEnd(t *testing.T) {
	cli := newTestCLI()
	dir := t.TempDir()
	cli.useRecordsDir(t, dir)
	p1 := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-alpha", 2, true, "completed", "")
	p2 := writeListRecord(t, dir, "20260830T102000Z-2", os.Getpid(), "2026-08-30T10:20:00Z", "/ws-beta", 1, false, "", "")
	p3 := writeListRecord(t, dir, "20260830T103000Z-3", deadPID, "2026-08-30T10:30:00Z", "/ws-gamma", 3, false, "", "")

	code, stdout, stderr := cli.run(t, []string{"runs", "list", "--json"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("runs list --json = (%d, %q, %q), want exit 0 with empty stderr", code, stdout, stderr)
	}
	if strings.Count(strings.TrimSpace(stdout), "\n") != 0 {
		t.Fatalf("json output has multiple lines: %q", stdout)
	}
	want := fmt.Sprintf(`{"schemaVersion":1,"runs":[{"runId":"20260830T103000Z-3","startedAt":"2026-08-30T10:30:00Z","workspace":"/ws-gamma","tasks":3,"models":["acme/m-1"],"outcome":"interrupted","path":%q},{"runId":"20260830T102000Z-2","startedAt":"2026-08-30T10:20:00Z","workspace":"/ws-beta","tasks":1,"models":["acme/m-1"],"outcome":"running","path":%q},{"runId":"20260830T101500Z-1","startedAt":"2026-08-30T10:15:00Z","workspace":"/ws-alpha","tasks":2,"models":["acme/m-1"],"outcome":"completed","path":%q}]}`+"\n", p3, p2, p1)
	if stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
}

// TestRunsListEmptyAndMissingDir asserts the empty case: no records
// prints exactly one line and exits 0, and the JSON document carries
// an empty array — never null — for both an empty and a missing
// records directory.
func TestRunsListEmptyAndMissingDir(t *testing.T) {
	for name, dir := range map[string]string{
		"empty":   t.TempDir(),
		"missing": filepath.Join(t.TempDir(), "missing"),
	} {
		t.Run(name, func(t *testing.T) {
			cli := newTestCLI()
			cli.useRecordsDir(t, dir)

			code, stdout, stderr := cli.run(t, []string{"runs", "list"}, "")
			if code != 0 || stdout != "no runs recorded\n" || stderr != "" {
				t.Fatalf("runs list = (%d, %q, %q), want (0, \"no runs recorded\\n\", \"\")", code, stdout, stderr)
			}

			code, stdout, stderr = cli.run(t, []string{"runs", "list", "--json"}, "")
			if code != 0 || stdout != "{\"schemaVersion\":1,\"runs\":[]}\n" || stderr != "" {
				t.Fatalf("runs list --json = (%d, %q, %q), want the empty-array document", code, stdout, stderr)
			}
		})
	}
}

// TestRunsListUsageErrors asserts every argv mistake exits 2 with the
// usage on stderr and nothing on stdout: a missing subcommand, an
// unknown subcommand, a duplicate flag, an unknown flag, an extra
// argument, and a flag given a value.
func TestRunsListUsageErrors(t *testing.T) {
	cli := newTestCLI()
	for _, args := range [][]string{
		{"runs"},
		{"runs", "prune"},
		{"runs", "list", "--json", "--json"},
		{"runs", "list", "--bogus"},
		{"runs", "list", "extra"},
		{"runs", "list", "--json=1"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, stdout, stderr := cli.run(t, args, "")
			if code != 2 || stdout != "" || !strings.Contains(stderr, "pi-worker:") {
				t.Fatalf("%v = (%d, %q, %q), want exit 2 with stderr", args, code, stdout, stderr)
			}
		})
	}
}

// TestMainUsageIncludesRunsCommand asserts the usage text carries the
// runs lines, the read-only list and the prune with its flags.
func TestMainUsageIncludesRunsCommand(t *testing.T) {
	cli := newTestCLI()
	code, stdout, stderr := cli.run(t, []string{}, "")
	if code != 2 || stdout != "" {
		t.Fatalf("empty argv = (%d, %q)", code, stdout)
	}
	if !strings.Contains(stderr, "pi-worker runs list [--json]") {
		t.Fatalf("usage missing runs command: %q", stderr)
	}
	if !strings.Contains(stderr, "pi-worker runs prune --keep <n> [--yes] [--json]") {
		t.Fatalf("usage missing runs prune command: %q", stderr)
	}
}

// TestRunsListResolverAndReadFailuresExit9 asserts both failure
// classes exit 9: a records directory that cannot be resolved and one
// that exists but cannot be read.
func TestRunsListResolverAndReadFailuresExit9(t *testing.T) {
	t.Run("resolver failure", func(t *testing.T) {
		cli := newTestCLI()
		cli.env.recordsDir = func() (string, error) { return "", fmt.Errorf("config unavailable") }

		code, stdout, stderr := cli.run(t, []string{"runs", "list"}, "")
		if code != 9 || stdout != "" || !strings.Contains(stderr, "determine records directory") {
			t.Fatalf("resolver failure = (%d, %q, %q), want exit 9", code, stdout, stderr)
		}
	})

	t.Run("unreadable records directory", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o000); err != nil {
			t.Fatalf("chmod: %v", err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o700) })
		cli.useRecordsDir(t, dir)

		code, stdout, stderr := cli.run(t, []string{"runs", "list"}, "")
		if code != 9 || stdout != "" || !strings.Contains(stderr, "list runs") {
			t.Fatalf("unreadable dir = (%d, %q, %q), want exit 9", code, stdout, stderr)
		}
	})
}

// TestRunsPruneYesDeletesWithoutPromptOrStdinRead asserts --yes skips
// the whole asking path: stderr stays empty — the table and the
// question are never rendered — and the stdin reader is never touched,
// whatever the terminal check says. The stdin payload is deliberately a
// declining "n\n": only a command that reads it could change its mind.
func TestRunsPruneYesDeletesWithoutPromptOrStdinRead(t *testing.T) {
	for name, terminal := range map[string]bool{
		"terminal":     true,
		"not terminal": false,
	} {
		t.Run(name, func(t *testing.T) {
			cli := newTestCLI()
			dir := t.TempDir()
			cli.useRecordsDir(t, dir)
			path := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
			cli.useTerminal(terminal)

			code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0", "--yes"}, "n\n")
			if code != 0 || stderr != "" {
				t.Fatalf("runs prune --yes = (%d, %q, %q), want exit 0 with empty stderr", code, stdout, stderr)
			}
			if want := "deleted 20260830T101500Z-1\nkept 0 newest\n"; stdout != want {
				t.Fatalf("stdout = %q, want %q", stdout, want)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("record %s still exists: %v", path, err)
			}
		})
	}
}

// onFirstRead runs change on the first read of stdin, which is the prompt's, and
// then answers yes. It makes change happen while the question is on screen.
type onFirstRead struct {
	change func() error
	err    error
}

func (r *onFirstRead) Read(p []byte) (int, error) {
	if r.change != nil {
		change := r.change
		r.change = nil
		if r.err = change(); r.err != nil {
			return 0, r.err
		}
	}
	return copy(p, "y\n"), io.EOF
}

// pruneDuringPrompt runs a prune that asks, over one completed record, and
// runs change while the question is on screen.
func pruneDuringPrompt(t *testing.T, change func(dir string) error) (code int, stdout, stderr, record string) {
	t.Helper()
	dir := t.TempDir()
	cli := newTestCLI()
	cli.useRecordsDir(t, dir)
	cli.useTerminal(true)
	record = writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")

	stdin := &onFirstRead{change: func() error { return change(dir) }}
	var out, errs bytes.Buffer
	code = cli.main([]string{"runs", "prune", "--keep", "0"}, stdin, &out, &errs)
	if stdin.err != nil {
		t.Fatalf("change during the prompt: %v", stdin.err)
	}
	return code, out.String(), errs.String(), record
}

// A yes to an unchanged selection deletes what was shown.
func TestRunsPruneInteractiveSelectionDeletesNormally(t *testing.T) {
	code, stdout, stderr, record := pruneDuringPrompt(t, func(string) error { return nil })
	const wantStderr = "RUN ID                STARTED                 OUTCOME      TASKS    WORKSPACE\n" +
		"20260830T101500Z-1    2026-08-30T10:15:00Z    completed    1        /ws-a\n" +
		"delete 1 run records? [y/N] "
	if code != 0 || stdout != "deleted 20260830T101500Z-1\nkept 0 newest\n" || stderr != wantStderr {
		t.Fatalf("runs prune = (%d, %q, %q), want the record deleted", code, stdout, stderr)
	}
	requireGone(t, record)
}

// A selection that changed while the question was on screen deletes nothing.
func TestRunsPruneInteractiveRetryRejectsChangedSelection(t *testing.T) {
	code, stdout, stderr, record := pruneDuringPrompt(t, func(dir string) error {
		writeListRecord(t, dir, "20260830T101000Z-2", deadPID, "2026-08-30T10:10:00Z", "/ws-a", 1, true, "completed", "")
		return nil
	})
	if code != 9 || stdout != "" || !strings.Contains(stderr, "runs prune retry: selection changed") {
		t.Fatalf("runs prune = (%d, %q, %q), want exit 9 and the retry message", code, stdout, stderr)
	}
	requirePresent(t, record)
}

// A second listing that fails deletes nothing.
func TestRunsPruneInteractiveSecondListErrorDeletesNothing(t *testing.T) {
	aside := filepath.Join(t.TempDir(), "records")
	code, stdout, stderr, record := pruneDuringPrompt(t, func(dir string) error {
		if err := os.Rename(dir, aside); err != nil {
			return err
		}
		return os.WriteFile(dir, nil, 0o600)
	})
	if code != 9 || stdout != "" || !strings.Contains(stderr, "runs prune retry: list runs: ") {
		t.Fatalf("runs prune = (%d, %q, %q), want exit 9 and the retry error", code, stdout, stderr)
	}
	requirePresent(t, filepath.Join(aside, filepath.Base(record)))
}

// A run that cannot be deleted is named on stderr and makes the exit 9, and the
// others are still deleted.
func TestRunsPruneDeleteFailureContinuesAndExits9(t *testing.T) {
	dir := t.TempDir()
	cli := newTestCLI()
	cli.useRecordsDir(t, dir)
	refused := writeRunDir(t, dir, "20260830T101500Z-1")
	if err := os.WriteFile(filepath.Join(refused, "notes.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	record := writeListRecord(t, dir, "20260830T103000Z-2", deadPID, "2026-08-30T10:30:00Z", "/ws-a", 1, true, "completed", "")

	code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0", "--yes"}, "")
	if code != 9 || stdout != "deleted 20260830T103000Z-2\nkept 0 newest\n" {
		t.Fatalf("runs prune = (%d, %q, %q), want exit 9 with the other run deleted", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "pi-worker: delete 20260830T101500Z-1: refusing to delete") || !strings.Contains(stderr, "unexpected entry") {
		t.Fatalf("stderr = %q, want the refusal", stderr)
	}
	requireGone(t, record)
	requirePresent(t, filepath.Join(refused, "notes.txt"))
}

// TestRunsPrunePromptAnswers asserts the four accepted answers delete
// and every other answer deletes nothing: n, an empty line, and an EOF
// all abort with `nothing deleted` and exit 0, and the record stays.
// The exact stderr block — the table then the question — is pinned in
// every case: the prompt lists what it is about to delete before it
// asks, and it all goes to stderr.
func TestRunsPrunePromptAnswers(t *testing.T) {
	const table = "RUN ID                STARTED                 OUTCOME      TASKS    WORKSPACE\n" +
		"20260830T101500Z-1    2026-08-30T10:15:00Z    completed    1        /ws-a\n"
	const question = "delete 1 run records? [y/N] "

	for _, test := range []struct {
		name    string
		answer  string
		deletes bool
	}{
		{name: "y", answer: "y\n", deletes: true},
		{name: "uppercase Y", answer: "Y\n", deletes: true},
		{name: "yes", answer: "yes\n", deletes: true},
		{name: "yes with surrounding spaces", answer: "  YES  \n", deletes: true},
		{name: "n", answer: "n\n"},
		{name: "empty line", answer: "\n"},
		{name: "EOF", answer: ""},
		{name: "anything else", answer: "maybe\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cli := newTestCLI()
			dir := t.TempDir()
			cli.useRecordsDir(t, dir)
			path := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
			cli.useTerminal(true)

			code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0"}, test.answer)
			if code != 0 {
				t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
			}
			wantStderr := table + question
			if stderr != wantStderr {
				t.Fatalf("stderr = %q, want the table and the question %q", stderr, wantStderr)
			}
			if test.deletes {
				if want := "deleted 20260830T101500Z-1\nkept 0 newest\n"; stdout != want {
					t.Fatalf("stdout = %q, want %q", stdout, want)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("record %s still exists: %v", path, err)
				}
				return
			}
			if stdout != "nothing deleted\n" {
				t.Fatalf("stdout = %q, want \"nothing deleted\\n\"", stdout)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("record %s vanished after a declining answer: %v", path, err)
			}
		})
	}
}

// TestRunsPrunePromptListsRecordsBeforeAsking asserts the stderr block
// shows every record about to be deleted, newest first as the reader
// returned them, on the line before the question — a bare "are you
// sure?" is not consent — and that nothing about the prompt leaks to
// stdout.
func TestRunsPrunePromptListsRecordsBeforeAsking(t *testing.T) {
	cli := newTestCLI()
	dir := t.TempDir()
	cli.useRecordsDir(t, dir)
	oldPath := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
	newestPath := writeListRecord(t, dir, "20260830T103000Z-3", deadPID, "2026-08-30T10:30:00Z", "/ws-b", 1, true, "interrupted", "")
	cli.useTerminal(true)

	const wantStderr = "RUN ID                STARTED                 OUTCOME        TASKS    WORKSPACE\n" +
		"20260830T103000Z-3    2026-08-30T10:30:00Z    interrupted    1        /ws-b\n" +
		"20260830T101500Z-1    2026-08-30T10:15:00Z    completed      1        /ws-a\n" +
		"delete 2 run records? [y/N] "
	code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0"}, "n\n")
	if code != 0 || stdout != "nothing deleted\n" {
		t.Fatalf("runs prune = (%d, %q), want exit 0 and only the nothing-deleted line on stdout", code, stdout)
	}
	if stderr != wantStderr {
		t.Fatalf("stderr = %q, want %q", stderr, wantStderr)
	}
	for _, path := range []string{oldPath, newestPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("record %s vanished: %v", path, err)
		}
	}
}

// TestRunsPruneUnreadableStdinAborts asserts an unreadable stdin
// counts as no answer: nothing is deleted, `nothing deleted` is
// printed, and the exit is 0.
func TestRunsPruneUnreadableStdinAborts(t *testing.T) {
	cli := newTestCLI()
	dir := t.TempDir()
	cli.useRecordsDir(t, dir)
	path := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
	cli.useTerminal(true)

	code, stdout, stderr := cli.runReader(t, []string{"runs", "prune", "--keep", "0"}, failingReader{})
	if code != 0 || stdout != "nothing deleted\n" {
		t.Fatalf("runs prune = (%d, %q), want exit 0 with the nothing-deleted line", code, stdout)
	}
	if !strings.Contains(stderr, "delete 1 run records? [y/N] ") {
		t.Fatalf("stderr = %q, want the prompt before the abort", stderr)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("record %s vanished: %v", path, err)
	}
}

// TestRunsPruneRefusesWhenStdinIsNotTerminal asserts the second
// refusal row: without --yes on a non-terminal stdin, prune deletes
// nothing, prints the verbatim refusal, and exits 2 — the y answer
// waiting on the reader is never read.
func TestRunsPruneRefusesWhenStdinIsNotTerminal(t *testing.T) {
	cli := newTestCLI()
	dir := t.TempDir()
	path := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
	cli.useTerminal(false)

	calls := 0
	cli.env.recordsDir = func() (string, error) {
		calls++
		return "", errors.New("resolver must not be called")
	}

	code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0"}, "y\n")
	if code != 2 || stdout != "" {
		t.Fatalf("runs prune = (%d, %q), want exit 2 with nothing on stdout", code, stdout)
	}
	if want := "pi-worker: runs prune needs --yes when it cannot ask\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if calls != 0 {
		t.Fatalf("runlogDir called %d times, want 0", calls)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("record %s vanished: %v", path, err)
	}
}

// TestRunsPruneJSONWithoutYesRefusesEvenOnTerminal asserts the third
// refusal row: --json without --yes refuses with the same verbatim
// message and exit 2 whatever the terminal check says — a caller
// parsing JSON must never be handed a prompt.
func TestRunsPruneJSONWithoutYesRefusesEvenOnTerminal(t *testing.T) {
	cli := newTestCLI()
	dir := t.TempDir()
	path := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
	cli.useTerminal(true)

	calls := 0
	cli.env.recordsDir = func() (string, error) {
		calls++
		return "", errors.New("resolver must not be called")
	}

	code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0", "--json"}, "y\n")
	if code != 2 || stdout != "" {
		t.Fatalf("runs prune --json = (%d, %q, %q), want exit 2 with nothing on stdout", code, stdout, stderr)
	}
	if want := "pi-worker: runs prune needs --yes when it cannot ask\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if calls != 0 {
		t.Fatalf("runlogDir called %d times, want 0", calls)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("record %s vanished: %v", path, err)
	}
}

// TestRunsPruneJSONDocumentExact pins the prune --json document: the
// exact field names and shape, deleted, keptRunning, and
// keptUnreadable as arrays of run ids — empty arrays, never null,
// whether nothing was deleted, no running run was spared, or nothing
// unreadable was spared — and keptNewest as how many the --keep rule
// kept, capped by the records that exist.
func TestRunsPruneJSONDocumentExact(t *testing.T) {
	cli := newTestCLI()
	// One fresh records directory per subtest: a prune that deleted
	// something in an earlier subtest must not change what a later
	// subtest counts.
	withRecords := func(t *testing.T) (dir string, newestPath, runningPath, oldPath string) {
		t.Helper()
		dir = t.TempDir()
		cli.useRecordsDir(t, dir)
		newestPath = writeListRecord(t, dir, "20260830T103000Z-3", deadPID, "2026-08-30T10:30:00Z", "/ws-c", 1, true, "completed", "")
		runningPath = writeListRecord(t, dir, "20260830T102000Z-2", os.Getpid(), "2026-08-30T10:20:00Z", "/ws-b", 1, false, "", "")
		oldPath = writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
		return dir, newestPath, runningPath, oldPath
	}

	t.Run("deleted and keptRunning", func(t *testing.T) {
		_, newestPath, runningPath, oldPath := withRecords(t)
		code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "1", "--yes", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("runs prune --json = (%d, %q, %q)", code, stdout, stderr)
		}
		want := "{\"schemaVersion\":1,\"deleted\":[\"20260830T101500Z-1\"],\"keptNewest\":1,\"keptRunning\":[\"20260830T102000Z-2\"],\"keptUnreadable\":[]}\n"
		if stdout != want {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
		if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
			t.Fatalf("record %s still exists: %v", oldPath, err)
		}
		for _, kept := range []string{newestPath, runningPath} {
			if _, err := os.Stat(kept); err != nil {
				t.Fatalf("kept record %s vanished: %v", kept, err)
			}
		}
	})

	t.Run("empty arrays never null", func(t *testing.T) {
		_, newestPath, runningPath, oldPath := withRecords(t)
		code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "5", "--yes", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("runs prune --json = (%d, %q, %q)", code, stdout, stderr)
		}
		want := "{\"schemaVersion\":1,\"deleted\":[],\"keptNewest\":3,\"keptRunning\":[],\"keptUnreadable\":[]}\n"
		if stdout != want {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
		for _, path := range []string{oldPath, newestPath, runningPath} {
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("record %s vanished: %v", path, err)
			}
		}
	})

	t.Run("missing records directory", func(t *testing.T) {
		cli.useRecordsDir(t, filepath.Join(t.TempDir(), "missing"))
		code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0", "--yes", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("runs prune --json = (%d, %q, %q)", code, stdout, stderr)
		}
		want := "{\"schemaVersion\":1,\"deleted\":[],\"keptNewest\":0,\"keptRunning\":[],\"keptUnreadable\":[]}\n"
		if stdout != want {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	})
}

// TestRunsPruneKeptRunningAndKeptUnreadableApart asserts the two
// spared classes report apart in one prune: a candidate whose run is
// still running and a candidate too unreadable to classify whose file
// changed within the grace window are both spared, and each id lands
// in its own bucket — the running one in keptRunning, the unreadable
// one in keptUnreadable, never mixed — in the --json document, and
// the human summary carries one clause per class. A third, deletable
// record makes the prune delete something, so the summary line is
// rendered at all.
func TestRunsPruneKeptRunningAndKeptUnreadableApart(t *testing.T) {
	cli := newTestCLI()
	// One fresh records directory per subtest: a prune that deleted
	// something in an earlier subtest must not change what a later
	// subtest counts.
	withRecords := func(t *testing.T) (dir string) {
		t.Helper()
		dir = t.TempDir()
		cli.useRecordsDir(t, dir)
		writeListRecord(t, dir, "20260830T103000Z-3", os.Getpid(), "2026-08-30T10:30:00Z", "/ws-c", 1, false, "", "")
		unknownPath := filepath.Join(dir, "20260830T102000Z-2.jsonl")
		if err := os.WriteFile(unknownPath, []byte("not json at all\n"), 0o600); err != nil {
			t.Fatalf("write unknown record: %v", err)
		}
		writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
		return dir
	}

	t.Run("--json document", func(t *testing.T) {
		dir := withRecords(t)
		code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0", "--yes", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("runs prune --json = (%d, %q, %q)", code, stdout, stderr)
		}
		want := "{\"schemaVersion\":1,\"deleted\":[\"20260830T101500Z-1\"],\"keptNewest\":0,\"keptRunning\":[\"20260830T103000Z-3\"],\"keptUnreadable\":[\"20260830T102000Z-2\"]}\n"
		if stdout != want {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
		if _, err := os.Stat(filepath.Join(dir, "20260830T101500Z-1.jsonl")); !os.IsNotExist(err) {
			t.Fatalf("deleted record still exists after the prune: %v", err)
		}
		for _, kept := range []string{"20260830T103000Z-3.jsonl", "20260830T102000Z-2.jsonl"} {
			if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
				t.Fatalf("kept record %s vanished: %v", kept, err)
			}
		}
	})

	t.Run("human summary", func(t *testing.T) {
		dir := withRecords(t)
		code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0", "--yes"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("runs prune = (%d, %q, %q), want exit 0 with empty stderr", code, stdout, stderr)
		}
		const want = "deleted 20260830T101500Z-1\nkept 0 newest, 1 still running, 1 unreadable\n"
		if stdout != want {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
		if _, err := os.Stat(filepath.Join(dir, "20260830T101500Z-1.jsonl")); !os.IsNotExist(err) {
			t.Fatalf("deleted record still exists after the prune: %v", err)
		}
	})
}

// TestRunsPruneNothingToPrune asserts the empty cases are successes,
// not errors, when --yes is supplied or stdin is a terminal: nothing
// was selected, so there is nothing to ask about. A non-terminal stdin
// without --yes is covered by the early-refusal regressions above.
// That includes a records directory that does not exist and a directory
// whose only records belong to still-running runs.
func TestRunsPruneNothingToPrune(t *testing.T) {
	t.Run("empty records directory", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		cli.useRecordsDir(t, dir)
		cli.useTerminal(true)
		for _, args := range [][]string{
			{"runs", "prune", "--keep", "0", "--yes"},
			{"runs", "prune", "--keep", "0"},
		} {
			code, stdout, stderr := cli.run(t, args, "")
			if code != 0 || stdout != "nothing to prune\n" || stderr != "" {
				t.Fatalf("%v = (%d, %q, %q), want (0, \"nothing to prune\\n\", \"\")", args, code, stdout, stderr)
			}
		}
	})

	t.Run("missing records directory", func(t *testing.T) {
		cli := newTestCLI()
		cli.useRecordsDir(t, filepath.Join(t.TempDir(), "missing"))
		code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "3", "--yes"}, "")
		if code != 0 || stdout != "nothing to prune\n" || stderr != "" {
			t.Fatalf("runs prune = (%d, %q, %q)", code, stdout, stderr)
		}
	})

	t.Run("only running records", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		cli.useRecordsDir(t, dir)
		cli.useTerminal(true)
		path := writeListRecord(t, dir, "20260830T103000Z-3", os.Getpid(), "2026-08-30T10:30:00Z", "/ws-a", 1, false, "", "")
		for _, args := range [][]string{
			{"runs", "prune", "--keep", "0", "--yes"},
			{"runs", "prune", "--keep", "0"},
		} {
			code, stdout, stderr := cli.run(t, args, "")
			if code != 0 || stdout != "nothing to prune\n" || stderr != "" {
				t.Fatalf("%v = (%d, %q, %q), want (0, \"nothing to prune\\n\", \"\")", args, code, stdout, stderr)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("running record %s vanished: %v", path, err)
			}
		}
	})
}

// TestRunsPruneUsageErrors asserts every argv mistake exits 2 with the
// usage on stderr and nothing on stdout: a missing --keep, a
// non-integer, a negative number in both spellings, a repeat, a
// value given to the value-less --yes, an unknown flag, an extra
// argument, a missing value, and the prune-only flags on runs list.
func TestRunsPruneUsageErrors(t *testing.T) {
	cli := newTestCLI()
	for _, args := range [][]string{
		{"runs", "prune"},
		{"runs", "prune", "--keep", "abc"},
		{"runs", "prune", "--keep", "-1"},
		{"runs", "prune", "--keep=-1"},
		{"runs", "prune", "--keep", "1", "--keep", "1"},
		{"runs", "prune", "--keep", "1", "--yes=1"},
		{"runs", "prune", "--keep", "1", "--bogus"},
		{"runs", "prune", "--keep", "1", "extra"},
		{"runs", "prune", "--keep"},
		{"runs", "list", "--keep", "1"},
		{"runs", "list", "--yes"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, stdout, stderr := cli.run(t, args, "")
			if code != 2 || stdout != "" || !strings.Contains(stderr, "pi-worker:") {
				t.Fatalf("%v = (%d, %q, %q), want exit 2 with stderr", args, code, stdout, stderr)
			}
		})
	}
}

// TestRunsPruneKeepEqualsValueSpelling asserts --keep=3 behaves
// exactly like --keep 3: the same records are deleted in the same
// order and the same summary is printed.
func TestRunsPruneKeepEqualsValueSpelling(t *testing.T) {
	for _, args := range [][]string{
		{"runs", "prune", "--keep", "2", "--yes"},
		{"runs", "prune", "--keep=2", "--yes"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cli := newTestCLI()
			dir := t.TempDir()
			cli.useRecordsDir(t, dir)
			writeListRecord(t, dir, "20260830T104000Z-4", deadPID, "2026-08-30T10:40:00Z", "/ws-d", 1, true, "completed", "")
			writeListRecord(t, dir, "20260830T103000Z-3", deadPID, "2026-08-30T10:30:00Z", "/ws-c", 1, true, "completed", "")
			writeListRecord(t, dir, "20260830T102000Z-2", deadPID, "2026-08-30T10:20:00Z", "/ws-b", 1, true, "completed", "")
			writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")

			code, stdout, stderr := cli.run(t, args, "")
			if code != 0 || stderr != "" {
				t.Fatalf("%v = (%d, %q, %q)", args, code, stdout, stderr)
			}
			want := "deleted 20260830T101500Z-1\ndeleted 20260830T102000Z-2\nkept 2 newest\n"
			if stdout != want {
				t.Fatalf("%v: stdout = %q, want %q", args, stdout, want)
			}
		})
	}
}

// TestRunsPruneCancelledBeforeStartDeletesNothingAndExits9 asserts a
// prune whose context is already done deletes nothing: the context is
// read immediately after the prompt returns and again before every
// individual delete, so a cancellation that arrived before the command
// started means no record is removed, the verbatim message goes to
// stderr, and the exit is 9. Three paths are pinned: --yes (the check
// sitting in front of the first delete), the y answer to the prompt
// (the check on the way out of it), and --json (the document still
// reports what was deleted — an empty deleted array — on the way to
// exit 9).
func TestRunsPruneCancelledBeforeStartDeletesNothingAndExits9(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	t.Run("--yes", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		cli.useRecordsDir(t, dir)
		path := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")

		code, stdout, stderr := cli.runContext(t, ctx, []string{"runs", "prune", "--keep", "0", "--yes"}, "")
		if code != 9 || stdout != "" {
			t.Fatalf("cancelled prune --yes = (%d, %q, %q), want exit 9 with nothing on stdout", code, stdout, stderr)
		}
		if want := "pi-worker: runs prune cancelled\n"; stderr != want {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("record %s vanished after a cancelled prune: %v", path, err)
		}
	})

	t.Run("prompt answered y", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		cli.useRecordsDir(t, dir)
		path := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
		cli.useTerminal(true)

		code, stdout, stderr := cli.runContext(t, ctx, []string{"runs", "prune", "--keep", "0"}, "y\n")
		if code != 9 || stdout != "" {
			t.Fatalf("cancelled prune after y = (%d, %q, %q), want exit 9 with nothing on stdout", code, stdout, stderr)
		}
		if want := "pi-worker: runs prune cancelled\n"; !strings.HasSuffix(stderr, want) {
			t.Fatalf("stderr = %q, want it to end with %q", stderr, want)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("record %s vanished after a cancelled prune: %v", path, err)
		}
	})

	t.Run("--json", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		cli.useRecordsDir(t, dir)
		path := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")

		code, stdout, stderr := cli.runContext(t, ctx, []string{"runs", "prune", "--keep", "0", "--yes", "--json"}, "")
		if code != 9 {
			t.Fatalf("cancelled prune --json = (%d, %q, %q), want exit 9", code, stdout, stderr)
		}
		if want := "{\"schemaVersion\":1,\"deleted\":[],\"keptNewest\":0,\"keptRunning\":[],\"keptUnreadable\":[]}\n"; stdout != want {
			t.Fatalf("stdout = %q, want the empty document %q", stdout, want)
		}
		if want := "pi-worker: runs prune cancelled\n"; stderr != want {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("record %s vanished after a cancelled prune: %v", path, err)
		}
	})
}

// promptRecorder records stderr writes and closes a channel the
// moment the question line has been written in full, so a test can
// cancel a blocked prompt exactly when it is on screen — never after
// a sleep. The recorded bytes are read back only after the command
// has returned, when the channel the command's exit travels on has
// already ordered the writes.
type promptRecorder struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	question string
	seen     chan struct{}
	reported bool
}

func (p *promptRecorder) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buf.Write(b)
	if !p.reported && strings.Contains(p.buf.String(), p.question) {
		p.reported = true
		close(p.seen)
	}
	return len(b), nil
}

func (p *promptRecorder) String() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buf.String()
}

// TestRunsPruneCancelledWhilePromptBlockedExits9AndDeletesNothing
// pins the prompt's interruptibility: stdin is a pipe whose write end
// never receives a byte, the command blocks on the question, and the
// test cancels the context the moment the question has been written.
// The cancelled context wins over the never-arriving answer: exit 9,
// the verbatim cancelled message on stderr, nothing on stdout, and
// the record still on disk. The reader goroutine stays parked on the
// pipe for the rest of the test process's life — the accepted ceiling
// — and the pipe's write end is closed in cleanup so the goroutine
// can leave once the test is done with it.
func TestRunsPruneCancelledWhilePromptBlockedExits9AndDeletesNothing(t *testing.T) {
	cli := newTestCLI()
	dir := t.TempDir()
	cli.useRecordsDir(t, dir)
	path := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
	cli.useTerminal(true)

	pr, pw := io.Pipe()
	t.Cleanup(func() { pw.Close() })
	recorder := &promptRecorder{question: "delete 1 run records? [y/N] ", seen: make(chan struct{})}
	var stdout bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- cli.execute(ctx, []string{"runs", "prune", "--keep", "0"}, pr, &stdout, recorder)
	}()

	select {
	case <-recorder.seen:
	case <-time.After(10 * time.Second):
		t.Fatal("the deletion question never appeared on stderr")
	}
	cancel()
	var code int
	select {
	case code = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("prune did not stop after the cancellation while the prompt was blocked")
	}
	if code != 9 {
		t.Fatalf("exit = %d, want 9; stdout = %q; stderr = %q", code, stdout.String(), recorder.String())
	}
	if stdout.String() != "" {
		t.Fatalf("stdout = %q, want nothing", stdout.String())
	}
	const wantStderr = "RUN ID                STARTED                 OUTCOME      TASKS    WORKSPACE\n" +
		"20260830T101500Z-1    2026-08-30T10:15:00Z    completed    1        /ws-a\n" +
		"delete 1 run records? [y/N] " +
		"pi-worker: runs prune cancelled\n"
	if recorder.String() != wantStderr {
		t.Fatalf("stderr = %q, want %q", recorder.String(), wantStderr)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("record %s vanished after a cancelled prune: %v", path, err)
	}
}

// TestRunsPruneCancelledWithEmptySelectionExits9 asserts a prune
// whose context is cancelled and whose selection is empty exits 9,
// never 0: the listing may take a while, the person cancels during
// it, and the empty selection must not turn the cancelled command
// into a finished one. Both report arms are pinned — the human
// "nothing to prune" line must not appear, and the --json arm still
// renders the empty document, the way the cancelled path always
// reports what was deleted.
func TestRunsPruneCancelledWithEmptySelectionExits9(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	t.Run("human", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		cli.useRecordsDir(t, dir)

		code, stdout, stderr := cli.runContext(t, ctx, []string{"runs", "prune", "--keep", "0", "--yes"}, "")
		if code != 9 || stdout != "" {
			t.Fatalf("cancelled prune with empty selection = (%d, %q, %q), want exit 9 with nothing on stdout", code, stdout, stderr)
		}
		if want := "pi-worker: runs prune cancelled\n"; stderr != want {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	})

	t.Run("--json", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		cli.useRecordsDir(t, dir)

		code, stdout, stderr := cli.runContext(t, ctx, []string{"runs", "prune", "--keep", "0", "--yes", "--json"}, "")
		if code != 9 {
			t.Fatalf("cancelled prune --json with empty selection = (%d, %q, %q), want exit 9", code, stdout, stderr)
		}
		if want := "{\"schemaVersion\":1,\"deleted\":[],\"keptNewest\":0,\"keptRunning\":[],\"keptUnreadable\":[]}\n"; stdout != want {
			t.Fatalf("stdout = %q, want the empty document %q", stdout, want)
		}
		if want := "pi-worker: runs prune cancelled\n"; stderr != want {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	})
}

// cancelAfterDeletedLine cancels the context the moment the deleted
// line for targetID has been written in full, so a test can land a
// cancellation exactly after the final delete — deterministic, no
// sleeps. The buffer is written only by the goroutine running the
// command, which is the same goroutine calling cancel, so no locking
// is needed.
type cancelAfterDeletedLine struct {
	buf      bytes.Buffer
	targetID string
	cancel   context.CancelFunc
}

func (c *cancelAfterDeletedLine) Write(b []byte) (int, error) {
	c.buf.Write(b)
	if c.targetID != "" && strings.Contains(c.buf.String(), "deleted "+c.targetID+"\n") {
		c.targetID = ""
		c.cancel()
	}
	return len(b), nil
}

// TestRunsPruneCancelledAfterFinalDeleteExits9AndReportsDeleted
// asserts a cancellation that lands after the last delete still exits
// 9 and never claims the prune finished: the loop's context check
// sits before each delete, so the command needs one more check after
// the loop. The deleted lines are already on stdout — each record
// reported as it went — and reportCancelledPrune adds the verbatim message
// on stderr; the summary line must not appear.
func TestRunsPruneCancelledAfterFinalDeleteExits9AndReportsDeleted(t *testing.T) {
	cli := newTestCLI()
	dir := t.TempDir()
	cli.useRecordsDir(t, dir)
	oldPath := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
	newestPath := writeListRecord(t, dir, "20260830T103000Z-3", deadPID, "2026-08-30T10:30:00Z", "/ws-c", 1, true, "completed", "")

	ctx, cancel := context.WithCancel(context.Background())
	var stderr bytes.Buffer
	// --keep 0 selects both records; deleting oldest first, the newest
	// record's deleted line is the last one written, so the cancel
	// lands after the final delete.
	stdout := &cancelAfterDeletedLine{targetID: "20260830T103000Z-3", cancel: cancel}
	code := cli.execute(ctx, []string{"runs", "prune", "--keep", "0", "--yes"}, strings.NewReader(""), stdout, &stderr)
	if code != 9 {
		t.Fatalf("prune cancelled after the final delete = (%d, %q, %q), want exit 9", code, stdout.buf.String(), stderr.String())
	}
	if want := "deleted 20260830T101500Z-1\ndeleted 20260830T103000Z-3\n"; stdout.buf.String() != want {
		t.Fatalf("stdout = %q, want the deleted lines %q and no summary", stdout.buf.String(), want)
	}
	if want := "pi-worker: runs prune cancelled\n"; stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
	for _, gone := range []string{oldPath, newestPath} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("record %s still exists: %v", gone, err)
		}
	}
}

// cancelledButDoneSilentContext is the one context combination that
// reaches the prompt's answer path with a cancelled context: Err
// reports the cancellation while Done never closes, so the select
// cannot see the cancellation and the answer is taken. The check
// after the answer reads Err, which is the only thing that can catch
// a cancellation this context reports — pinning that check
// deterministically, where a real cancelled context would leave the
// select to flip a coin between two ready cases.
type cancelledButDoneSilentContext struct{}

func (cancelledButDoneSilentContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (cancelledButDoneSilentContext) Done() <-chan struct{}       { return nil }
func (cancelledButDoneSilentContext) Err() error                  { return context.Canceled }
func (cancelledButDoneSilentContext) Value(any) any               { return nil }

// TestRunsPruneDecliningAnswerAfterCancellationExits9 asserts the
// prompt's answer path re-reads the context before reporting success:
// a declining answer taken while the context reports cancelled must
// end in the cancelled path — nothing deleted, the verbatim message
// on stderr, exit 9 — never in a finished "nothing deleted".
func TestRunsPruneDecliningAnswerAfterCancellationExits9(t *testing.T) {
	cli := newTestCLI()
	dir := t.TempDir()
	cli.useRecordsDir(t, dir)
	path := writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
	cli.useTerminal(true)

	code, stdout, stderr := cli.runContext(t, cancelledButDoneSilentContext{}, []string{"runs", "prune", "--keep", "0"}, "n\n")
	if code != 9 || stdout != "" {
		t.Fatalf("declining answer with a cancelled context = (%d, %q, %q), want exit 9 with nothing on stdout", code, stdout, stderr)
	}
	if want := "pi-worker: runs prune cancelled\n"; !strings.HasSuffix(stderr, want) {
		t.Fatalf("stderr = %q, want it to end with %q", stderr, want)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("record %s vanished: %v", path, err)
	}
}

// TestRunsPruneResolverAndReadFailuresExit9 asserts both failure
// classes exit 9 before anything is deleted: a records directory that
// cannot be resolved and one that exists but cannot be read.
func TestRunsPruneResolverAndReadFailuresExit9(t *testing.T) {
	t.Run("resolver failure", func(t *testing.T) {
		cli := newTestCLI()
		cli.env.recordsDir = func() (string, error) { return "", fmt.Errorf("config unavailable") }

		code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0", "--yes"}, "")
		if code != 9 || stdout != "" || !strings.Contains(stderr, "determine records directory") {
			t.Fatalf("resolver failure = (%d, %q, %q), want exit 9", code, stdout, stderr)
		}
	})

	t.Run("unreadable records directory", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws-a", 1, true, "completed", "")
		if err := os.Chmod(dir, 0o000); err != nil {
			t.Fatalf("chmod: %v", err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o700) })
		cli.useRecordsDir(t, dir)

		code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0", "--yes"}, "")
		if code != 9 || stdout != "" || !strings.Contains(stderr, "list runs") {
			t.Fatalf("unreadable dir = (%d, %q, %q), want exit 9", code, stdout, stderr)
		}
	})
}

// writeRunDir writes one run directory <parent>/<runID>/ holding a
// non-terminal snapshot.json whose supervisor is the provably-dead
// deadPID beside its free owner lock, and returns the directory. The free
// lock decides, so the run lists as interrupted.
func writeRunDir(t *testing.T, parent, runID string) string {
	t.Helper()
	acceptedAt, err := runlog.ParseRunID(runID)
	if err != nil {
		t.Fatalf("ParseRunID: %v", err)
	}
	snap, err := snapshot.New(snapshot.Acceptance{
		RunID:            runID,
		AcceptedAt:       acceptedAt,
		Workspace:        "/ws-dir",
		Supervisor:       snapshot.ProcessIdentity{PID: deadPID, CreateTime: 1000},
		Tasks:            []run.Task{{Prompt: "go", Model: "acme/m-1"}},
		ExecutionTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("NewSnapshot: %v", err)
	}
	store, err := snapshot.NewStore(parent)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	lock, err := store.Create(snap)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// The supervisor that wrote it is gone: its owner lock is free.
	lock.Close()
	return filepath.Join(parent, runID)
}

// requireGone fails the test for every path that still exists.
func requireGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("%s still exists after prune: %v", path, err)
		}
	}
}

// requirePresent fails the test for every path that no longer exists.
func requirePresent(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("%s is gone after prune: %v", path, err)
		}
	}
}
