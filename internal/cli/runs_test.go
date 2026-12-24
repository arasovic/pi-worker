package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
)

const oldest, older, newer, newest = "20260830T101500Z-1", "20260830T102000Z-2", "20260830T102500Z-3", "20260830T103000Z-4"

// pruneCLI returns a testCLI on a terminal with its own records directory.
func pruneCLI(t *testing.T) (*testCLI, string) {
	t.Helper()
	cli := newTestCLI()
	dir := t.TempDir()
	cli.useRecordsDir(t, dir)
	cli.useTerminal(true)
	return cli, dir
}

func TestRunsList(t *testing.T) {
	cli, dir := pruneCLI(t)
	list := func(want string, args ...string) {
		t.Helper()
		code, stdout, stderr := cli.run(t, append([]string{"runs", "list"}, args...), "")
		if code != 0 || stdout != want || stderr != "" {
			t.Errorf("runs list %v = (%d, %q, %q), want %q", args, code, stdout, stderr, want)
		}
	}
	cli.useRecordsDir(t, filepath.Join(dir, "missing"))
	list("no runs recorded\n")
	list(`{"schemaVersion":1,"runs":[]}`+"\n", "--json")

	cli.useRecordsDir(t, dir)
	finished := writeRecord(t, dir, oldest, deadPID, "completed")
	running := writeRecord(t, dir, older, os.Getpid(), "")
	interrupted := writeRecord(t, dir, newer, deadPID, "")
	list("RUN ID                STARTED                 OUTCOME        TASKS    WORKSPACE\n" +
		newer + "    2026-08-30T10:25:00Z    interrupted    1        /ws\n" +
		older + "    2026-08-30T10:20:00Z    running        1        /ws\n" +
		oldest + "    2026-08-30T10:15:00Z    completed      1        /ws\n")
	entry := func(id, at, outcome, path string) string {
		return fmt.Sprintf(`{"runId":%q,"startedAt":"2026-08-30T%sZ","workspace":"/ws","tasks":1,"models":["acme/m-1"],"outcome":%q,"path":%q}`, id, at, outcome, path)
	}
	list(`{"schemaVersion":1,"runs":[`+entry(newer, "10:25:00", "interrupted", interrupted)+","+
		entry(older, "10:20:00", "running", running)+","+entry(oldest, "10:15:00", "completed", finished)+`]}`+"\n", "--json")
	// Listing moves no watermark: the directory holds the records alone.
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 3 {
		t.Errorf("records directory holds %d entries (%v), want the 3 records", len(entries), err)
	}
}

func TestRunsListAndPruneFailures(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "")
	for _, args := range [][]string{{"runs", "list"}, {"runs", "prune", "--keep", "0", "--yes"}} {
		for _, test := range []struct {
			change func(*environment)
			stderr string
		}{
			{func(env *environment) { env.recordsDir = func() (string, error) { return "", errors.New("no home") } }, "pi-worker: determine records directory: no home\n"},
			{func(env *environment) { env.legacyRoot = func() (string, error) { return "", errors.New("no cache") } }, "pi-worker: list background runs: no cache\n"},
			{func(env *environment) { env.recordsDir = func() (string, error) { return file, nil } }, "pi-worker: list runs: "},
		} {
			cli := newTestCLI()
			test.change(&cli.env)
			code, stdout, stderr := cli.run(t, args, "")
			if code != 9 || stdout != "" || !strings.HasPrefix(stderr, test.stderr) {
				t.Errorf("%v = (%d, %q, %q), want exit 9 and %q", args, code, stdout, stderr, test.stderr)
			}
		}
	}
}

// TestRunsPruneNeedsYes requires a caller that cannot answer to be refused
// before anything is read.
func TestRunsPruneNeedsYes(t *testing.T) {
	for _, test := range []struct {
		terminal bool
		args     []string
	}{{false, nil}, {true, []string{"--json"}}} {
		cli := newTestCLI()
		cli.useTerminal(test.terminal)
		cli.env.recordsDir = func() (string, error) { t.Fatal("looked for records"); return "", nil }
		stdin := &unreadableInput{}
		code, stdout, stderr := cli.runReader(t, append([]string{"runs", "prune", "--keep", "0"}, test.args...), stdin)
		if code != 2 || stdout != "" || stderr != "pi-worker: runs prune needs --yes when it cannot ask\n" || stdin.read {
			t.Errorf("runs prune = (%d, %q, %q), stdin read %v", code, stdout, stderr, stdin.read)
		}
	}
}

// TestRunsPruneWithYes pins what a prune reports: what it deleted and each
// reason it kept a run, without reading stdin.
func TestRunsPruneWithYes(t *testing.T) {
	for _, test := range []struct {
		args       []string
		want       string
		sparesDone bool
	}{
		{args: []string{"--keep", "1"}, want: "deleted " + oldest + "\nkept 1 newest, 1 still running, 1 unreadable\n"},
		{args: []string{"--keep=1", "--json"}, want: `{"schemaVersion":1,"deleted":["` + oldest + `"],"keptNewest":1,"keptRunning":["` + older + `"],"keptUnreadable":["` + newer + `"]}` + "\n"},
		{args: []string{"--keep", "4"}, want: "nothing to prune\n", sparesDone: true},
		{args: []string{"--keep", "4", "--json"}, sparesDone: true, want: `{"schemaVersion":1,"deleted":[],"keptNewest":4,"keptRunning":[],"keptUnreadable":[]}` + "\n"},
	} {
		cli, dir := pruneCLI(t)
		done := writeRecord(t, dir, oldest, deadPID, "completed")
		kept := []string{writeRecord(t, dir, older, os.Getpid(), ""), filepath.Join(dir, newer+".jsonl"), writeRecord(t, dir, newest, deadPID, "completed")}
		// A record too broken to read is kept while it is fresh.
		writeFile(t, kept[1], "not json\n")
		stdin := &unreadableInput{}
		code, stdout, stderr := cli.runReader(t, append([]string{"runs", "prune", "--yes"}, test.args...), stdin)
		if code != 0 || stdout != test.want || stderr != "" || stdin.read {
			t.Errorf("%v = (%d, %q, %q), stdin read %v, want %q", test.args, code, stdout, stderr, stdin.read, test.want)
		}
		requireExist(t, true, kept...)
		requireExist(t, test.sparesDone, done)
	}
}

// TestRunsPrunePrompt requires the records about to go to be shown before the
// question, and only y or yes to delete them.
func TestRunsPrunePrompt(t *testing.T) {
	for _, test := range []struct {
		answer io.Reader
		yes    bool
	}{
		{strings.NewReader("y\n"), true},
		{strings.NewReader("  YES  "), true},
		{strings.NewReader("n\n"), false},
		{strings.NewReader("\n"), false},
		{strings.NewReader(""), false},
		{strings.NewReader("yess\n"), false},
		{&unreadableInput{}, false},
	} {
		cli, dir := pruneCLI(t)
		records := []string{writeRecord(t, dir, oldest, deadPID, "completed"), writeRecord(t, dir, older, deadPID, "completed")}
		_, table, _ := cli.run(t, []string{"runs", "list"}, "")
		code, stdout, stderr := cli.runReader(t, []string{"runs", "prune", "--keep", "0"}, test.answer)
		want := "nothing deleted\n"
		if test.yes {
			want = "deleted " + oldest + "\ndeleted " + older + "\nkept 0 newest\n"
		}
		if code != 0 || stdout != want || stderr != table+"delete 2 run records? [y/N] " {
			t.Errorf("answer %#v: (%d, %q, %q), want %q", test.answer, code, stdout, stderr, want)
		}
		requireExist(t, !test.yes, records...)
	}
}

// onFirstRead makes its change while the question is on screen and then says
// yes.
type onFirstRead struct{ change func() }

func (r *onFirstRead) Read(p []byte) (int, error) {
	r.change()
	return copy(p, "y\n"), io.EOF
}

// TestRunsPruneRechecksAfterTheAnswer requires a yes to delete nothing when
// the listing changed or failed while the question waited.
func TestRunsPruneRechecksAfterTheAnswer(t *testing.T) {
	for _, test := range []struct {
		change func(t *testing.T, dir, aside string)
		stderr string
	}{
		{func(t *testing.T, dir, _ string) { writeRecord(t, dir, older, deadPID, "completed") },
			"pi-worker: runs prune retry: selection changed\n"},
		{func(t *testing.T, dir, aside string) {
			if err := os.Rename(dir, aside); err != nil {
				t.Fatal(err)
			}
			writeFile(t, dir, "")
		}, "pi-worker: runs prune retry: list runs: "},
	} {
		cli, dir := pruneCLI(t)
		record := writeRecord(t, dir, oldest, deadPID, "completed")
		aside := filepath.Join(t.TempDir(), "aside")
		code, stdout, stderr := cli.runReader(t, []string{"runs", "prune", "--keep", "0"}, &onFirstRead{func() { test.change(t, dir, aside) }})
		if code != 9 || stdout != "" || !strings.Contains(stderr, test.stderr) {
			t.Errorf("runs prune = (%d, %q, %q), want exit 9 and %q", code, stdout, stderr, test.stderr)
		}
		if _, err := os.Stat(record); err != nil {
			record = filepath.Join(aside, filepath.Base(record))
		}
		requireExist(t, true, record)
	}
}

// TestRunsPruneNamesWhatItCannotDelete requires the other runs to go and the
// exit to be 9.
func TestRunsPruneNamesWhatItCannotDelete(t *testing.T) {
	cli, dir := pruneCLI(t)
	at, err := runlog.ParseRunID(oldest)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := snapshot.New(snapshot.Acceptance{RunID: oldest, AcceptedAt: at, Workspace: "/ws", ExecutionTimeout: time.Minute,
		Supervisor: snapshot.ProcessIdentity{PID: deadPID, CreateTime: 1}, Tasks: []run.Task{{Prompt: "go", Model: "acme/m-1"}}})
	if err != nil {
		t.Fatal(err)
	}
	store, err := snapshot.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := store.Create(snap)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	notes := filepath.Join(dir, oldest, "notes.txt")
	writeFile(t, notes, "mine")
	record := writeRecord(t, dir, older, deadPID, "completed")

	code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0", "--yes"}, "")
	if code != 9 || stdout != "deleted "+older+"\nkept 0 newest\n" || !strings.HasPrefix(stderr, "pi-worker: delete "+oldest+": refusing to delete") {
		t.Fatalf("runs prune = (%d, %q, %q)", code, stdout, stderr)
	}
	requireExist(t, false, record)
	requireExist(t, true, notes)
}

// cancelOnWrite cancels once what was written ends with when.
type cancelOnWrite struct {
	lockedBuffer
	when   string
	cancel context.CancelFunc
}

func (c *cancelOnWrite) Write(p []byte) (int, error) {
	n, err := c.lockedBuffer.Write(p)
	if c.when != "" && strings.HasSuffix(c.String(), c.when) {
		c.cancel()
	}
	return n, err
}

// silentlyCancelled reports a cancellation that Done never announces, so that
// an answer is taken first: the only sure way to reach the check after it.
type silentlyCancelled struct{ context.Context }

func (silentlyCancelled) Err() error { return context.Canceled }

// TestRunsPruneCancelled requires a cancelled prune to exit 9 and never to
// read as finished, whenever the cancel arrives.
func TestRunsPruneCancelled(t *testing.T) {
	type moment int
	const (
		atStart moment = iota
		atQuestion
		atAnswer
		atLastDelete
	)
	const bothDeleted = "deleted " + oldest + "\ndeleted " + older + "\n"
	for _, test := range []struct {
		name    string
		when    moment
		args    string
		records int
		stdout  string
	}{
		{name: "before the start", args: "--yes", records: 2},
		{name: "with nothing to delete", args: "--yes"},
		{name: "with nothing to delete, as JSON", args: "--yes --json",
			stdout: `{"schemaVersion":1,"deleted":[],"keptNewest":0,"keptRunning":[],"keptUnreadable":[]}` + "\n"},
		{name: "while the question waits", when: atQuestion, records: 2},
		{name: "as a refusal is given", when: atAnswer, records: 2},
		{name: "after the last delete", when: atLastDelete, args: "--yes", records: 2, stdout: bothDeleted},
	} {
		cli, dir := pruneCLI(t)
		var records []string
		for _, id := range []string{oldest, older}[:test.records] {
			records = append(records, writeRecord(t, dir, id, deadPID, "completed"))
		}
		ctx, cancel := context.WithCancel(context.Background())
		stdout, stderr := &cancelOnWrite{cancel: cancel}, &cancelOnWrite{cancel: cancel}
		var stdin io.Reader = strings.NewReader("n\n")
		switch test.when {
		case atStart:
			cancel()
		case atQuestion:
			// An answer that never comes.
			pipe, writer := io.Pipe()
			defer writer.Close()
			stdin, stderr.when = pipe, "[y/N] "
		case atAnswer:
			ctx = silentlyCancelled{ctx}
		case atLastDelete:
			stdout.when = bothDeleted
		}
		code := cli.execute(ctx, append([]string{"runs", "prune", "--keep", "0"}, strings.Fields(test.args)...), stdin, stdout, stderr)
		cancel()
		if code != 9 || stdout.String() != test.stdout || !strings.HasSuffix(stderr.String(), "pi-worker: runs prune cancelled\n") {
			t.Errorf("%s: (%d, %q, %q), want exit 9 and %q", test.name, code, stdout.String(), stderr.String(), test.stdout)
		}
		requireExist(t, test.when != atLastDelete, records...)
	}
}

// TestRunsWaitBound pins the default bound, which the usage document states,
// and that flags may come before the run id.
func TestRunsWaitBound(t *testing.T) {
	usage, err := os.ReadFile("../../docs/usage.md")
	if err != nil {
		t.Fatal(err)
	}
	requireContains(t, string(usage), "bound is `"+strings.TrimSuffix(defaultRunsWaitTimeout.String(), "0s")+"`")
	for _, test := range []struct {
		args string
		want time.Duration
	}{{"wait x", defaultRunsWaitTimeout}, {"wait --timeout=1m x", time.Minute}} {
		opts, err := parseRunsArgs(strings.Fields(test.args))
		if err != nil || opts.runID != "x" || opts.timeout != test.want {
			t.Errorf("parseRunsArgs(%q) = (%q, %v, %v), want the bound %v", test.args, opts.runID, opts.timeout, err, test.want)
		}
	}
}
