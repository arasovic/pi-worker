package releaseartifact

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCreateArchiveIsReproducible(t *testing.T) {
	s := writeSources(t)
	first, err := s.archive(t, newBuilder())
	if err != nil {
		t.Fatalf("createArchive() error = %v", err)
	}
	second, err := s.archive(t, newBuilder())
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("second archive = %d bytes, %v, want the %d bytes of the first", len(second), err, len(first))
	}

	header, files := readArchive(t, first)
	if want := (gzip.Header{OS: 255}); !reflect.DeepEqual(header, want) {
		t.Errorf("gzip header = %+v, want %+v", header, want)
	}
	want := []archivedFile{
		{name: "LICENSE", data: "license-content", mode: 0o644, modTime: testDate},
		{name: "THIRD_PARTY_NOTICES", data: "notice-content", mode: 0o644, modTime: testDate},
		{name: "pi-worker", data: "binary-content", mode: 0o755, modTime: testDate},
	}
	if !slices.Equal(files, want) {
		t.Errorf("files = %+v, want %+v", files, want)
	}
}

func TestCreateArchiveTakesTheSizeFromTheOpenedFile(t *testing.T) {
	s := writeSources(t)
	build := newBuilder()
	build.openSource = func(path string) (sourceFile, error) {
		if path == s.license {
			writeFile(t, path, "rewritten")
		}
		return os.Open(path)
	}
	data, err := s.archive(t, build)
	if err != nil {
		t.Fatalf("createArchive() error = %v", err)
	}
	if _, files := readArchive(t, data); files[0].data != "rewritten" {
		t.Fatalf("LICENSE = %q, want %q", files[0].data, "rewritten")
	}
}

func TestCreateArchiveRefusesUnsafeSources(t *testing.T) {
	// moveAndLink puts a link to the same bytes where the file was.
	moveAndLink := func(t *testing.T, path string) {
		moved := path + ".moved"
		if err := os.Rename(path, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(moved, path); err != nil {
			t.Fatal(err)
		}
	}
	replace := func(t *testing.T, path string) {
		writeFile(t, path+".other", "license-content")
		if err := os.Rename(path+".other", path); err != nil {
			t.Fatal(err)
		}
	}
	// onOpen changes the license while the builder opens it.
	onOpen := func(before, after func(*testing.T, string)) func(*testing.T, *builder, string) {
		return func(t *testing.T, build *builder, license string) {
			build.openSource = func(path string) (sourceFile, error) {
				if path == license && before != nil {
					before(t, path)
				}
				file, err := os.Open(path)
				if path == license && after != nil {
					after(t, path)
				}
				return file, err
			}
		}
	}
	for _, test := range []struct {
		name  string
		setUp func(t *testing.T, build *builder, license string)
		want  string
	}{
		{"missing", func(t *testing.T, _ *builder, license string) {
			if err := os.Remove(license); err != nil {
				t.Fatal(err)
			}
		}, "read archive source LICENSE"},
		{"symlink", func(t *testing.T, _ *builder, license string) { moveAndLink(t, license) }, "source is a symlink"},
		{"directory", func(t *testing.T, build *builder, license string) {
			if err := os.Remove(license); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(license, 0o700); err != nil {
				t.Fatal(err)
			}
		}, "source is not a regular file"},
		{"cannot be opened", func(_ *testing.T, build *builder, _ string) {
			build.openSource = func(string) (sourceFile, error) { return nil, errors.New("denied") }
		}, "open archive source LICENSE: denied"},
		{"replaced before the open", onOpen(replace, nil), "source changed while opening"},
		{"replaced after the open", onOpen(nil, replace), "source changed while opening"},
		{"linked after the open", onOpen(nil, moveAndLink), "source is a symlink"},
		{"a directory is what opens", func(_ *testing.T, build *builder, license string) {
			build.openSource = func(string) (sourceFile, error) { return os.Open(filepath.Dir(license)) }
		}, "opened source is not a regular file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := writeSources(t)
			build := newBuilder()
			test.setUp(t, &build, s.license)
			if _, err := s.archive(t, build); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("createArchive() error = %v, want one containing %q", err, test.want)
			}
		})
	}
}

type brokenWriter struct{ writeErr, closeErr error }

func (w brokenWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return len(p), nil
}

func (w brokenWriter) Close() error { return w.closeErr }

type brokenSource struct {
	*os.File
	closeErr error
}

func (s brokenSource) Close() error { return errors.Join(s.File.Close(), s.closeErr) }

// A truncated archive must not pass for a complete one.
func TestCreateArchiveReportsEveryError(t *testing.T) {
	writeErr, closeErr := errors.New("write failed"), errors.New("close failed")
	output := func(writer io.WriteCloser, err error) func(*builder) {
		return func(build *builder) {
			build.createOutput = func(string) (io.WriteCloser, error) { return writer, err }
		}
	}
	for _, test := range []struct {
		name  string
		setUp func(*builder)
		want  []error
	}{
		{"create output", output(nil, writeErr), []error{writeErr}},
		{"write and close output", output(brokenWriter{writeErr, closeErr}, nil), []error{writeErr, closeErr}},
		{"close output", output(brokenWriter{closeErr: closeErr}, nil), []error{closeErr}},
		{"close source", func(build *builder) {
			build.openSource = func(path string) (sourceFile, error) {
				file, err := os.Open(path)
				return brokenSource{file, closeErr}, err
			}
		}, []error{closeErr}},
	} {
		t.Run(test.name, func(t *testing.T) {
			build := newBuilder()
			test.setUp(&build)
			_, err := writeSources(t).archive(t, build)
			for _, want := range test.want {
				if !errors.Is(err, want) {
					t.Errorf("createArchive() error = %v, want %v in it", err, want)
				}
			}
		})
	}
}
