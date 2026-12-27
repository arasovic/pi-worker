//go:build darwin || linux

package background

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/arasovic/pi-worker/internal/runlog"
	"golang.org/x/sys/unix"
)

func TestCancelOfAFinishedRunSignalsNothing(t *testing.T) {
	root := t.TempDir()
	accepted := storeSnapshot(t, root, liveIdentity(t))
	store := openStore(t, root)
	if err := store.Replace(finished(t, accepted)); err != nil {
		t.Fatal(err)
	}
	stored, err := store.Load(accepted.RunID)
	if err != nil {
		t.Fatal(err)
	}
	m := newManager(t, root, "")
	m.signal = func(pid int) error {
		t.Errorf("signalled %d", pid)
		return nil
	}
	if got, err := m.Cancel(stored.RunID); err != nil || !reflect.DeepEqual(got, stored) {
		t.Errorf("Cancel = %+v, %v, want the stored snapshot", got, err)
	}
}

// Cancel signals only a process it can show to be the owner of the run. The
// recorded pid is the live test process in every case.
func TestCancelSignalsOnlyTheOwner(t *testing.T) {
	// Linux names the holder of the lock, so there the creation time may differ.
	onLinux, unlessLinux := 0, any(new(*SupervisorUnavailableError))
	if runtime.GOOS == "linux" {
		onLinux, unlessLinux = 1, nil
	}
	for _, tc := range []struct {
		name    string
		lock    func(t *testing.T, runDir string)
		moved   bool // the process was created at another time than recorded
		fails   error
		signals int
		want    any // *SupervisorUnavailableError, *SupervisorSignalError or nil
	}{
		{name: "lock held", lock: holdOwnerLock, signals: 1},
		{name: "lock held, another creation time", lock: holdOwnerLock, moved: true, signals: onLinux, want: unlessLinux},
		{name: "no lock file", signals: 1},
		{name: "lock free", lock: leaveOwnerLockFree, want: new(*SupervisorUnavailableError)},
		{name: "lock cannot be probed", want: new(*SupervisorUnavailableError), lock: func(t *testing.T, runDir string) {
			// The probe does not follow a symbolic link.
			if err := os.Symlink(filepath.Join(runDir, "missing"), filepath.Join(runDir, runlog.OwnerLockName)); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "no lock file, another creation time", moved: true, want: new(*SupervisorUnavailableError)},
		{name: "gone at the signal", fails: unix.ESRCH, signals: 1, want: new(*SupervisorUnavailableError)},
		{name: "signal refused", fails: unix.EPERM, signals: 1, want: new(*SupervisorSignalError)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			owner := liveIdentity(t)
			if tc.moved {
				owner.CreateTime--
			}
			stored := storeSnapshot(t, root, owner)
			if tc.lock != nil {
				tc.lock(t, filepath.Join(root, stored.RunID))
			}
			m := newManager(t, root, "")
			signals := 0
			m.signal = func(pid int) error {
				if pid != owner.PID {
					t.Errorf("signalled %d, want %d", pid, owner.PID)
				}
				signals++
				return tc.fails
			}
			_, err := m.Cancel(stored.RunID)
			if tc.want == nil && err != nil || tc.want != nil && !errors.As(err, tc.want) {
				t.Errorf("Cancel = %v, want %T", err, tc.want)
			}
			if _, refused := tc.want.(**SupervisorSignalError); refused && !errors.Is(err, tc.fails) {
				t.Errorf("Cancel = %v, want it to wrap %v", err, tc.fails)
			}
			if signals != tc.signals {
				t.Errorf("signals = %d, want %d", signals, tc.signals)
			}
		})
	}
}
