//go:build !darwin && !linux

package runlog

import "errors"

func processGroup(int) (int, error) {
	return 0, errors.ErrUnsupported
}

// Snapshot lists nothing where process groups cannot be read, so no survivor is
// ever reported there.
func (s systemProcesses) Snapshot() ([]liveProcess, error) {
	return nil, nil
}
