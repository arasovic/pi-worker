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
	for name, open := range map[string]func(string) (dirHandle, error){
		"open":  openFake(syscall.EINVAL, nil, nil),
		"close": openFake(nil, nil, syscall.EINVAL),
	} {
		if err := syncDir(open, "dir"); !errors.Is(err, syscall.EINVAL) {
			t.Errorf("%s: syncDir() = %v, want wrapped EINVAL", name, err)
		}
	}
}
