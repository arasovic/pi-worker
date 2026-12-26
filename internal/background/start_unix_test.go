//go:build darwin || linux

package background

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/background/supervisor"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
	"github.com/arasovic/pi-worker/internal/worktree"
	"golang.org/x/sys/unix"
)

// runTimeout bounds every wait for a started run.
const runTimeout = 90 * time.Second

// startOptions is one task for the fake Pi. The test binary runs no role, so
// the shipped one is named.
func startOptions(t *testing.T) StartOptions {
	t.Helper()
	return StartOptions{
		Tasks:            []run.Task{{Prompt: "run the managed task", Model: "acme/m-1"}},
		Workspace:        t.TempDir(),
		ExecutionTimeout: 5 * time.Minute,
		PiExecutable:     bgtest.FakePi(t),
		RoleExecutable:   bgtest.PiWorker(t),
	}
}

func startRun(t *testing.T, m *Manager, opts StartOptions) (StartedRun, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	return m.Start(ctx, opts)
}

func TestStartedRunRunsToTheEnd(t *testing.T) {
	bgtest.UseFakePi(t, bgtest.HappyPath("managed answer"))
	admission := t.TempDir()
	m, err := NewManager(t.TempDir(), "", admission, 2)
	if err != nil {
		t.Fatal(err)
	}
	started, err := startRun(t, m, startOptions(t))
	if err != nil || started.RunID == "" || started.Snapshot.RunID != started.RunID || started.Snapshot.Terminal {
		t.Fatalf("Start = %+v, %v, want an accepted run that is still going", started, err)
	}
	snap, err := m.Wait(context.Background(), started.RunID, runTimeout)
	if err != nil || snap.State != snapshot.RunCompleted || snap.Workers[0].Result == nil ||
		snap.Workers[0].Result.Explanation != "managed answer" {
		t.Fatalf("Wait = %+v, %v, want the completed run", snap, err)
	}
	if stored, err := m.Status(started.RunID); err != nil || !reflect.DeepEqual(stored, snap) {
		t.Errorf("Status = %+v, %v, want what Wait returned", stored, err)
	}
	if st := bgtest.ReadAdmissionState(t, admission); len(st.Tickets) != 0 {
		t.Errorf("admission tickets = %+v, want none", st.Tickets)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=test@example.com", "-c", "user.name=test"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// newRepo returns a repository with one commit.
func newRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "root")
	return repo
}

// git tells a hook or an alias which repository and index it works on. A run
// with a checkout of its own uses neither, and a detached run outlives the index.
func TestWhichGitVariablesARunGets(t *testing.T) {
	repo := newRepo(t)
	for _, name := range []string{"GIT_DIR", "GIT_INDEX_FILE", "OTHER"} {
		t.Setenv(name, "caller")
	}
	m := newManager(t, t.TempDir(), "")
	for _, tc := range []struct {
		name     string
		worktree string
		detached bool
		want     string
	}{
		{"waited for", "", false, "GIT_DIR GIT_INDEX_FILE OTHER"},
		{"detached", "", true, "GIT_DIR OTHER"},
		{"waited for, in a worktree", "waited", false, "OTHER"},
		{"detached, in a worktree", "detached", true, "OTHER"},
	} {
		var got []string
		m.handoff = func(_ context.Context, _ string, env []string, req supervisor.Request) (*snapshot.Snapshot, error) {
			for _, entry := range env {
				if name, ok := strings.CutSuffix(entry, "=caller"); ok {
					got = append(got, name)
				}
			}
			return &snapshot.Snapshot{RunID: req.RunID}, nil
		}
		opts := StartOptions{Workspace: repo, RoleExecutable: "unused", WorktreeName: tc.worktree, Detached: tc.detached}
		if _, err := startRun(t, m, opts); err != nil {
			t.Fatalf("%s: Start: %v", tc.name, err)
		}
		slices.Sort(got)
		if got := strings.Join(got, " "); got != tc.want {
			t.Errorf("%s: the run gets %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The worktree made for a start goes back only when the run was not accepted.
func TestStartGivesBackTheWorktreeOfARefusedStartOnly(t *testing.T) {
	bgtest.UseFakePi(t, bgtest.HappyPath("never runs"))
	for _, tc := range []struct {
		name     string
		accepted bool
	}{
		{"refused by the supervisor", false},
		{"accepted with a diagnostic", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// No run can be stored under a root that is a plain file.
			root := filepath.Join(t.TempDir(), "root")
			if err := os.WriteFile(root, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			admission := t.TempDir()
			m, err := NewManager(root, "", admission, 2)
			if err != nil {
				t.Fatal(err)
			}
			var removed []worktree.Prepared
			m.removeWorktree = func(ctx context.Context, cwd string, prepared worktree.Prepared) error {
				removed = append(removed, prepared)
				return worktree.RemoveUntouched(ctx, cwd, prepared)
			}
			var checkout string
			if tc.accepted {
				m.handoff = func(_ context.Context, _ string, _ []string, req supervisor.Request) (*snapshot.Snapshot, error) {
					checkout = req.Workspace
					return &snapshot.Snapshot{RunID: req.RunID}, errors.New("injected detach diagnostic")
				}
			}
			opts := startOptions(t)
			opts.Workspace, opts.WorktreeName = newRepo(t), "managed"

			started, err := startRun(t, m, opts)
			if tc.accepted {
				if err != nil || started.RunID == "" || started.Snapshot.RunID != started.RunID || len(removed) != 0 {
					t.Fatalf("Start = %+v, %v, removed %v, want the run and its worktree kept", started, err, removed)
				}
				if _, err := os.Stat(checkout); err != nil {
					t.Errorf("worktree of the accepted run: %v", err)
				}
				return
			}
			if err == nil || len(removed) != 1 {
				t.Fatalf("Start = %+v, %v, removed %v, want a refusal that gives the worktree back", started, err, removed)
			}
			if _, err := os.Stat(removed[0].Path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("worktree of the refused start: %v, want it gone", err)
			}
			if st := bgtest.ReadAdmissionState(t, admission); len(st.Tickets) != 0 {
				t.Errorf("admission tickets = %+v, want none", st.Tickets)
			}
		})
	}
}

func TestCancelledStartGivesTheWorktreeBack(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	m := newManager(t, t.TempDir(), "")
	m.handoff = func(context.Context, string, []string, supervisor.Request) (*snapshot.Snapshot, error) {
		cancel()
		return nil, context.Canceled
	}
	m.removeWorktree = func(ctx context.Context, cwd string, prepared worktree.Prepared) error {
		if gitenv.CtrlCReaches(ctx, t) {
			t.Error("a second Ctrl-C ends the clean-up")
		}
		return worktree.RemoveUntouched(ctx, cwd, prepared)
	}
	repo := newRepo(t)
	if _, err := m.Start(ctx, StartOptions{Workspace: repo, RoleExecutable: "unused", WorktreeName: "managed"}); err != context.Canceled {
		t.Errorf("Start = %v, want only the cancellation", err)
	}
	if entries, err := worktree.List(t.Context(), repo); err != nil || len(entries) != 0 {
		t.Errorf("List = %+v, %v, want no worktree left", entries, err)
	}
}

// starterEnv makes TestStarterHelper start a run. It holds the fields the
// helper needs, one per line.
const starterEnv = "PI_WORKER_TEST_STARTER"

// Ctrl-C at the terminal of the starting command reaches its process group. An
// accepted run is outside it and completes.
func TestInterruptOfTheStarterLeavesTheRunGoing(t *testing.T) {
	bgtest.UseFakePi(t, bgtest.InFlight("interrupt answer"))
	root := t.TempDir()
	m := newManager(t, root, "")
	starter := exec.Command(os.Args[0], "-test.run=^TestStarterHelper$")
	starter.Env = append(os.Environ(), starterEnv+"="+strings.Join(
		[]string{root, t.TempDir(), t.TempDir(), bgtest.FakePi(t), bgtest.PiWorker(t)}, "\n"))
	starter.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stderr strings.Builder
	starter.Stderr = &stderr
	stdout, err := starter.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := starter.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unix.Kill(-starter.Process.Pid, unix.SIGKILL)
		_ = starter.Wait()
	})
	// The helper ends by itself if it never reports, which ends this read.
	var runID string
	for lines := bufio.NewScanner(stdout); runID == "" && lines.Scan(); {
		if id, ok := strings.CutPrefix(lines.Text(), "runid="); ok {
			runID = id
		}
	}
	if runID == "" {
		t.Fatalf("the starter accepted no run: %s", stderr.String())
	}
	if err := unix.Kill(-starter.Process.Pid, unix.SIGINT); err != nil {
		t.Fatal(err)
	}
	if snap, err := m.Wait(context.Background(), runID, runTimeout); err != nil || snap.State != snapshot.RunCompleted {
		t.Fatalf("Wait = %+v, %v, want the completed run", snap, err)
	}
}

// TestStarterHelper is the starting command of the interrupt test.
func TestStarterHelper(t *testing.T) {
	fields := strings.Split(os.Getenv(starterEnv), "\n")
	if len(fields) != 5 {
		t.Skip("runs only as the child of TestInterruptOfTheStarterLeavesTheRunGoing")
	}
	m, err := NewManager(fields[0], "", fields[1], 2)
	if err != nil {
		t.Fatal(err)
	}
	started, err := startRun(t, m, StartOptions{
		Tasks:            []run.Task{{Prompt: "run past an interrupt", Model: "acme/m-1"}},
		Workspace:        fields[2],
		ExecutionTimeout: 5 * time.Minute,
		PiExecutable:     fields[3],
		RoleExecutable:   fields[4],
	})
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println("runid=" + started.RunID)
	// Waits to be interrupted, and ends by itself if the parent is gone.
	time.Sleep(runTimeout)
}
