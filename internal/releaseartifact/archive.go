package releaseartifact

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

type archiveEntry struct {
	name   string
	source string
	mode   int64
}

// sourceFile is an opened file that goes into an archive.
type sourceFile interface {
	io.ReadCloser
	Stat() (os.FileInfo, error)
}

// createArchive writes a tar.gz of the binary and the two notices. Every entry
// has the time buildDate and no owner, so the same files give the same bytes.
func (b builder) createArchive(binaryPath, licensePath, noticePath, outputPath string, buildDate time.Time) (err error) {
	output, err := b.createOutput(outputPath)
	if err != nil {
		return fmt.Errorf("create archive: %w", err)
	}
	compressed := gzip.NewWriter(output)
	compressed.Header = gzip.Header{OS: 255} // no name, time or system
	archive := tar.NewWriter(compressed)
	defer func() {
		err = errors.Join(err,
			closed("tar writer", archive),
			closed("gzip writer", compressed),
			closed("archive output", output))
	}()

	// In name order.
	for _, entry := range []archiveEntry{
		{name: licenseFile, source: licensePath, mode: 0o644},
		{name: noticeFile, source: noticePath, mode: 0o644},
		{name: "pi-worker", source: binaryPath, mode: 0o755},
	} {
		if err := b.addEntry(archive, entry, buildDate); err != nil {
			return err
		}
	}
	return nil
}

// closed closes c and names it in the error.
func closed(name string, c io.Closer) error {
	if err := c.Close(); err != nil {
		return fmt.Errorf("close %s: %w", name, err)
	}
	return nil
}

func (b builder) addEntry(archive *tar.Writer, entry archiveEntry, modTime time.Time) error {
	source, info, err := b.openEntry(entry)
	if err != nil {
		return err
	}
	writeErr := writeEntry(archive, entry, source, &tar.Header{
		Name:    entry.name,
		Size:    info.Size(),
		Mode:    entry.mode,
		ModTime: modTime,
	})
	return errors.Join(writeErr, closed("archive source "+entry.name, source))
}

func writeEntry(archive *tar.Writer, entry archiveEntry, source io.Reader, header *tar.Header) error {
	if err := archive.WriteHeader(header); err != nil {
		return fmt.Errorf("write archive header %s: %w", entry.name, err)
	}
	if _, err := io.Copy(archive, source); err != nil {
		return fmt.Errorf("write archive content %s: %w", entry.name, err)
	}
	return nil
}

// openEntry opens the source of entry and describes what was opened. The source
// must be a regular file and no link, before and after the open.
func (b builder) openEntry(entry archiveEntry) (sourceFile, os.FileInfo, error) {
	before, err := os.Lstat(entry.source)
	switch {
	case err != nil:
		return nil, nil, fmt.Errorf("read archive source %s: %w", entry.name, err)
	case before.Mode()&os.ModeSymlink != 0:
		return nil, nil, fmt.Errorf("read archive source %s: source is a symlink", entry.name)
	case !before.Mode().IsRegular():
		return nil, nil, fmt.Errorf("read archive source %s: source is not a regular file", entry.name)
	}
	source, err := b.openSource(entry.source)
	if err != nil {
		return nil, nil, fmt.Errorf("open archive source %s: %w", entry.name, err)
	}
	opened, err := checkOpened(entry, source, before)
	if err != nil {
		return nil, nil, errors.Join(err, closed("archive source "+entry.name, source))
	}
	return source, opened, nil
}

// checkOpened checks that source is the file seen before the open, and that the
// name still holds it.
func checkOpened(entry archiveEntry, source sourceFile, before os.FileInfo) (os.FileInfo, error) {
	opened, err := source.Stat()
	switch {
	case err != nil:
		return nil, fmt.Errorf("stat archive source %s: %w", entry.name, err)
	case !opened.Mode().IsRegular():
		return nil, fmt.Errorf("read archive source %s: opened source is not a regular file", entry.name)
	case !os.SameFile(before, opened):
		return nil, fmt.Errorf("read archive source %s: source changed while opening", entry.name)
	}
	current, err := os.Lstat(entry.source)
	switch {
	case err != nil:
		return nil, fmt.Errorf("read archive source %s: %w", entry.name, err)
	case current.Mode()&os.ModeSymlink != 0:
		return nil, fmt.Errorf("read archive source %s: source is a symlink", entry.name)
	case !current.Mode().IsRegular() || !os.SameFile(current, opened):
		return nil, fmt.Errorf("read archive source %s: source changed while opening", entry.name)
	}
	return opened, nil
}
