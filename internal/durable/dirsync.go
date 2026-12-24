// Package durable holds the rules the state files share: a safe open, atomic
// replacement, directory sync and strict JSON decoding.
package durable

import (
	"errors"
	"os"
)

type dirHandle interface {
	Sync() error
	Close() error
}

// SyncDir flushes the entries of the directory at path to disk. A file system
// that does not support directory sync is not an error. A failed open or close
// always is.
func SyncDir(path string) error {
	return syncDir(func(path string) (dirHandle, error) { return os.Open(path) }, path)
}

func syncDir(open func(string) (dirHandle, error), path string) error {
	dir, err := open(path)
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if isUnsupportedDirectorySync(syncErr) {
		return closeErr
	}
	return errors.Join(syncErr, closeErr)
}
