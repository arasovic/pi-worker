//go:build darwin || linux

package admission

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLoadRefusesWhatIsNotTheCheckedFile(t *testing.T) {
	mkfifo := func(path string) {
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	swap := func(from, to string) func() {
		return func() {
			if err := os.Rename(from, to); err != nil {
				t.Error(err)
			}
		}
	}
	for name, tc := range map[string]struct {
		plant func(root, path string, file *stateFile)
		want  string
	}{
		"directory": {func(_, path string, _ *stateFile) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}, "not a regular file"},
		"named pipe": {func(_, path string, _ *stateFile) { mkfifo(path) }, "not a regular file"},
		"pipe swapped in after the check": {func(root, path string, file *stateFile) {
			writeStateFile(t, root, emptyDocument)
			mkfifo(path + ".pipe")
			file.beforeOpen = swap(path+".pipe", path)
		}, "state changed before reading"},
		// Same bytes and size, so only the identity of the file differs.
		"file swapped in after the check": {func(root, path string, file *stateFile) {
			writeStateFile(t, root, emptyDocument)
			if err := os.WriteFile(path+".copy", []byte(emptyDocument), 0o600); err != nil {
				t.Fatal(err)
			}
			file.beforeOpen = swap(path+".copy", path)
		}, "state changed before reading"},
	} {
		root := t.TempDir()
		file := newStateFile(root)
		tc.plant(root, filepath.Join(root, "state.json"), &file)

		// An open of a pipe with no writer blocks for ever unless it is non-blocking.
		loaded := make(chan error, 1)
		go func() {
			_, err := file.load()
			loaded <- err
		}()
		select {
		case err := <-loaded:
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: load() = %v, want %q", name, err, tc.want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: load() blocked", name)
		}
	}
}
