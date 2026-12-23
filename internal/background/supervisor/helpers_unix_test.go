//go:build darwin || linux

package supervisor

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"golang.org/x/sys/unix"
)

func testExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}

// tempRootsRequest is validStartRequest with state roots of its own.
func tempRootsRequest(t *testing.T) Request {
	t.Helper()
	req := validStartRequest()
	req.BackgroundRoot, req.AdmissionRoot = t.TempDir(), t.TempDir()
	return req
}

func snapshotPath(req Request) string {
	return filepath.Join(req.BackgroundRoot, req.RunID, "snapshot.json")
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func requireDirEmpty(t *testing.T, dir string) {
	t.Helper()
	if names := dirNames(t, dir); len(names) != 0 {
		t.Errorf("%s holds %v, want nothing", dir, names)
	}
}

// requireNoTickets requires that no admission ticket is left under root.
func requireNoTickets(t *testing.T, root string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, "state.json")); errors.Is(err, os.ErrNotExist) {
		return
	}
	if st := bgtest.ReadAdmissionState(t, root); len(st.Tickets) != 0 {
		t.Errorf("admission tickets = %+v, want none", st.Tickets)
	}
}

// requireTickets requires one queued ticket per task, in task order, all owned
// by the process owner.
func requireTickets(t *testing.T, req Request, owner int) {
	t.Helper()
	st := bgtest.ReadAdmissionState(t, req.AdmissionRoot)
	if len(st.Tickets) != len(req.Tasks) {
		t.Fatalf("admission tickets = %+v, want %d", st.Tickets, len(req.Tasks))
	}
	for i, tk := range st.Tickets {
		if tk.RunID != req.RunID || tk.WorkerID != i+1 || tk.State != "queued" || tk.OwnerPID != owner {
			t.Errorf("ticket %d = %+v, want queued for worker %d of owner %d", i, tk, i+1, owner)
		}
	}
}

// equalSnapshots compares at the fidelity of the wire, where an empty Writes or
// Data list comes back as nil.
func equalSnapshots(a, b snapshot.Snapshot) bool {
	canonical := func(s snapshot.Snapshot) snapshot.Snapshot {
		s.Workers = slices.Clone(s.Workers)
		for i := range s.Workers {
			s.Workers[i].Task = normalizeProjectionEmpties(s.Workers[i].Task)
		}
		return s
	}
	return reflect.DeepEqual(canonical(a), canonical(b))
}

// requireNoDataBytes fails when a document holds the content of a data file of
// validStartRequest. A snapshot records its size and digest only.
func requireNoDataBytes(t *testing.T, docs ...[]byte) {
	t.Helper()
	for _, file := range validStartRequest().Tasks[0].Data {
		encoded := []byte(base64.StdEncoding.EncodeToString(file.Content))
		for _, doc := range docs {
			if bytes.Contains(doc, encoded) {
				t.Errorf("document holds the content of %s", file.Path)
			}
		}
	}
}

// waitExit reaps the child pid and returns how it ended.
func waitExit(t *testing.T, pid int) unix.WaitStatus {
	t.Helper()
	var status unix.WaitStatus
	deadline := time.Now().Add(20 * time.Second)
	for {
		reaped, err := unix.Wait4(pid, &status, unix.WNOHANG, nil)
		switch {
		case reaped == pid:
			return status
		case err != nil:
			t.Fatalf("wait for %d: %v", pid, err)
		case time.Now().After(deadline):
			t.Fatalf("process %d did not exit", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// requireCleanExit requires that the child ended by itself with code 0, which a
// killed one does not.
func requireCleanExit(t *testing.T, pid int) {
	t.Helper()
	if status := waitExit(t, pid); !status.Exited() || status.ExitStatus() != 0 {
		t.Fatalf("process %d ended with status %v (signal %v), want exit 0", pid, status, status.Signal())
	}
}

// requireGone requires that pid was killed and reaped.
func requireGone(t *testing.T, pid int) {
	t.Helper()
	if err := unix.Kill(pid, 0); !errors.Is(err, unix.ESRCH) {
		t.Errorf("process %d still exists: %v", pid, err)
	}
}

// killChild ends and reaps a child that a failed test left behind.
func killChild(pid int) {
	var status unix.WaitStatus
	if reaped, err := unix.Wait4(pid, &status, unix.WNOHANG, nil); err == nil && reaped == 0 {
		_ = unix.Kill(pid, unix.SIGKILL)
		_, _ = unix.Wait4(pid, &status, 0, nil)
	}
}

// spawned is the child a recorded start made.
type spawned struct {
	proc  *roleproc.Process
	pid   int
	ready chan struct{}
}

// recordStart is startProcess that remembers its child.
func recordStart(t *testing.T) (*spawned, startFunc) {
	s := &spawned{ready: make(chan struct{})}
	t.Cleanup(func() {
		if s.pid != 0 {
			killChild(s.pid)
		}
	})
	return s, func(executable string, r roleproc.Role) (child, error) {
		p, err := roleproc.Start(executable, r)
		if err != nil {
			return nil, err
		}
		s.proc, s.pid = p, p.PID()
		close(s.ready)
		return p, nil
	}
}

// leakCheck returns a check that no goroutine or descriptor was left behind.
func leakCheck(t *testing.T) func() {
	t.Helper()
	fds, goroutines := bgtest.CountFDs(), runtime.NumGoroutine()
	return func() {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for runtime.NumGoroutine() > goroutines && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if got := runtime.NumGoroutine(); got > goroutines {
			t.Errorf("goroutines = %d, want at most %d", got, goroutines)
		}
		if got := bgtest.CountFDs(); fds > 0 && got > fds {
			t.Errorf("open fds = %d, want at most %d", got, fds)
		}
	}
}
