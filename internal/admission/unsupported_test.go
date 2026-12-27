//go:build !darwin && !linux

package admission

import (
	"errors"
	"strings"
	"testing"
)

func TestGateIsUnsupportedWithoutFileLocks(t *testing.T) {
	if _, err := Open(t.TempDir(), 1, nil); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Open = %v, want ErrUnsupported", err)
	}
	_, err := newGate(t.TempDir(), 1, nil).Prepare([]Request{{RunID: "run", WorkerID: 1}})
	if !errors.Is(err, ErrUnsupported) || !strings.HasPrefix(err.Error(), "admission prepare: ") {
		t.Errorf("Prepare = %v, want ErrUnsupported with the prepare prefix", err)
	}
}
