package roleproc

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestFrameWireForm(t *testing.T) {
	payloads := []string{"abc", "", "12345678"}
	var wire bytes.Buffer
	oneByte := writerFunc(func(p []byte) (int, error) { return wire.Write(p[:min(len(p), 1)]) })
	for _, payload := range payloads {
		if err := WriteFrame(oneByte, []byte(payload), 8); err != nil {
			t.Fatalf("WriteFrame(%q): %v", payload, err)
		}
	}
	if got, want := wire.String(), "\x00\x00\x00\x03abc\x00\x00\x00\x00\x00\x00\x00\x0812345678"; got != want {
		t.Fatalf("wire = %q, want %q", got, want)
	}
	r := iotest.OneByteReader(&wire)
	for _, want := range payloads {
		if got, err := ReadFrame(r, 8); err != nil || string(got) != want {
			t.Fatalf("ReadFrame = %q, %v, want %q", got, err, want)
		}
	}
	// Callers compare the clean end of a stream with ==.
	if _, err := ReadFrame(r, 8); err != io.EOF {
		t.Fatalf("ReadFrame at the end = %v, want io.EOF itself", err)
	}
}

func TestWriteFrameFailures(t *testing.T) {
	failure := errors.New("write failed")
	var written int
	for _, tc := range []struct {
		name    string
		writer  io.Writer
		payload string
		limit   int
		want    error // nil means any error
	}{
		{"above the limit", writerFunc(func(p []byte) (int, error) { written += len(p); return len(p), nil }), "123456789", 8, errFrameTooLarge},
		{"no progress", writerFunc(func([]byte) (int, error) { return 0, nil }), "x", 8, io.ErrShortWrite},
		{"more written than given", writerFunc(func(p []byte) (int, error) { return len(p) + 1, nil }), "x", 8, io.ErrShortWrite},
		{"writer error", writerFunc(func([]byte) (int, error) { return 0, failure }), "x", 8, failure},
		{"nil writer", nil, "x", 8, nil},
		{"zero limit", io.Discard, "", 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := WriteFrame(tc.writer, []byte(tc.payload), tc.limit)
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("WriteFrame = %v, want %v", err, tc.want)
			}
		})
	}
	if written != 0 {
		t.Fatalf("a refused payload wrote %d bytes, want none", written)
	}
}

func TestReadFrameFailures(t *testing.T) {
	failure := errors.New("read failed")
	stream := func(data string, then error) io.Reader {
		if then == nil {
			return strings.NewReader(data)
		}
		return io.MultiReader(strings.NewReader(data), iotest.ErrReader(then))
	}
	for _, tc := range []struct {
		name   string
		reader io.Reader
		limit  int
		want   error // nil means any error
	}{
		{"cut inside the length", stream("\x00\x01", nil), 8, io.ErrUnexpectedEOF},
		{"cut inside the payload", stream("\x00\x00\x00\x04ab", nil), 8, io.ErrUnexpectedEOF},
		{"no payload after the length", stream("\x00\x00\x00\x04", nil), 8, nil},
		{"error inside the length", stream("\x00\x00", failure), 8, failure},
		{"error inside the payload", stream("\x00\x00\x00\x04ab", failure), 8, failure},
		// The payload is not read: that would return the read failure.
		{"one above the limit", stream("\x00\x00\x00\x09", failure), 8, errFrameTooLarge},
		{"largest announced length", stream("\xff\xff\xff\xff", failure), 8, errFrameTooLarge},
		{"nil reader", nil, 8, nil},
		{"negative limit", stream("", nil), -1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ReadFrame(tc.reader, tc.limit)
			if err == nil || err == io.EOF || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("ReadFrame = %v, want %v and never a bare io.EOF", err, tc.want)
			}
		})
	}
}
