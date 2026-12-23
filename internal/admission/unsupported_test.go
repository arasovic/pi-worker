//go:build !darwin && !linux

package admission

import (
	"errors"
	"strings"
	"testing"
)

func TestGateIsUnsupportedWithoutFileLocks(t *testing.T) {
	if _, err := Open(t.TempDir(), 1); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Open = %v, want ErrUnsupported", err)
	}
	err := newGate(t.TempDir(), 1).Reconcile()
	if !errors.Is(err, ErrUnsupported) || !strings.HasPrefix(err.Error(), "admission reconcile: ") {
		t.Errorf("Reconcile = %v, want ErrUnsupported with the reconcile prefix", err)
	}
}
