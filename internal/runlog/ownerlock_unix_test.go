//go:build darwin || linux

package runlog

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"syscall"
	"testing"
)

// TestHelperOwnerLock takes the lock in a process of its own, says so and holds
// it until it is killed.
func TestHelperOwnerLock(t *testing.T) {
	dir := os.Getenv("PI_WORKER_RUNLOG_TEST_OWNER_DIR")
	if dir == "" {
		return
	}
	f, err := AcquireOwnerLock(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "acquire: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("acquired")
	buf := make([]byte, 1)
	_, _ = os.Stdin.Read(buf)
	f.Close()
	os.Exit(0)
}

func TestOwnerLockProbeSeesHeldThenFree(t *testing.T) {
	dir := t.TempDir()
	f, err := AcquireOwnerLock(dir)
	if err != nil {
		t.Fatalf("AcquireOwnerLock: %v", err)
	}
	defer f.Close()
	if got := ProbeOwnerLock(dir); got != LockHeld {
		t.Fatalf("probe while held = %v, want LockHeld", got)
	}
	f.Close()
	if got := ProbeOwnerLock(dir); got != LockFree {
		t.Fatalf("probe after close = %v, want LockFree", got)
	}
}

// A killed owner leaves the file behind, and the lock reads as free.
func TestOwnerLockReleasedWhenOwnerProcessDies(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperOwnerLock$")
	cmd.Env = append(os.Environ(), "PI_WORKER_RUNLOG_TEST_OWNER_DIR="+dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || line != "acquired\n" {
		t.Fatalf("helper said %q, %v; want acquired", line, err)
	}
	if got := ProbeOwnerLock(dir); got != LockHeld {
		t.Fatalf("probe while owner lives = %v, want LockHeld", got)
	}
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_ = cmd.Wait()
	waited = true
	if got := ProbeOwnerLock(dir); got != LockFree {
		t.Fatalf("probe after owner killed = %v, want LockFree", got)
	}
}

func TestOwnerLockProbeNeverCreatesTheFile(t *testing.T) {
	dir := t.TempDir()
	if got := ProbeOwnerLock(dir); got != LockAbsent {
		t.Fatalf("probe of empty dir = %v, want LockAbsent", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("probe left %d entries in the run directory, want none", len(entries))
	}
}

func TestOwnerLockAcquireRefusesExistingName(t *testing.T) {
	for name, plant := range map[string]func(path string) error{
		"regular file": func(path string) error { return os.WriteFile(path, nil, 0o600) },
		"symlink to file": func(path string) error {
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
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := plant(filepath.Join(dir, OwnerLockName)); err != nil {
				t.Fatalf("plant: %v", err)
			}
			f, err := AcquireOwnerLock(dir)
			if err == nil {
				f.Close()
				t.Fatal("AcquireOwnerLock accepted a pre-existing owner.lock")
			}
			if !errors.Is(err, fs.ErrExist) {
				t.Fatalf("AcquireOwnerLock error = %v, want fs.ErrExist", err)
			}
		})
	}
}

// Two probes at once must not take each other for the owner.
func TestOwnerLockProbesAreShared(t *testing.T) {
	dir := t.TempDir()
	f, err := AcquireOwnerLock(dir)
	if err != nil {
		t.Fatalf("AcquireOwnerLock: %v", err)
	}
	f.Close()

	other, err := os.Open(filepath.Join(dir, OwnerLockName))
	if err != nil {
		t.Fatalf("open lock: %v", err)
	}
	defer other.Close()
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatalf("hold shared lock: %v", err)
	}
	if got := ProbeOwnerLock(dir); got != LockFree {
		t.Fatalf("probe beside another probe = %v, want LockFree", got)
	}
}

func TestTryLockOwnerFailsWhileHeld(t *testing.T) {
	dir := t.TempDir()
	owner, err := AcquireOwnerLock(dir)
	if err != nil {
		t.Fatalf("AcquireOwnerLock: %v", err)
	}
	defer owner.Close()

	f, err := os.OpenFile(filepath.Join(dir, OwnerLockName), os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open lock: %v", err)
	}
	defer f.Close()
	if ok, err := TryLockOwner(f); ok || err != nil {
		t.Fatalf("TryLockOwner while held = %v, %v; want false, nil", ok, err)
	}
	owner.Close()
	if ok, err := TryLockOwner(f); !ok || err != nil {
		t.Fatalf("TryLockOwner after release = %v, %v; want true, nil", ok, err)
	}
	f.Close()
	if ok, err := TryLockOwner(f); ok || err == nil {
		t.Fatalf("TryLockOwner of a closed file = %v, %v; want false and an error", ok, err)
	}
}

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
		t.Fatalf("probe of a symlink = %v, want LockUnknown", got)
	}
	machine := newScriptedMachine()
	machine.onExists = func(int) (bool, error) { return false, nil }
	if !machine.reader(dir).ownerAlive(dir, 4242, 0) {
		t.Fatal("ownerAlive with a lock that cannot be probed = false, want true")
	}
}

func TestOwnerAliveWithoutLockFileUsesPidRule(t *testing.T) {
	machine := newScriptedMachine()
	const pid = 4242
	dir := t.TempDir()
	for _, alive := range []bool{true, false} {
		machine.onExists = func(int) (bool, error) { return alive, nil }
		if got := machine.reader(dir).ownerAlive(dir, pid, 0); got != alive {
			t.Fatalf("OwnerAlive without lock file, pid alive=%v = %v", alive, got)
		}
	}
}

// ownerLock leaves runDir with a lock that is held until the test ends, or with
// a lock file nobody holds, as a dead owner does.
func ownerLock(t *testing.T, runDir string, held bool) {
	t.Helper()
	f, err := AcquireOwnerLock(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if !held {
		f.Close()
		return
	}
	t.Cleanup(func() { f.Close() })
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
