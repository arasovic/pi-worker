package workerhost

import (
	"fmt"
	"os"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// openDebug opens the run's debug file for this host's worker. Each line is one
// append, so the hosts of a run share the file. The open neither follows a link
// nor blocks on a named pipe, and anything but a regular file is refused.
// Without a debug file the sink is nil.
//
// Only a host creates the file, and hosts exist only after the run is accepted,
// so a rejected start never has one.
func openDebug(req request) (*pi.DebugSink, func(), error) {
	if req.debugLog == "" {
		return nil, func() {}, nil
	}
	f, err := os.OpenFile(req.debugLog, os.O_WRONLY|os.O_APPEND|os.O_CREATE|debugOpenFlags, 0o600)
	if err != nil {
		return nil, func() {}, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", runlog.DebugLogFileName)
	}
	if err != nil {
		_ = f.Close()
		return nil, func() {}, err
	}
	return pi.NewDebugSinkAt(f, req.debugStart), func() { _ = f.Close() }, nil
}

// makeTranscriptDir creates the worker's transcript directory. Anything already
// there is refused, so Pi never writes into something this host did not make.
// Without a directory Pi keeps its session in a temporary one.
func makeTranscriptDir(req request) (string, error) {
	if req.transcriptDir == "" {
		return "", nil
	}
	if err := os.Mkdir(req.transcriptDir, 0o700); err != nil {
		return "", err
	}
	return req.transcriptDir, nil
}
