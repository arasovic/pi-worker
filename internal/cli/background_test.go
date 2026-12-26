package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// TestBackgroundRun follows one detached run through every runs command until
// it is pruned.
func TestBackgroundRun(t *testing.T) {
	cli := newTestCLI()
	newGitWorkspace(t)
	manager := cli.useFakePi(t, heldScript("done", 2*time.Second))

	code, stdout, stderr := cli.run(t, []string{"run", "--background", "--json", "--debug", "--model", "acme/m-1", "--task", "the prompt"}, "")
	accepted := requireKeys(t, decodeObject(t, stdout), "acceptedAt runId schemaVersion state supervisor terminal updatedAt workers workspace")
	runID, _ := accepted["runId"].(string)
	if code != 0 || stderr != "pi-worker: debug log "+manager.DebugLogPath(runID)+"\n" {
		t.Fatalf("run = (%d, %q, %q)", code, stdout, stderr)
	}
	// The caller sent the prompt, so the accepted document leaves it out.
	if strings.Contains(stdout, "the prompt") {
		t.Errorf("accepted document repeats the prompt: %s", stdout)
	}

	code, stdout, stderr = cli.run(t, []string{"runs", "status", runID, "--json"}, "")
	if code != 0 || stderr != "" || decodeObject(t, stdout)["terminal"] != false || !strings.Contains(stdout, `"prompt":"the prompt"`) {
		t.Fatalf("runs status in flight = (%d, %q, %q), want 0 and the stored prompt", code, stdout, stderr)
	}
	code, stdout, stderr = cli.run(t, []string{"runs", "wait", runID, "--timeout", "1ms", "--json"}, "")
	note := "pi-worker: runs wait " + runID + " ran out after 1ms; the run is still going and was not cancelled or touched\n"
	if code != 7 || stderr != note || decodeObject(t, stdout)["terminal"] != false {
		t.Fatalf("runs wait past its bound = (%d, %q, %q)", code, stdout, stderr)
	}

	code, stdout, stderr = cli.run(t, []string{"runs", "wait", runID, "--debug", "--timeout", "1m"}, "")
	requireContains(t, stderr, "worker=1 phase=starting", "worker=1 status=completed")
	if code != 0 || !strings.HasPrefix(stdout, "worker 1 [model=acme/m-1 thinking=medium]: done\n") || !strings.HasSuffix(stdout, "outcome=completed\n") {
		t.Fatalf("runs wait = (%d, %q, %q)", code, stdout, stderr)
	}

	runDir := filepath.Dir(manager.DebugLogPath(runID))
	file, err := os.ReadFile(filepath.Join(runDir, "snapshot.json"))
	var stored map[string]any
	if err != nil || json.Unmarshal(file, &stored) != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	code, stdout, stderr = cli.run(t, []string{"runs", "status", runID, "--json"}, "")
	if code != 0 || stderr != "" || !reflect.DeepEqual(decodeObject(t, stdout), stored) {
		t.Fatalf("runs status = (%d, %q, %q), want the stored snapshot", code, stdout, stderr)
	}
	code, stdout, stderr = cli.run(t, []string{"runs", "cancel", runID}, "")
	if code != 0 || stderr != "" || !strings.HasSuffix(stdout, "outcome=completed\n") {
		t.Fatalf("runs cancel of a finished run = (%d, %q, %q)", code, stdout, stderr)
	}
	code, stdout, _ = cli.run(t, []string{"runs", "list", "--json"}, "")
	if code != 0 || strings.Count(stdout, runID+`",`) != 1 {
		t.Fatalf("runs list = (%d, %q), want the run once", code, stdout)
	}

	// The supervisor lets go of the run shortly after its last write.
	waitUntil(t, 10*time.Second, "a free owner lock", func() bool { return runlog.ProbeOwnerLock(runDir) == runlog.LockFree })
	code, stdout, stderr = cli.run(t, []string{"runs", "prune", "--keep", "0", "--yes"}, "")
	if code != 0 || stdout != "deleted "+runID+"\nkept 0 newest\n" {
		t.Fatalf("runs prune = (%d, %q, %q)", code, stdout, stderr)
	}
	requireExist(t, false, runDir)
}

// TestIndexOfAHook requires that only a run this command waits for gets the
// index of the git command whose hook started it.
func TestIndexOfAHook(t *testing.T) {
	cli := newTestCLI()
	index := filepath.Join(newGitWorkspace(t), ".git", "index")
	cli.useFakePi(t, happyScript("done"))
	t.Setenv("GIT_INDEX_FILE", index)
	t.Setenv("FAKEPI_ENV", "GIT_INDEX_FILE")
	for _, test := range []struct{ flags, want string }{{"--json", index}, {"--json --background", ""}} {
		meta := filepath.Join(t.TempDir(), "meta.json")
		t.Setenv("FAKEPI_META", meta)
		args := append([]string{"run", "--model", "acme/m-1", "--task", "go"}, strings.Fields(test.flags)...)
		code, stdout, stderr := cli.run(t, args, "")
		if runID, detached := decodeObject(t, stdout)["runId"].(string); detached {
			code, _, stderr = cli.run(t, []string{"runs", "wait", runID}, "")
		}
		if code != 0 {
			t.Fatalf("run %s = (%d, %q, %q)", test.flags, code, stdout, stderr)
		}
		var started struct{ Env map[string]string }
		raw, err := os.ReadFile(meta)
		if err != nil || json.Unmarshal(raw, &started) != nil {
			t.Fatalf("read fake Pi meta: %v", err)
		}
		if got := started.Env["GIT_INDEX_FILE"]; got != test.want {
			t.Errorf("run %s: the worker got the index %q, want %q", test.flags, got, test.want)
		}
	}
}

// TestBackgroundRunCancelled requires that only `runs cancel` stops a detached
// run: an interrupted wait leaves it going.
func TestBackgroundRunCancelled(t *testing.T) {
	cli := newTestCLI()
	newGitWorkspace(t)
	manager := cli.useFakePi(t, heldScript("never finished", time.Minute))

	code, stdout, stderr := cli.run(t, []string{"run", "--background", "--no-transcript", "--model", "acme/m-1", "--task", "a", "--task", "b"}, "")
	const warning = "pi-worker: warning: 2 workers share the writable current workspace; tasks must use disjoint files\n"
	runID, rest, _ := strings.Cut(strings.TrimPrefix(stdout, "run "), " ")
	if code != 0 || rest != "accepted with 2 worker(s); it continues in the background\n" || stderr != warning {
		t.Fatalf("run = (%d, %q, %q)", code, stdout, stderr)
	}

	ended, cancel := context.WithCancel(context.Background())
	cancel()
	code, stdout, stderr = cli.runContext(t, ended, []string{"runs", "wait", runID}, "")
	if code != 8 || stdout != "" || stderr != "pi-worker: runs wait "+runID+" cancelled\n" {
		t.Fatalf("interrupted runs wait = (%d, %q, %q)", code, stdout, stderr)
	}

	code, stdout, stderr = cli.run(t, []string{"runs", "cancel", runID}, "")
	note := "pi-worker: runs cancel " + runID + " stop requested; the run reports cancelled once it has finished stopping — runs wait follows it\n"
	if code != 0 || stderr != note || !strings.Contains(stdout, runID) || strings.Contains(stdout, "outcome=") {
		t.Fatalf("runs cancel = (%d, %q, %q)", code, stdout, stderr)
	}
	code, stdout, stderr = cli.run(t, []string{"runs", "wait", runID, "--timeout", "1m"}, "")
	if code != 8 || !strings.HasSuffix(stdout, "outcome=cancelled\n") {
		t.Fatalf("runs wait = (%d, %q, %q), want the cancelled run", code, stdout, stderr)
	}
	requireExist(t, false, filepath.Join(filepath.Dir(manager.DebugLogPath(runID)), "worker-1"))
}

// TestBackgroundRunCancelledAsItWasAccepted requires that a cancel which finds
// the run already accepted cancels it and reports it: saying "accepted" would
// leave it going unnoticed.
func TestBackgroundRunCancelledAsItWasAccepted(t *testing.T) {
	cli := newTestCLI()
	newGitWorkspace(t)
	cli.useFakePi(t, heldScript("never finished", time.Minute))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cli.env.accepted = cancel

	code, stdout, stderr := cli.runContext(t, ctx, []string{"run", "--background", "--json", "--model", "acme/m-1", "--task", "go"}, "")
	if code != 8 || decodeObject(t, stdout)["outcome"] != "cancelled" {
		t.Fatalf("run = (%d, %q, %q), want exit 8 and the cancelled run", code, stdout, stderr)
	}
}

// TestRunsCommandsThatCannotAnswer covers status, wait and cancel without a run
// to report.
func TestRunsCommandsThatCannotAnswer(t *testing.T) {
	dir := t.TempDir()
	const bare = "20260830T101500Z-2"
	if err := os.Mkdir(filepath.Join(dir, bare), 0o700); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, broken, "{")
	for _, command := range [][]string{{"status"}, {"wait", "--timeout", "1ns"}, {"cancel"}} {
		for _, test := range []struct {
			name, id, config string
			unsupported      bool
			code             int
			stderr           string
		}{
			{name: "not an id", id: "x", code: 2, stderr: `pi-worker: unknown run "x": no background run is recorded under that identity` + "\n"},
			{name: "no such run", id: "20260830T101500Z-1", code: 2, stderr: `pi-worker: unknown run "20260830T101500Z-1": no background run is recorded under that identity` + "\n"},
			{name: "a directory without a snapshot", id: bare, code: 9, stderr: "pi-worker: load snapshot (" + bare + "): "},
			{name: "a broken configuration", id: bare, config: broken, code: 9, stderr: "pi-worker: load config " + broken + ": "},
			{name: "an unsupported platform", id: bare, unsupported: true, code: 9, stderr: "pi-worker: background runs are not supported on this platform\n"},
		} {
			cli := newTestCLI()
			cli.useRecordsDir(t, dir)
			cli.env.supportsRuns = func() bool { return !test.unsupported }
			if test.config != "" {
				cli.useConfigPath(test.config)
			}
			args := append([]string{"runs", command[0], test.id, "--json"}, command[1:]...)
			code, stdout, stderr := cli.run(t, args, "")
			if code != test.code || stdout != "" || !strings.HasPrefix(stderr, test.stderr) || strings.Count(stderr, "\n") != 1 {
				t.Errorf("%s: %q = (%d, %q, %q), want exit %d and %q", test.name, args, code, stdout, stderr, test.code, test.stderr)
			}
		}
	}
}
