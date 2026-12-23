package releaseartifact

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var testDate = time.Date(2026, 8, 11, 0, 0, 0, 0, time.UTC)

// sources are the three files of an archive.
type sources struct{ binary, license, notice string }

func writeSources(t *testing.T) sources {
	t.Helper()
	dir := t.TempDir()
	s := sources{filepath.Join(dir, "binary"), filepath.Join(dir, licenseFile), filepath.Join(dir, noticeFile)}
	writeFile(t, s.binary, "binary-content")
	writeFile(t, s.license, "license-content")
	writeFile(t, s.notice, "notice-content")
	return s
}

// archive runs createArchive over s with build and returns the written bytes.
func (s sources) archive(t *testing.T, build builder) ([]byte, error) {
	t.Helper()
	output := filepath.Join(t.TempDir(), "archive.tar.gz")
	if err := build.createArchive(s.binary, s.license, s.notice, output, testDate); err != nil {
		return nil, err
	}
	return []byte(readFile(t, output)), nil
}

type archivedFile struct {
	name, data   string
	mode         int64
	uid, gid     int
	uname, gname string
	modTime      time.Time
}

func readArchive(t *testing.T, data []byte) (gzip.Header, []archivedFile) {
	t.Helper()
	compressed, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("read gzip header: %v", err)
	}
	archive := tar.NewReader(compressed)
	var files []archivedFile
	for {
		header, err := archive.Next()
		if err == io.EOF {
			return compressed.Header, files
		}
		if err != nil {
			t.Fatalf("read tar entry: %v", err)
		}
		content, err := io.ReadAll(archive)
		if err != nil {
			t.Fatalf("read %s: %v", header.Name, err)
		}
		files = append(files, archivedFile{header.Name, string(content), header.Mode, header.Uid, header.Gid, header.Uname, header.Gname, header.ModTime.UTC()})
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
