package cli

import (
	"bytes"
	"io"
	"os"
	"time"

	"github.com/arasovic/pi-worker/internal/background"
)

// debugFollowInterval is how often followDebugLog looks for new debug lines.
const debugFollowInterval = 50 * time.Millisecond

// logTail copies the whole lines appended to a file onto w.
type logTail struct {
	path  string
	w     io.Writer
	file  *os.File
	chunk []byte
	// pending is a last line that still lacks its newline.
	pending []byte
}

// poll copies the lines that are complete by now. A file that does not exist
// yet is looked for again by the next poll.
func (t *logTail) poll() {
	if t.file == nil {
		opened, err := os.Open(t.path)
		if err != nil {
			return
		}
		t.file = opened
	}
	for {
		n, err := t.file.Read(t.chunk)
		t.pending = append(t.pending, t.chunk[:n]...)
		if end := bytes.LastIndexByte(t.pending, '\n'); end >= 0 {
			_, _ = t.w.Write(t.pending[:end+1])
			t.pending = append(t.pending[:0], t.pending[end+1:]...)
		}
		if err != nil || n == 0 {
			return
		}
	}
}

func (t *logTail) close() {
	if t.file != nil {
		_ = t.file.Close()
	}
}

// followDebugLog copies the lines of a background run's debug file onto w as
// they are written, until the returned stop is called. stop copies what is
// left and returns once nothing more will be written to w, so a caller that
// stops after the run is terminal has every line the run wrote.
func followDebugLog(path string, w io.Writer) (stop func()) {
	tail := &logTail{path: path, w: w, chunk: make([]byte, 32<<10)}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer tail.close()
		ticker := time.NewTicker(debugFollowInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				tail.poll()
			case <-quit:
				tail.poll()
				return
			}
		}
	}()
	return func() {
		close(quit)
		<-done
	}
}

// streamDebugLog copies a run's debug log to stderr while enabled, until the
// returned function is called.
func (a *app) streamDebugLog(enabled bool, manager *background.Manager, runID string) (stop func()) {
	if !enabled {
		return func() {}
	}
	return followDebugLog(manager.DebugLogPath(runID), a.stderr)
}
