package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/piversion"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// warningsOf returns what a run prints before its start, which fails here: no
// supervisor or worker is needed to see the warnings. A detached run prints the
// same ones on every platform.
func warningsOf(t *testing.T, cli *testCLI, args ...string) string {
	t.Helper()
	cli.env.roleExecutable = filepath.Join(t.TempDir(), "no-supervisor")
	code, stdout, stderr := cli.run(t, append([]string{"run", "--background", "--model", "acme/m-1"}, args...), "")
	warnings, _, found := strings.Cut(stderr, "pi-worker: start ")
	if code == 0 || stdout != "" || !found {
		t.Fatalf("run = (%d, %q, %q), want a failed start", code, stdout, stderr)
	}
	return warnings
}

func TestRunWarnsAboutThePiVersion(t *testing.T) {
	const prefix, unverifiable = "pi-worker: warning: Pi version ", "pi-worker: warning: Pi version could not be verified; continuing\n"
	probe := func(output string, err error) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return output, err }
	}
	cases := []struct {
		name  string
		probe func(context.Context) (string, error)
		want  string
	}{
		{"verified", probe(piversion.VerifiedVersion, nil), ""},
		{"unverified", probe("0.0.1", nil), prefix + "0.0.1 is unverified; verified version is " + piversion.VerifiedVersion + "; continuing\n"},
		{"not a version", probe("secret-token", nil), prefix + "output could not be verified; continuing\n"},
		{"probe error", probe("", errors.New("secret-token")), unverifiable},
	}
	if runtime.GOOS != "windows" {
		// The probe of a real run finds `pi` on PATH and repeats nothing of it.
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := os.Symlink(self, filepath.Join(dir, "pi")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		t.Setenv(piStubEnv, "1")
		cases = append(cases, struct {
			name  string
			probe func(context.Context) (string, error)
			want  string
		}{"the pi on PATH", systemEnvironment().probeVersion, prefix + "output could not be verified; continuing\n"})
	}
	for _, test := range cases {
		cli := newTestCLI()
		cli.env.probeVersion = test.probe
		if got := warningsOf(t, cli, "--task", "a"); got != test.want {
			t.Errorf("%s: warnings = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestRunWarnsAboutASharedWorkspace(t *testing.T) {
	const two = "pi-worker: warning: 2 workers share the writable current workspace; tasks must use disjoint files\n"
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--task", "a"}, ""},
		{[]string{"--task", "a", "--task", "b"}, two},
		{[]string{"--task", "a", "--writes", "a", "--task", "b", "--writes", ""}, ""},
	} {
		if got := warningsOf(t, newTestCLI(), test.args...); got != test.want {
			t.Errorf("%q: warnings = %q, want %q", test.args, got, test.want)
		}
	}
}

// TestRunWarnsAboutEarlierRuns pins the lines about runs that were interrupted
// or left processes, their caps, and that a failed check does not stop a run.
func TestRunWarnsAboutEarlierRuns(t *testing.T) {
	const interrupted = "pi-worker: warning: an earlier run was interrupted: "
	const survived = "pi-worker: warning: an earlier run may have left processes running: "
	pids := make([]int, 14)
	for i := range pids {
		pids[i] = i + 1
	}
	for _, test := range []struct {
		name        string
		interrupted []string
		survivors   []runlog.RunSurvivors
		scanFailure error
		want        func(dir string) string
	}{
		{name: "nothing", survivors: []runlog.RunSurvivors{{Path: "no-pids"}}, want: func(string) string { return "" }},
		{
			name:        "five of each and a count",
			interrupted: []string{"1", "2", "3", "4", "5", "6", "7"},
			survivors: []runlog.RunSurvivors{{Path: "a", PIDs: pids}, {Path: "none"}, {Path: "b", PIDs: pids[:1]}, {Path: "c", PIDs: pids[:2]},
				{Path: "d", PIDs: pids[:1]}, {Path: "e", PIDs: pids[:1]}, {Path: "f", PIDs: pids[:1]}},
			want: func(dir string) string {
				return interrupted + "1\n" + interrupted + "2\n" + interrupted + "3\n" + interrupted + "4\n" + interrupted + "5\n" +
					"pi-worker: warning: 2 more interrupted runs in " + dir + "\n" +
					survived + "a (pids 1, 2, 3, 4, 5, 6, 7, 8, 9, 10 and 4 more)\n" + survived + "b (pids 1)\n" + survived + "c (pids 1, 2)\n" +
					survived + "d (pids 1)\n" + survived + "e (pids 1)\n" +
					"pi-worker: warning: 1 more runs may have left processes running in " + dir + "\n"
			},
		},
		{
			name: "failed checks with what they did find", interrupted: []string{"1"}, scanFailure: errors.New("unreadable"),
			want: func(string) string {
				return "pi-worker: warning: interrupted-run check unavailable: unreadable\n" + interrupted + "1\n" +
					"pi-worker: warning: leftover-process check unavailable: unreadable\n"
			},
		},
	} {
		cli := newTestCLI()
		dir := t.TempDir()
		cli.useRecordsDir(t, dir)
		cli.env.interrupted = func(string) ([]string, error) { return test.interrupted, test.scanFailure }
		cli.env.survivors = func(string) ([]runlog.RunSurvivors, error) { return test.survivors, test.scanFailure }
		if got, want := warningsOf(t, cli, "--task", "a"), test.want(dir); got != want {
			t.Errorf("%s: warnings = %q, want %q", test.name, got, want)
		}
	}
}

// TestRunReadsTheRecordsForInterruptedRuns uses the real scan: only the
// unfinished record of a dead process counts, and it is reported once.
func TestRunReadsTheRecordsForInterruptedRuns(t *testing.T) {
	cli := newTestCLI()
	dir := t.TempDir()
	cli.useRecordsDir(t, dir)
	writeRecord(t, dir, "20260830T101500Z-1", os.Getpid(), "")
	writeRecord(t, dir, "20260830T102000Z-2", deadPID, "cancelled")
	dead := writeRecord(t, dir, "20260830T103000Z-3", deadPID, "")

	if got, want := warningsOf(t, cli, "--task", "a"), "pi-worker: warning: an earlier run was interrupted: "+dead+"\n"; got != want {
		t.Errorf("warnings = %q, want %q", got, want)
	}
	if got := warningsOf(t, cli, "--task", "a"); got != "" {
		t.Errorf("warnings of the next run = %q, want none", got)
	}
}
