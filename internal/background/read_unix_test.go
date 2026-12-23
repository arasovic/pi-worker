//go:build darwin || linux

package background

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
)

// Status and Wait report a run without its owner as interrupted, at once. A run
// that has one is still going, and a Wait that gives up returns it as it stands.
func TestStatusAndWaitOfAnUnfinishedRun(t *testing.T) {
	for _, tc := range []struct {
		name     string
		owner    func(*testing.T) snapshot.ProcessIdentity
		lockFree bool
		gone     bool
		timeout  time.Duration
	}{
		{"supervisor running", liveIdentity, false, false, 150 * time.Millisecond},
		{"supervisor dead", deadIdentity, false, true, 10 * time.Second},
		{"owner lock free, pid alive", liveIdentity, true, true, 10 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			stored := storeSnapshot(t, root, tc.owner(t))
			if tc.lockFree {
				leaveOwnerLockFree(t, filepath.Join(root, stored.RunID))
			}
			m := newManager(t, root, "")
			check := func(call string, snap snapshot.Snapshot, err, stillGoing error) {
				t.Helper()
				var unavailable *SupervisorUnavailableError
				switch {
				case tc.gone && (!errors.As(err, &unavailable) || unavailable.PID != stored.Supervisor.PID):
					t.Errorf("%s error = %v, want the supervisor %d unavailable", call, err, stored.Supervisor.PID)
				case !tc.gone && !errors.Is(err, stillGoing):
					t.Errorf("%s error = %v, want %v", call, err, stillGoing)
				}
				if snap.RunID != stored.RunID || snap.Terminal {
					t.Errorf("%s snapshot = %+v, want the stored unfinished one", call, snap)
				}
			}
			snap, err := m.Status(stored.RunID)
			check("Status", snap, err, nil)
			started := time.Now()
			snap, err = m.Wait(context.Background(), stored.RunID, tc.timeout)
			check("Wait", snap, err, context.DeadlineExceeded)
			if elapsed := time.Since(started); elapsed > 2*time.Second {
				t.Errorf("Wait took %v", elapsed)
			}
		})
	}
}

// A supervisor may store its outcome and exit between the read and the liveness
// check.
func TestWaitReadsAgainWhenTheOwnerIsGone(t *testing.T) {
	root := t.TempDir()
	stored := storeSnapshot(t, root, deadIdentity(t))
	m := newManager(t, root, "")
	m.ownerAlive = func(string, int, int64) bool {
		if err := openStore(t, root).Replace(finished(t, stored)); err != nil {
			t.Error(err)
		}
		return false
	}
	snap, err := m.Wait(context.Background(), stored.RunID, 10*time.Second)
	if err != nil || !snap.Terminal || snap.RunID != stored.RunID {
		t.Fatalf("Wait = %+v, %v, want the finished run", snap, err)
	}
}

// A run that an older version started exists only in the legacy root.
func TestReadsARunOnlyInTheLegacyRoot(t *testing.T) {
	legacy, root := t.TempDir(), t.TempDir()
	stored := storeSnapshot(t, legacy, deadIdentity(t))
	m := newManager(t, root, legacy)
	var unavailable *SupervisorUnavailableError
	for name, read := range map[string]func() (snapshot.Snapshot, error){
		"Status": func() (snapshot.Snapshot, error) { return m.Status(stored.RunID) },
		"Wait":   func() (snapshot.Snapshot, error) { return m.Wait(context.Background(), stored.RunID, 10*time.Second) },
		"Cancel": func() (snapshot.Snapshot, error) { return m.Cancel(stored.RunID) },
	} {
		if snap, err := read(); !errors.As(err, &unavailable) || snap.RunID != stored.RunID {
			t.Errorf("%s = %+v, %v, want the legacy run", name, snap, err)
		}
	}
	if got, want := m.DebugLogPath(stored.RunID), filepath.Join(legacy, stored.RunID, "debug.log"); got != want {
		t.Errorf("DebugLogPath = %q, want %q", got, want)
	}
	// A run in neither root is reported against the root new runs go to.
	missing := "20260901T120001Z-2"
	if _, err := m.Status(missing); err == nil || !strings.Contains(err.Error(), filepath.Join(root, missing)) {
		t.Errorf("Status of an unknown run = %v, want %s named", err, filepath.Join(root, missing))
	}
}
