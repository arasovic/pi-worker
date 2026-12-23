//go:build !darwin && !linux

package background

import (
	"fmt"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
)

// Cancel cannot signal a supervisor on a platform that cannot host one.
func (m *Manager) Cancel(runID string) (snapshot.Snapshot, error) {
	return snapshot.Snapshot{}, fmt.Errorf("cancel (%s): background runs are not supported on this platform", runID)
}
