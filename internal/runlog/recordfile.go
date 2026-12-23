package runlog

import (
	"errors"
	"io"
	"os"
)

// maxRecordBytes bounds a file a reader loads. A record is a few kilobytes.
const maxRecordBytes int64 = 32 << 20

// readFile reads a record, snapshot or marker file. It refuses anything but a
// regular file of at most maxRecordBytes, so it never follows a symbolic link.
func (r Reader) readFile(path string) (data []byte, err error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("record is not a regular file")
	}
	if before.Size() < 0 || before.Size() > maxRecordBytes {
		return nil, errors.New("record is too large")
	}

	r.beforeOpen()

	// O_NONBLOCK keeps the open of a named pipe that took the name from blocking
	// for ever. The check of the open file then refuses the pipe.
	f, err := os.OpenFile(path, os.O_RDONLY|openNonBlock, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			data, err = nil, errors.Join(err, closeErr)
		}
	}()

	// The name can change between the check and the open, so the open file is
	// checked again.
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return nil, errors.New("record changed before reading")
	}
	if opened.Size() < 0 || opened.Size() > maxRecordBytes {
		return nil, errors.New("record is too large")
	}
	return io.ReadAll(io.LimitReader(f, maxRecordBytes))
}
