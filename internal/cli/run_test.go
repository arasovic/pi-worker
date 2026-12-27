package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/piversion"
	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// thinkingFallbackScript offers no max level, so that a worker asked for it
// takes high and warns.
func thinkingFallbackScript(hold time.Duration) *script.Script {
	s := heldScript("done", hold)
	respond := func(data string) []script.Step {
		return []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(data)}}}
	}
	s.TriggerSequences = map[string][][]script.Step{"get_state": {
		respond(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium","isStreaming":false}`),
		respond(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"high","isStreaming":false}`),
	}}
	s.Triggers["get_available_thinking_levels"] = respond(`{"levels":["off","medium","high"]}`)
	s.Triggers["set_thinking_level"] = respond("")
	return s
}

// TestRunWithEveryFlag drives one real run and checks that each flag arrived:
// what the worker was given, where it ran, what was verified and what the
// document reports.
func TestRunWithEveryFlag(t *testing.T) {
	cli := newTestCLI()
	repo := newGitWorkspace(t)
	manager := cli.useFakePi(t, thinkingFallbackScript(2*time.Second))
	data := filepath.Join(t.TempDir(), "material")
	writeFile(t, data, "carried material")
	meta := filepath.Join(t.TempDir(), "meta.json")
	t.Setenv("FAKEPI_META", meta)
	checkout := filepath.Join(repo, ".pi-worker", "worktrees", "probe")

	r := cli.startInFlight(context.Background(), []string{"run", "--json", "--model", "acme/m-1", "--thinking", "max",
		"--task", "work", "--writes", "allowed", "--data", data, "--verify", "test  -f stray.txt", "--worktree", "probe", "--timeout", "90s"})
	waitForPrompt(t)
	// The worker writes outside its declaration.
	writeFile(t, filepath.Join(checkout, "stray.txt"), "stray\n")
	code, stdout, stderr := r.finish(t, time.Minute)

	runID := runIDFromRunLine(t, stderr)
	want := "pi-worker: worktree " + checkout + " on branch run/probe\n" +
		"pi-worker: worker 1: requested thinking=max unavailable; continuing with nearest available thinking=high\n"
	if code != 4 || withoutRunLine(t, stderr) != want {
		t.Fatalf("run = (%d, %q, %q), want exit 4 and stderr %q", code, stdout, stderr, want)
	}
	document := requireKeys(t, decodeObject(t, stdout), "schemaVersion status outcome workers verification changes writes worktree")
	if document["outcome"] != "undeclared-writes" || fmt.Sprint(document["writes"]) != "map[undeclared:[stray.txt] undeclaredCount:1]" {
		t.Errorf("document = %s", stdout)
	}
	if got := fmt.Sprint(document["verification"]); got != "map[argv:[test -f stray.txt] exitCode:0]" {
		t.Errorf("verification = %s", got)
	}
	workers, _ := document["workers"].([]any)
	worker := requireKeys(t, workers[0], "model requestedThinkingLevel thinkingLevel thinkingFallback warning explanation status data acceptedAt startedAt finishedAt executionTimeout transcript")
	wantData := fmt.Sprintf("[map[byteCount:16 path:%s sha256:%x]]", data, sha256.Sum256([]byte("carried material")))
	if fmt.Sprint(worker["data"]) != wantData || worker["executionTimeout"] != "1m30s" {
		t.Errorf("worker = %v, want data %s", worker, wantData)
	}
	if strings.Contains(stdout, "carried material") {
		t.Error("the document holds the data content")
	}

	// The session is kept in the private directory of the run.
	sessions := filepath.Join(filepath.Dir(manager.DebugLogPath(runID)), "worker-1")
	if worker["transcript"] != filepath.Join(sessions, "fakepi-session.jsonl") {
		t.Errorf("transcript = %v, want it in %s", worker["transcript"], sessions)
	}
	if info, err := os.Stat(sessions); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("session directory = %v, %v, want mode 0700", info, err)
	}

	var started struct{ Cwd string }
	raw, err := os.ReadFile(meta)
	if err != nil || json.Unmarshal(raw, &started) != nil {
		t.Fatalf("read fake Pi meta: %v", err)
	}
	if cwd, err := filepath.EvalSymlinks(started.Cwd); err != nil || cwd != checkout {
		t.Errorf("Pi ran in %q (%v), want %q", started.Cwd, err, checkout)
	}
	if branch := gitRun(t, checkout, "branch", "--show-current"); branch != "run/probe" {
		t.Errorf("the checkout is on %q, want run/probe", branch)
	}
}

// TestRunPrintsWhatRunsWaitPrints requires `run` to render the stored run as
// `runs wait` does, on both streams and in the exit code.
func TestRunPrintsWhatRunsWaitPrints(t *testing.T) {
	for _, test := range []struct {
		verify string
		code   int
	}{{"true", 0}, {"false", 6}} {
		cli := newTestCLI()
		newGitWorkspace(t)
		cli.useFakePi(t, happyScript("done"))
		args := []string{"run", "--model", "acme/m-1", "--task", "go", "--verify", test.verify}

		code, stdout, stderr := cli.run(t, args, "")
		waitCode, waitStdout, waitStderr := cli.run(t, []string{"runs", "wait", runIDFromRunLine(t, stderr)}, "")
		if code != test.code || waitCode != code || waitStdout != stdout || waitStderr != withoutRunLine(t, stderr) {
			t.Errorf("run = (%d, %q, %q)\nruns wait = (%d, %q, %q)", code, stdout, stderr, waitCode, waitStdout, waitStderr)
		}

		code, stdout, stderr = cli.run(t, append(args, "--json"), "")
		waitCode, waitStdout, _ = cli.run(t, []string{"runs", "wait", runIDFromRunLine(t, stderr), "--json"}, "")
		stored := decodeObject(t, waitStdout)["result"]
		if code != test.code || waitCode != code || !reflect.DeepEqual(any(decodeObject(t, stdout)), stored) {
			t.Errorf("run --json = (%d, %q), want the stored result %v", code, stdout, stored)
		}
	}
}

// TestRunThreeTasks requires the workers to run at once after one version
// check, their debug lines to reach stderr by worker, and --no-transcript to
// keep no session.
func TestRunThreeTasks(t *testing.T) {
	cli := newTestCLI()
	newGitWorkspace(t)
	release := filepath.Join(t.TempDir(), "release")
	held := happyScript("done")
	held.Triggers["prompt"] = slices.Insert(held.Triggers["prompt"], 1, script.Step{WaitFile: release})
	manager := cli.useFakePi(t, held)
	probes := 0
	cli.env.probeVersion = func(context.Context) (string, error) {
		probes++
		if log := fakePiLog(t); log != "" {
			t.Errorf("a worker started before the version check: %s", log)
		}
		return piversion.VerifiedVersion, nil
	}

	r := cli.startInFlight(t.Context(), []string{"run", "--json", "--debug", "--no-transcript", "--model", "acme/m-1", "--task", "a", "--task", "b", "--task", "c"})
	waitUntil(t, time.Minute, "three workers prompted at once", func() bool { return fakePiRequestOrder(t) == "PPP" })
	writeFile(t, release, "")
	code, stdout, stderr := r.finish(t, time.Minute)
	if code != 0 || probes != 1 {
		t.Fatalf("run = (%d, %q, %q) with %d version checks, want 0 and 1", code, stdout, stderr, probes)
	}
	requireContains(t, stderr, "worker=1 phase=starting", "worker=2 phase=starting", "worker=3 status=completed")
	if strings.Contains(stderr, "debug log") || strings.Contains(stdout, "[pi-worker +") {
		t.Errorf("run = (%q, %q), want the lines themselves, on stderr only", stdout, stderr)
	}
	workers, _ := decodeObject(t, stdout)["workers"].([]any)
	if len(workers) != 3 || strings.Contains(stdout, `"transcript"`) {
		t.Errorf("document = %s, want three workers without a transcript", stdout)
	}
	requireExist(t, false, filepath.Join(filepath.Dir(manager.DebugLogPath(runIDFromRunLine(t, stderr))), "worker-1"))
}

// TestRunTakesTheWorkerLimitFromTheConfiguration proves that the limit and the
// admission directory beside the configuration reach the supervisor.
func TestRunTakesTheWorkerLimitFromTheConfiguration(t *testing.T) {
	cli := newTestCLI()
	newGitWorkspace(t)
	cli.useFakePi(t, heldScript("done", 500*time.Millisecond))
	configPath, _ := cli.env.configPath()
	writeFile(t, configPath, `{"schemaVersion":2,"maxModelWorkers":1}`)

	code, stdout, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--task", "a", "--task", "b"}, "")
	if code != 0 {
		t.Fatalf("run = (%d, %q, %q)", code, stdout, stderr)
	}
	if order := fakePiRequestOrder(t); order != "PAPA" {
		t.Errorf("request order = %q, want one worker at a time", order)
	}
	requireExist(t, true, filepath.Join(filepath.Dir(configPath), "admission"))
}

func TestRunCtrlCEndsTheWorkerAndStoresACancelledRun(t *testing.T) {
	cli := newTestCLI()
	newGitWorkspace(t)
	manager := cli.useFakePi(t, heldScript("done", time.Minute))
	pidFile := filepath.Join(t.TempDir(), "pi.pid")
	t.Setenv("FAKEPI_PIDFILE", pidFile)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := cli.startInFlight(ctx, []string{"run", "--json", "--model", "acme/m-1", "--task", "go"})
	waitForPrompt(t)
	piPID := readPIDFile(t, pidFile)
	cancel()

	code, stdout, stderr := r.finish(t, 30*time.Second)
	if code != 8 || decodeObject(t, stdout)["outcome"] != "cancelled" {
		t.Fatalf("run = (%d, %q, %q), want exit 8 and the cancelled run", code, stdout, stderr)
	}
	snap, err := manager.Status(runIDFromRunLine(t, stderr))
	if err != nil || !snap.Terminal || snap.Outcome == nil || *snap.Outcome != contracts.OutcomeCancelled {
		t.Fatalf("stored run = (%+v, %v), want it over and cancelled", snap, err)
	}
	waitForProcessGone(t, "fake Pi", piPID)
}

// A run whose time is spent or that is cancelled before it is accepted starts
// nothing, makes no worktree and does not say that it continues.
func TestRunEndedBeforeAcceptance(t *testing.T) {
	cli := newTestCLI()
	newGitWorkspace(t)
	cli.useFakePi(t, happyScript("done"))
	cli.env.probeVersion = func(ctx context.Context) (string, error) { return "", ctx.Err() }
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Minute))
	defer stop()
	for want, ctx := range map[int]context.Context{7: expired, 8: cancelled} {
		code, stdout, stderr := cli.runContext(t, ctx, []string{"run", "--json", "--model", "acme/m-1", "--task", "go", "--worktree", "probe"}, "")
		if code != want || stdout != "" || runLinePattern.MatchString(stderr) || strings.Contains(stderr, "continuing") || fakePiLog(t) != "" {
			t.Errorf("run = (%d, %q, %q), want exit %d, no run and no worker", code, stdout, stderr, want)
		}
	}
	requireExist(t, false, filepath.Join(".pi-worker", "worktrees", "probe"))
}

// TestRunThatCannotStart requires the reason on stderr, no document and no
// worker. A refusal the caller can change exits 2, without the usage.
func TestRunThatCannotStart(t *testing.T) {
	for _, test := range []struct {
		name   string
		extra  []string
		change func(*environment)
		code   int
		stderr string
	}{
		{name: "a worktree outside a repository", extra: []string{"--worktree", "probe"}, code: 2, stderr: "git"},
		{name: "a check that is not valid UTF-8", extra: []string{"--verify", "ls bad\xff.txt"}, code: 2, stderr: `not valid UTF-8: "bad\xff.txt"`},
		{name: "a platform without supervised runs", change: func(env *environment) { env.supportsRuns = func() bool { return false } },
			code: 9, stderr: "pi-worker: run is not supported on this platform\n"},
		{name: "no records directory", change: func(env *environment) { env.recordsDir = func() (string, error) { return "", errors.New("no home") } },
			code: 9, stderr: "pi-worker: determine records directory: no home\n"},
		{name: "no manager", change: func(env *environment) {
			env.newManager = func(string, string, string, int) (*background.Manager, error) { return nil, errors.New("no admission") }
		}, code: 9, stderr: "pi-worker: no admission\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cli := newTestCLI()
			cli.useFakePi(t, happyScript("done"))
			t.Chdir(t.TempDir())
			if test.change != nil {
				test.change(&cli.env)
			}
			code, stdout, stderr := cli.run(t, append([]string{"run", "--json", "--model", "acme/m-1", "--task", "go"}, test.extra...), "")
			if code != test.code || stdout != "" || !strings.Contains(stderr, test.stderr) || strings.Contains(stderr, "usage:") || fakePiLog(t) != "" {
				t.Fatalf("run = (%d, %q, %q), want exit %d and %q", code, stdout, stderr, test.code, test.stderr)
			}
		})
	}
}

// TestRunResultTooLargeToStore is issue #510: three 6 MiB answers make a
// snapshot above the 32 MiB read limit. The answers are dropped, so that the
// run stays readable.
func TestRunResultTooLargeToStore(t *testing.T) {
	answer := strings.Repeat("x", 6<<20)
	for _, test := range []struct {
		name, verify string
		code         int
		outcome      contracts.Outcome
	}{
		{"a completed run becomes an internal error", "true", 9, contracts.OutcomeInternalError},
		{"an earlier failure keeps its outcome", "false", 6, contracts.OutcomeVerificationFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			cli := newTestCLI()
			newGitWorkspace(t)
			manager := cli.useFakePi(t, happyScript(answer))
			code, stdout, stderr := cli.run(t, []string{"run", "--json", "--model", "acme/m-1", "--task", "a", "--task", "b", "--task", "c", "--verify", test.verify}, "")
			requireContains(t, stderr, "result too large to store")
			if code != test.code || decodeObject(t, stdout)["outcome"] != string(test.outcome) || strings.Contains(stdout, answer[:100]) {
				t.Fatalf("run = (%d, %.300q, %q), want exit %d without the answers", code, stdout, stderr, test.code)
			}
			runID := runIDFromRunLine(t, stderr)
			info, err := os.Stat(filepath.Join(filepath.Dir(manager.DebugLogPath(runID)), "snapshot.json"))
			if err != nil || info.Size() > 32<<20 {
				t.Fatalf("snapshot = %v, %v, want at most 32 MiB", info, err)
			}
			if code, stdout, _ := cli.run(t, []string{"runs", "status", runID, "--json"}, ""); code != test.code || decodeObject(t, stdout)["outcome"] != string(test.outcome) {
				t.Fatalf("runs status = %d, want %d", code, test.code)
			}
		})
	}
}
