package runlog

import (
	"errors"
	"io"
	"os"
)

// maxRecordBytes is the ceiling on one record file's size, in bytes.
// A real record is a handful of lines of JSON — kilobytes — so 32 MiB
// is four orders of magnitude of headroom and still cannot exhaust
// memory. readRecordFile refuses a record above the ceiling before it
// is read.
const maxRecordBytes int64 = 32 << 20

// beforeRecordOpen is called once by readRecordFile between its
// check of the record name and the open of that name. The product
// never assigns to it and always runs the no-op below; the variable
// exists only so a test can replace it with a function that changes
// the name's target inside that window and pin the re-check after
// the open.
var beforeRecordOpen = func() {}

// readRecordFile reads one record file, refusing anything that is not
// a regular file and anything above maxRecordBytes before it opens or
// reads the path. The regular-file check comes from os.Lstat, never
// os.Stat: Lstat does not follow a symlink, so a symlink reports mode
// ModeSymlink and is refused outright, while Stat would follow it to
// its target and let the escape through.
//
// After the open, the file that was opened is checked itself — the
// pattern of readStableRegularFile in internal/skillinstall: it must
// still be a regular file, it must be the very file the checks
// described, and it must still be within the size ceiling. A name
// replaced between the check and the open is thereby refused rather
// than read: nothing ties the file that was checked to the file that
// the open returns, so without the re-check the checks describe one
// file and the read opens another. The test-only seam
// beforeRecordOpen runs in that gap, a no-op in the product. A
// record that stays the same file
// but grows under the reader needs no further guard — a torn last
// line is explicitly expected and documented in parseRecord.
//
// The open itself is non-blocking: O_NONBLOCK is added to the
// read-only flags, so a name that becomes a named pipe between the
// check and the open opens immediately instead of blocking forever on
// a writer that never comes, and the re-check then refuses the pipe
// for what it is. On a regular file the flag does nothing. On the
// platforms without the flag — plan9 in the build matrix — the flag
// is zero and the ceiling stands: the open of a planted pipe still
// blocks, and a blocked open cannot be interrupted from here. The
// cost is this reader hanging on that one planted name — nothing is
// ever read from the pipe, and no classification is made: the reader
// simply does not return.
func readRecordFile(path string) (data []byte, err error) {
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

	// The test-only seam: between the checks above and the open
	// below, a no-op in the product.
	beforeRecordOpen()

	f, err := os.OpenFile(path, os.O_RDONLY|openNonBlock, 0)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
			if err != nil {
				data = nil
			}
		}
	}()

	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// The re-check of the open file: a name replaced between the
	// check and the open hands the open a different file, and a file
	// that grew past the ceiling after the check must not be read
	// whole. The first condition also refuses a symlink that
	// appeared in the gap.
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return nil, errors.New("record changed before reading")
	}
	if opened.Size() < 0 || opened.Size() > maxRecordBytes {
		return nil, errors.New("record is too large")
	}

	data, err = io.ReadAll(io.LimitReader(f, maxRecordBytes))
	if err != nil {
		return nil, err
	}
	return data, nil
}
