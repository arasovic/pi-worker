package durable

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ReplaceFile atomically puts data at path with owner-only permissions. It
// writes a temporary file beside path, syncs it and renames it over path. A
// failure leaves path as it was and removes the temporary file. An error reads
// "<step>: <cause>" and wraps the cause.
//
// ReplaceFile does not sync the directory. Call SyncDir after it when the new
// name must survive a power loss.
func ReplaceFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), tempPrefix(filepath.Base(path))+"*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	tmpName := tmp.Name()
	remove := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		remove()
		return fmt.Errorf("set permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		remove()
		return fmt.Errorf("write: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		remove()
		return fmt.Errorf("sync: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("replace: %w", err)
	}
	return nil
}

// IsTemp reports whether entry is a temporary file that ReplaceFile made for a
// file called name. A killed process can leave one behind.
func IsTemp(entry, name string) bool {
	return strings.HasPrefix(entry, tempPrefix(name))
}

func tempPrefix(name string) string {
	return "." + name + ".tmp-"
}
