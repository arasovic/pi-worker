package runlog

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/arasovic/pi-worker/internal/config"
)

// Dir returns the records directory, which holds one entry per run. It is in the
// user directory because a workspace may be removed, and a record must outlive
// every way a run can die.
func Dir() (string, error) {
	userDir, err := config.UserDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(userDir, "runs"), nil
}

// The entries of a run directory, <records directory>/<run id>/.
const (
	// RecordFileName is the run record.
	RecordFileName = "record.jsonl"
	// SnapshotFileName is the state document of the run.
	SnapshotFileName = "snapshot.json"
	// DebugLogFileName is the file a debug run's worker hosts append to.
	DebugLogFileName = "debug.log"
	// OwnerLockName is the file whose advisory lock the process that owns the
	// run holds while it lives. The kernel drops the lock however that process
	// exits, so the lock tells whether the owner is there without a pid lookup.
	OwnerLockName = "owner.lock"
	// SnapshotTempPattern is the os.CreateTemp pattern of the file that
	// replaces the snapshot. A killed supervisor can leave one behind.
	SnapshotTempPattern = ".snapshot.json.tmp-*"
	// TranscriptSuffix ends the name of every file in a worker directory. Pi
	// chooses the rest of the name.
	TranscriptSuffix = ".jsonl"
)

// workerDirPrefix starts the name of a worker's transcript directory.
const workerDirPrefix = "worker-"

// IsSnapshotTemp reports whether name is a file made from SnapshotTempPattern.
func IsSnapshotTemp(name string) bool {
	return strings.HasPrefix(name, strings.TrimSuffix(SnapshotTempPattern, "*"))
}

// WorkerDirName returns the name of the transcript directory of worker id.
func WorkerDirName(id int) string {
	return workerDirPrefix + strconv.Itoa(id)
}

// ParseWorkerDirName returns the id of a name WorkerDirName makes. Ids start
// at 1. A sign or a leading zero is refused.
func ParseWorkerDirName(name string) (id int, ok bool) {
	digits, found := strings.CutPrefix(name, workerDirPrefix)
	if !found {
		return 0, false
	}
	id, err := strconv.Atoi(digits)
	if err != nil || id <= 0 || strconv.Itoa(id) != digits {
		return 0, false
	}
	return id, true
}
