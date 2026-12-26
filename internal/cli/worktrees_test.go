package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/worktree"
)

const ignoredFilesNotice = "files git ignores in this checkout (for example build output, dependencies or local environment files) are deleted with it\n"

var probeWorktree = worktree.Entry{Name: "probe", Path: "/work/probe", Branch: "run/probe", Merged: true}

var unfinishedWorktree = worktree.Entry{Name: "probe", Path: "/work/probe", Branch: "run/probe", Problem: `git says "locked"`}

// probeQuestion is all a removal of probeWorktree writes before the answer.
const probeQuestion = "NAME     PATH           BRANCH       DIRTY    MERGED\n" +
	"probe    /work/probe    run/probe    false    true\n" + ignoredFilesNotice +
	`remove worktree "probe" on branch "run/probe" at "/work/probe"? [y/N] `

func (cli *testCLI) useWorktrees(err error, entries ...worktree.Entry) {
	cli.env.worktrees = func(context.Context, string) ([]worktree.Entry, error) { return entries, err }
}

func TestWorktreesList(t *testing.T) {
	entries := []worktree.Entry{
		{Name: "alpha", Path: "/a repo/alpha", Branch: "run/alpha", Merged: true},
		{Name: "bravo", Path: "/a repo/bravo", Branch: "run/bravo", Dirty: true},
	}
	const unfinished = "pi-worker: worktree \"probe\" is not listed: git says \"locked\"\n"
	for _, test := range []struct {
		args    string
		entries []worktree.Entry
		err     error
		code    int
		stdout  string
		stderr  string
	}{
		{args: "worktrees list", entries: entries, stdout: "NAME     PATH             BRANCH       DIRTY    MERGED\n" +
			"alpha    /a repo/alpha    run/alpha    false    true\n" +
			"bravo    /a repo/bravo    run/bravo    true     false\n"},
		{args: "worktrees list --json", entries: entries, stdout: `{"schemaVersion":1,"worktrees":[` +
			`{"name":"alpha","path":"/a repo/alpha","branch":"run/alpha","dirty":false,"merged":true},` +
			`{"name":"bravo","path":"/a repo/bravo","branch":"run/bravo","dirty":true,"merged":false}]}` + "\n"},
		{args: "worktrees list", stdout: "no managed worktrees\n"},
		{args: "worktrees list --json", stdout: `{"schemaVersion":1,"worktrees":[]}` + "\n"},
		{args: "worktrees list", entries: []worktree.Entry{unfinishedWorktree}, stdout: "no managed worktrees\n", stderr: unfinished},
		{args: "worktrees list --json", entries: []worktree.Entry{unfinishedWorktree}, stdout: `{"schemaVersion":1,"worktrees":[]}` + "\n", stderr: unfinished},
		{args: "worktrees list", err: errors.New("git failed"), code: 9, stderr: "pi-worker: list worktrees: git failed\n"},
	} {
		cli := newTestCLI()
		cli.useWorktrees(test.err, test.entries...)
		code, stdout, stderr := cli.run(t, strings.Fields(test.args), "")
		if code != test.code || stdout != test.stdout || stderr != test.stderr {
			t.Errorf("%s = (%d, %q, %q), want (%d, %q, %q)", test.args, code, stdout, stderr, test.code, test.stdout, test.stderr)
		}
	}
}

// TestWorktreesOnARepository proves that both commands reach the repository
// around the current directory, whose path may hold a space.
func TestWorktreesOnARepository(t *testing.T) {
	cli := newTestCLI()
	repo := newGitWorkspaceAt(t, filepath.Join(t.TempDir(), "a repo"))
	prepared, err := worktree.Prepare(context.Background(), repo, "probe")
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ args, stdout string }{
		{"worktrees list --json", fmt.Sprintf(`{"schemaVersion":1,"worktrees":[{"name":"probe","path":%q,"branch":"run/probe","dirty":false,"merged":true}]}`, prepared.Path)},
		{"worktrees remove probe --yes --json", fmt.Sprintf(`{"schemaVersion":1,"removed":{"name":"probe","path":%q,"branch":"run/probe"}}`, prepared.Path)},
	} {
		code, stdout, stderr := cli.run(t, strings.Fields(step.args), "")
		if code != 0 || stdout != step.stdout+"\n" || stderr != "" {
			t.Fatalf("%s = (%d, %q, %q), want %s", step.args, code, stdout, stderr, step.stdout)
		}
	}
	requireExist(t, false, prepared.Path)
	if branch := gitRun(t, repo, "branch", "--list", "run/probe"); branch != "" {
		t.Errorf("branch %q survived the removal", branch)
	}
}

// dirtyingReader changes the checkout while the question waits, then says yes.
type dirtyingReader struct {
	t    *testing.T
	file string
}

func (r dirtyingReader) Read(p []byte) (int, error) {
	writeFile(r.t, r.file, "changed during the question\n")
	return copy(p, "y\n"), io.EOF
}

func TestWorktreesRemoveAfterTheQuestion(t *testing.T) {
	cli := newTestCLI()
	cli.useTerminal(true)
	repo := newGitWorkspace(t)
	prepared, err := worktree.Prepare(context.Background(), repo, "probe")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"worktrees", "remove", "probe"}
	column := len(prepared.Path) + 4
	question := fmt.Sprintf("NAME     %-*sBRANCH       DIRTY    MERGED\nprobe    %-*srun/probe    false    true\n", column, "PATH", column, prepared.Path) +
		ignoredFilesNotice + fmt.Sprintf(`remove worktree "probe" on branch "run/probe" at %q? [y/N] `, prepared.Path)

	code, stdout, stderr := cli.runReader(t, args, dirtyingReader{t, filepath.Join(prepared.Path, "file.txt")})
	if changed := question + `pi-worker: worktree "probe" changed: retry` + "\n"; code != 9 || stdout != "" || stderr != changed {
		t.Errorf("checkout changed during the question = (%d, %q, %q), want (9, \"\", %q)", code, stdout, stderr, changed)
	}
	requireExist(t, true, prepared.Path)

	gitRun(t, prepared.Path, "checkout", "-q", "file.txt")
	code, stdout, stderr = cli.run(t, args, "YES\n")
	if code != 0 || stdout != `removed worktree "probe" on branch "run/probe"`+"\n" || stderr != question {
		t.Errorf("confirmed removal = (%d, %q, %q), want exit 0 after %q", code, stdout, stderr, question)
	}
	requireExist(t, false, prepared.Path)
}

func TestWorktreesRemoveDeclined(t *testing.T) {
	cli := newTestCLI()
	cli.useTerminal(true)
	cli.useWorktrees(nil, probeWorktree)
	// A removal that went ahead would fail, since there is no such checkout.
	for _, stdin := range []io.Reader{strings.NewReader("n\n"), strings.NewReader(""), &unreadableInput{}} {
		code, stdout, stderr := cli.runReader(t, []string{"worktrees", "remove", "probe"}, stdin)
		if code != 0 || stdout != "nothing removed\n" || stderr != probeQuestion {
			t.Errorf("declined removal = (%d, %q, %q), want nothing removed after %q", code, stdout, stderr, probeQuestion)
		}
	}
}

func TestWorktreesRemoveRefusals(t *testing.T) {
	dirty, unmerged, current, inUse, atRisk := probeWorktree, probeWorktree, probeWorktree, probeWorktree, probeWorktree
	dirty.Dirty, unmerged.Merged, current.Path, inUse.Path = true, false, t.TempDir(), t.TempDir()
	atRisk.Path = newGitWorkspace(t)
	gitRun(t, atRisk.Path, "-c", "protocol.file.allow=always", "submodule", "add", "-q", newGitWorkspace(t), "lib")
	gitRun(t, filepath.Join(atRisk.Path, "lib"), "rm", "-q", "file.txt")
	t.Chdir(current.Path)
	records := t.TempDir()
	writeRecordOf(t, records, inUse.Path, newer, os.Getpid(), "")
	writeRecordOf(t, records, inUse.Path, older, deadPID, "completed")
	for _, test := range []struct {
		name   string
		entry  worktree.Entry
		stderr string
	}{
		{"ghost", probeWorktree, `pi-worker: worktree "ghost" not found`},
		{"probe", dirty, `pi-worker: refuse to remove worktree "probe": checkout is dirty`},
		{"probe", unmerged, `pi-worker: refuse to remove worktree "probe": branch "run/probe" is not merged`},
		{"probe", unfinishedWorktree, `pi-worker: refuse to remove worktree "probe": git says "locked"`},
		{"probe", current, `pi-worker: refuse to remove worktree "probe": the current directory is in it`},
		{"probe", atRisk, `pi-worker: refuse to remove worktree "probe": submodule "lib" has changes or commits that are nowhere else`},
		{"probe", inUse, `pi-worker: refuse to remove worktree "probe": run ` + newer + " is still running in it"},
	} {
		// On a terminal, so that a refusal that came late would ask first.
		cli := newTestCLI()
		cli.useTerminal(true)
		cli.useRecordsDir(t, records)
		cli.useWorktrees(nil, test.entry)
		code, stdout, stderr := cli.run(t, []string{"worktrees", "remove", test.name}, "y\n")
		if code != 2 || stdout != "" || stderr != test.stderr+"\n" {
			t.Errorf("remove %s = (%d, %q, %q), want (2, \"\", %q)", test.name, code, stdout, stderr, test.stderr)
		}
	}

	cli := newTestCLI()
	cli.env.worktrees = func(context.Context, string) ([]worktree.Entry, error) {
		t.Error("a removal that cannot ask listed the worktrees")
		return nil, nil
	}
	const needsYes = "pi-worker: worktrees remove needs --yes when it cannot ask\n"
	for _, args := range []string{"worktrees remove probe", "worktrees remove probe --json"} {
		// --json cannot ask even on a terminal.
		cli.useTerminal(strings.HasSuffix(args, "--json"))
		code, stdout, stderr := cli.run(t, strings.Fields(args), "y\n")
		if code != 2 || stdout != "" || stderr != needsYes {
			t.Errorf("%s = (%d, %q, %q), want (2, \"\", %q)", args, code, stdout, stderr, needsYes)
		}
	}
}

func TestWorktreesRemoveCancelled(t *testing.T) {
	const cancelled = "pi-worker: worktrees remove cancelled\n"
	cli := newTestCLI()
	cli.useTerminal(true)
	cli.useWorktrees(nil, probeWorktree)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdin, answers := io.Pipe()
	defer answers.Close()
	var stdout bytes.Buffer
	var stderr lockedBuffer
	done := make(chan int, 1)
	go func() { done <- cli.execute(ctx, []string{"worktrees", "remove", "probe"}, stdin, &stdout, &stderr) }()
	waitUntil(t, 10*time.Second, "the question", func() bool { return stderr.String() == probeQuestion })
	cancel()
	select {
	case code := <-done:
		if code != 9 || stdout.String() != "" || stderr.String() != probeQuestion+cancelled {
			t.Errorf("cancelled at the question = (%d, %q, %q), want exit 9 and %q", code, stdout.String(), stderr.String(), cancelled)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the removal did not return while its question waited")
	}

	code, out, errOut := cli.runContext(t, ctx, []string{"worktrees", "remove", "probe", "--yes"}, "")
	if code != 9 || out != "" || errOut != cancelled {
		t.Errorf("cancelled with --yes = (%d, %q, %q), want (9, \"\", %q)", code, out, errOut, cancelled)
	}
}
