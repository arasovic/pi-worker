//go:build darwin || linux

package durable

import (
	"errors"
	"syscall"
	"testing"
)

func TestSyncDirToleratesOnlyUnsupportedSync(t *testing.T) {
	if err := syncDir(openFake(nil, syscall.EINVAL, nil), "dir"); err != nil {
		t.Fatalf("unsupported sync: %v", err)
	}
	closeErr := errors.New("close failed")
	if err := syncDir(openFake(nil, syscall.EINVAL, closeErr), "dir"); !errors.Is(err, closeErr) {
		t.Errorf("unsupported sync and failed close: syncDir() = %v, want the close error", err)
	}
	for name, open := range map[string]func(string) (dirHandle, error){
		"open":  openFake(syscall.EINVAL, nil, nil),
		"close": openFake(nil, nil, syscall.EINVAL),
	} {
		if err := syncDir(open, "dir"); !errors.Is(err, syscall.EINVAL) {
			t.Errorf("%s: syncDir() = %v, want wrapped EINVAL", name, err)
		}
	}
}
