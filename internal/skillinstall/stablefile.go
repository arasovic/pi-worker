package skillinstall

import (
	"errors"
	"io"
	"os"

	"github.com/arasovic/pi-worker/internal/durable"
)

// readStableRegularFile reads a regular file of at most maxBytes. It follows no
// link, and fails when the name or the size changes around the read.
func readStableRegularFile(path string, maxBytes int64) (data []byte, err error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("path is not a regular file")
	}
	if before.Size() < 0 || before.Size() > maxBytes {
		return nil, errors.New("file is too large")
	}

	f, err := durable.OpenNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			data, err = nil, errors.Join(err, closeErr)
		}
	}()

	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return nil, errors.New("file changed before reading")
	}
	if opened.Size() != before.Size() {
		return nil, errors.New("file size changed before reading")
	}
	data, err = io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != opened.Size() {
		return nil, errors.New("file size changed while reading")
	}

	after, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return nil, errors.New("file changed after reading")
	}
	if after.Size() != opened.Size() {
		return nil, errors.New("file size changed after reading")
	}
	return data, nil
}
