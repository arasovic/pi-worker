//go:build darwin || linux

package runlog

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// ownerLock leaves runDir with a lock that is held until the test ends, or with
// a lock file nobody holds, as a dead owner does. It returns the held file.
func ownerLock(t *testing.T, runDir string, held bool) *os.File {
	t.Helper()
	f, err := AcquireOwnerLock(runDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	if !held {
		f.Close()
	}
	return f
}

func TestOwnerLockStates(t *testing.T) {
	dir := t.TempDir()
	if got := ProbeOwnerLock(dir); got != LockAbsent {
		t.Fatalf("probe of an empty directory = %v, want LockAbsent", got)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("after the probe: %v, %v, want nothing created", entries, err)
	}

	owner := ownerLock(t, dir, true)
	other, err := os.OpenFile(filepath.Join(dir, OwnerLockName), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if got := ProbeOwnerLock(dir); got != LockHeld {
		t.Errorf("probe while held = %v, want LockHeld", got)
	}
	if ok, err := TryLockOwner(other); ok || err != nil {
		t.Errorf("TryLockOwner while held = %v, %v, want false, nil", ok, err)
	}

	owner.Close()
	if got := ProbeOwnerLock(dir); got != LockFree {
		t.Errorf("probe after release = %v, want LockFree", got)
	}
	if ok, err := TryLockOwner(other); !ok || err != nil {
		t.Errorf("TryLockOwner after release = %v, %v, want true, nil", ok, err)
	}
	other.Close()
	if ok, err := TryLockOwner(other); ok || err == nil {
		t.Errorf("TryLockOwner of a closed file = %v, %v, want false and an error", ok, err)
	}
}

// Some file systems grant a lock and do not keep it. Every reader would take the
// run for interrupted, so there must be no run.
func TestAcquireOwnerLockRefusesALockThatIsNotKept(t *testing.T) {
	dir := t.TempDir()
	grant := func(fd, how int) error { return nil }
	f, err := acquireOwnerLock(dir, grant)
	if f != nil || err == nil || !strings.Contains(err.Error(), "does not keep file locks") {
		t.Fatalf("acquireOwnerLock = %v, %v, want no lock and the reason", f, err)
	}
	if got := ProbeOwnerLock(dir); got != LockAbsent {
		t.Errorf("probe after the refusal = %v, want LockAbsent", got)
	}
}

// TestHelperOwnerLock takes the lock in a process of its own, says so and holds
// it until it is killed.
func TestHelperOwnerLock(t *testing.T) {
	dir := os.Getenv("PI_WORKER_RUNLOG_TEST_OWNER_DIR")
	if dir == "" {
		return
	}
	if _, err := AcquireOwnerLock(dir); err != nil {
		os.Exit(1)
	}
	os.Stdout.WriteString("acquired\n")
	io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

// A killed owner leaves the file behind, and the lock reads as free.
func TestOwnerLockIsFreeAfterTheOwnerIsKilled(t *testing.T) {
	dir := t.TempDir()
	ownerLock(t, t.TempDir(), true) // this process owns another run
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperOwnerLock$")
	cmd.Env = append(os.Environ(), "PI_WORKER_RUNLOG_TEST_OWNER_DIR="+dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
		t.Fatalf("helper said %q, %v", line, err)
	}
	if got := ProbeOwnerLock(dir); got != LockHeld {
		t.Fatalf("probe while the owner lives = %v, want LockHeld", got)
	}
	if got, linux := HoldsOwnerLock(dir, cmd.Process.Pid), runtime.GOOS == "linux"; got != linux {
		t.Errorf("HoldsOwnerLock of the owner = %v, want %v", got, linux)
	}
	if HoldsOwnerLock(dir, os.Getpid()) {
		t.Error("HoldsOwnerLock of another process = true, want false")
	}
	cmd.Process.Kill()
	cmd.Wait()
	if got := ProbeOwnerLock(dir); got != LockFree {
		t.Fatalf("probe after the owner was killed = %v, want LockFree", got)
	}
}

func TestAcquireOwnerLockRefusesAnExistingName(t *testing.T) {
	for name, plant := range map[string]func(path string) error{
		"regular file": func(path string) error { return os.WriteFile(path, nil, 0o600) },
		"symlink to a file": func(path string) error {
			target := filepath.Join(filepath.Dir(path), "target")
			if err := os.WriteFile(target, nil, 0o600); err != nil {
				return err
			}
			return os.Symlink(target, path)
		},
		"dangling symlink": func(path string) error {
			return os.Symlink(filepath.Join(filepath.Dir(path), "missing"), path)
		},
	} {
		dir := t.TempDir()
		if err := plant(filepath.Join(dir, OwnerLockName)); err != nil {
			t.Fatal(err)
		}
		if f, err := AcquireOwnerLock(dir); !errors.Is(err, fs.ErrExist) {
			f.Close()
			t.Errorf("%s: AcquireOwnerLock = %v, want fs.ErrExist", name, err)
		}
	}
}

// Two probes at once must not take each other for the owner.
func TestOwnerLockProbesAreShared(t *testing.T) {
	dir := t.TempDir()
	ownerLock(t, dir, false)
	other, err := os.Open(filepath.Join(dir, OwnerLockName))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if got := ProbeOwnerLock(dir); got != LockFree {
		t.Fatalf("probe beside another probe = %v, want LockFree", got)
	}
}

// A lock that cannot be probed counts as alive.
func TestOwnerLockProbeDoesNotFollowASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, OwnerLockName)); err != nil {
		t.Fatal(err)
	}
	if got := ProbeOwnerLock(dir); got != LockUnknown {
		t.Errorf("probe of a symlink = %v, want LockUnknown", got)
	}
	machine := newScriptedMachine()
	machine.onExists = func(int) (bool, error) { return false, nil }
	if !machine.reader(dir).ownerAlive(dir, 4242, 0) {
		t.Error("ownerAlive = false, want true")
	}
}

func TestOwnerAliveWithoutALockAsksForThePID(t *testing.T) {
	machine := newScriptedMachine()
	dir := t.TempDir()
	for _, alive := range []bool{true, false} {
		machine.onExists = func(int) (bool, error) { return alive, nil }
		if got := machine.reader(dir).ownerAlive(dir, 4242, 0); got != alive {
			t.Errorf("pid alive %v: ownerAlive = %v", alive, got)
		}
	}
}

// The lock of a run directory outranks the pid lookup, in both directions.
func TestOwnerLockDecidesForARunDirectory(t *testing.T) {
	for _, held := range []bool{true, false} {
		machine := scanMachine()
		machine.rows([]liveProcess{{pid: 5010, pgid: 5001, createTime: 1500}}, nil)
		// The lookup says the opposite of the lock.
		machine.onExists = func(int) (bool, error) { return !held, nil }
		dir := t.TempDir()
		run := writeRunDir(t, dir, idA, map[string]string{
			SnapshotFileName: snapshotOf(deadPID, false),
			RecordFileName:   startOf(deadPID, 0) + "\n" + workerOf(5001, 1000) + "\n",
		})
		ownerLock(t, run, held)

		var interrupted []string
		var survivors []RunSurvivors
		if !held {
			interrupted = []string{run}
			survivors = []RunSurvivors{{RunID: idA, Path: run, PIDs: []int{5010}}}
		}
		if got, err := machine.reader(dir).Survivors(); err != nil || !reflect.DeepEqual(got, survivors) {
			t.Errorf("held %v: Survivors = %v, %v, want %v", held, got, err, survivors)
		}
		if got, err := machine.reader(dir).Interrupted(); err != nil || !slices.Equal(got, interrupted) {
			t.Errorf("held %v: Interrupted = %v, %v, want %v", held, got, err, interrupted)
		}
	}
}
