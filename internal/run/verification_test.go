package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
)

// helperCheck returns the argv of a check that prints its directory, or the
// given number of numbered lines, and exits with code.
func helperCheck(t *testing.T, code, lines int) []string {
	t.Helper()
	t.Setenv("PI_WORKER_VERIFY_HELPER", "1")
	t.Setenv("PI_WORKER_VERIFY_EXIT", strconv.Itoa(code))
	t.Setenv("PI_WORKER_VERIFY_LINES", strconv.Itoa(lines))
	return []string{os.Args[0], "-test.run=^TestVerifyHelperProcess$"}
}

func numberedLines(count int) string {
	var b strings.Builder
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&b, "line-%06d\n", i)
	}
	return b.String()
}

func TestVerifyHelperProcess(t *testing.T) {
	if os.Getenv("PI_WORKER_VERIFY_HELPER") != "1" {
		return
	}
	lines, _ := strconv.Atoi(os.Getenv("PI_WORKER_VERIFY_LINES"))
	if lines == 0 {
		cwd, _ := os.Getwd()
		fmt.Fprintf(os.Stderr, "cwd=%s\n", cwd)
	}
	os.Stdout.WriteString(numberedLines(lines))
	code, _ := strconv.Atoi(os.Getenv("PI_WORKER_VERIFY_EXIT"))
	os.Exit(code)
}

func TestDefaultVerifierShortOutput(t *testing.T) {
	workspace := t.TempDir()
	for _, code := range []int{0, 3} {
		argv := helperCheck(t, code, 0)

		got, err := NewDefaultVerifier().Verify(context.Background(), workspace, argv)

		want := Verification{Argv: argv, ExitCode: code}
		if code != 0 {
			want.Output = "cwd=" + workspace + "\n"
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("exit %d: %+v, %v, want %+v", code, got, err, want)
		}
	}
	passed, err := json.Marshal(Verification{Argv: []string{"x"}})
	if err != nil || string(passed) != `{"argv":["x"],"exitCode":0}` {
		t.Errorf("passing check = %s, %v", passed, err)
	}
	if _, err := NewDefaultVerifier().Verify(context.Background(), workspace, []string{"pi-worker-no-such-command"}); err == nil {
		t.Error("a command that cannot start gave no error")
	}
}

// excerpt is what a result carries of a long output.
func excerpt(output string) string {
	return fmt.Sprintf("%s\n[... %d bytes elided ...]\n%s", output[:verifyHeadBytes],
		len(output)-verifyHeadBytes-verifyTailBytes, output[len(output)-verifyTailBytes:])
}

func TestDefaultVerifierLongOutputKeepsBothEndsAndLogsAll(t *testing.T) {
	const lines = 200_000 // 2.4 MB
	argv := helperCheck(t, 3, lines)
	full := numberedLines(lines)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	got, err := NewDefaultVerifier().Verify(context.Background(), t.TempDir(), argv)

	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(got.LogFile) })
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > uint64(len(full))/2 {
		t.Errorf("allocated %d bytes for %d bytes of output", allocated, len(full))
	}
	if got.ExitCode != 3 || !got.Truncated || got.Output != excerpt(full) {
		t.Errorf("exit %d, truncated %v, output:\n%s", got.ExitCode, got.Truncated, got.Output)
	}
	if ok, _ := filepath.Match("pi-worker-verify-*.log", filepath.Base(got.LogFile)); !ok {
		t.Errorf("log file = %q", got.LogFile)
	}
	if logged, err := os.ReadFile(got.LogFile); err != nil || string(logged) != full {
		t.Errorf("log holds %d bytes, %v, want the whole output of %d", len(logged), err, len(full))
	}
}

func TestDefaultVerifierWithoutALogKeepsTheExcerpt(t *testing.T) {
	const lines = 1000
	argv := helperCheck(t, 3, lines)
	workspace := t.TempDir()
	t.Setenv("TMPDIR", filepath.Join(workspace, "missing"))

	got, err := NewDefaultVerifier().Verify(context.Background(), workspace, argv)

	if err != nil || got.ExitCode != 3 || !got.Truncated || got.LogFile != "" || got.Output != excerpt(numberedLines(lines)) {
		t.Errorf("verification = %+v, %v", got, err)
	}
}

func TestVerifyOutputDropsAPartialLog(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "verify-*.log")
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	output := &verifyOutput{log: file} // closing it again fails

	if got := output.keepLog(); got != "" {
		t.Errorf("keepLog = %q after a failed close, want none", got)
	}
	output.discardLog()
	if _, err := os.Stat(file.Name()); !os.IsNotExist(err) {
		t.Errorf("partial log: %v, want it removed", err)
	}
}

func TestVerifyExcerptKeepsCharactersWhole(t *testing.T) {
	const mark = "\u2713" // 3 bytes, straddling each cut
	head := strings.Repeat("a", verifyHeadBytes-2)
	tail := strings.Repeat("z", verifyTailBytes-2)
	var output verifyOutput
	t.Cleanup(output.discardLog)
	output.Write([]byte(head + mark + "1234567" + mark + tail))

	got := output.String()

	if want := head + "\n[... 13 bytes elided ...]\n" + tail; got != want || !utf8.ValidString(got) {
		t.Errorf("excerpt = %q, want %q", got, want)
	}
}

// A process the check leaves behind holds the output pipe open.
func TestDefaultVerifierDoesNotWaitForLeftBehindProcesses(t *testing.T) {
	verifier := &defaultVerifier{waitDelay: 100 * time.Millisecond}
	for _, test := range []struct {
		script string
		want   error
	}{
		{"sleep 10 & exit 0", nil},
		{"sleep 10 & sleep 10", context.DeadlineExceeded},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		started := time.Now()

		got, err := verifier.Verify(ctx, t.TempDir(), []string{"sh", "-c", test.script})

		if !errors.Is(err, test.want) || got.ExitCode != 0 || time.Since(started) > 3*time.Second {
			t.Errorf("%q: exit %d, %v after %v, want %v", test.script, got.ExitCode, err, time.Since(started), test.want)
		}
	}
}

func TestRunVerifiesACompletedRunOnce(t *testing.T) {
	var returned time.Time
	var workerDeadline, verifyDeadline time.Time
	calls := 0
	worker := workerFunc(func(ctx context.Context, req pi.WorkerRequest) pi.WorkerResult {
		workerDeadline, _ = ctx.Deadline()
		time.Sleep(10 * time.Millisecond)
		returned = time.Now()
		return completed(req)
	})
	req := validRequest("a")
	req.Verify = []string{"go", "test", "./..."}
	want := Verification{Argv: req.Verify, ExitCode: 1, Output: "no"}
	verifier := verifierFunc(func(ctx context.Context, dir string, argv []string) (Verification, error) {
		calls++
		verifyDeadline, _ = ctx.Deadline()
		if dir != req.Workspace || !reflect.DeepEqual(argv, req.Verify) {
			t.Errorf("verify(%q, %q), want the workspace and the command of the request", dir, argv)
		}
		return want, nil
	})

	result, err := runAdmitted(t, context.Background(), worker, req, WithVerifier(verifier))

	if err != nil || calls != 1 || result.Status != contracts.RunCompleted || !reflect.DeepEqual(result.Verification, &want) {
		t.Errorf("%d calls, status %q, verification %+v, %v", calls, result.Status, result.Verification, err)
	}
	// Verification gets a time limit of its own, not what the worker left over.
	if verifyDeadline.Before(returned.Add(time.Hour)) || !verifyDeadline.After(workerDeadline) {
		t.Errorf("verify deadline = %v, worker deadline = %v", verifyDeadline, workerDeadline)
	}
}

func TestRunSkipsVerification(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	command := []string{"check"}
	for _, test := range []struct {
		name   string
		ctx    context.Context
		second pi.Status
		verify []string
		none   bool // no verifier is configured
	}{
		{name: "partial run", second: pi.StatusFailed, verify: command},
		{name: "cancelled run", ctx: cancelled, verify: command},
		{name: "no command"},
		{name: "no verifier", verify: command, none: true},
	} {
		worker := workerFunc(func(_ context.Context, req pi.WorkerRequest) pi.WorkerResult {
			result := completed(req)
			if req.WorkerID == 2 && test.second != "" {
				result.Status = test.second
			}
			return result
		})
		var options []Option
		if !test.none {
			options = append(options, WithVerifier(verifierFunc(func(context.Context, string, []string) (Verification, error) {
				t.Errorf("%s: verification ran", test.name)
				return Verification{}, nil
			})))
		}
		ctx := test.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		req := validRequest("a", "b")
		req.Verify = test.verify

		result, err := runAdmitted(t, ctx, worker, req, options...)

		data, marshalErr := json.Marshal(result)
		if err != nil || marshalErr != nil || strings.Contains(string(data), `"verification"`) {
			t.Errorf("%s: %s, %v", test.name, data, err)
		}
	}
}

func TestRunReportsAVerificationItCouldNotFinish(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	verifier := verifierFunc(func(verifyCtx context.Context, _ string, _ []string) (Verification, error) {
		cancel() // the check must end with the run
		return Verification{}, fmt.Errorf("interrupted: %w", verifyCtx.Err())
	})
	req := validRequest("a")
	req.Verify = []string{"check"}

	result, err := runAdmitted(t, ctx, succeed, req, WithVerifier(verifier))

	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "verification: ") {
		t.Errorf("error = %v, want the cancelled verification", err)
	}
	if result.Status != contracts.RunCompleted || result.Verification != nil {
		t.Errorf("status = %q, verification %+v, want the completed run without one", result.Status, result.Verification)
	}
}
