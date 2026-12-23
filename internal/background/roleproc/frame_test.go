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
	for _, payload := range payloads {
		if err := writeFrame(&wire, []byte(payload), 8); err != nil {
			t.Fatalf("WriteFrame(%q): %v", payload, err)
		}
	}
	if got, want := wire.String(), "\x00\x00\x00\x03abc\x00\x00\x00\x00\x00\x00\x00\x0812345678"; got != want {
		t.Fatalf("wire = %q, want %q", got, want)
	}
	r := iotest.OneByteReader(&wire)
	for _, want := range payloads {
		if got, err := readFrame(r, 8); err != nil || string(got) != want {
			t.Fatalf("ReadFrame = %q, %v, want %q", got, err, want)
		}
	}
	// Callers compare the clean end of a stream with ==.
	if _, err := readFrame(r, 8); err != io.EOF {
		t.Fatalf("ReadFrame at the end = %v, want io.EOF itself", err)
	}
}

func TestWriteFrameFailures(t *testing.T) {
	var wire bytes.Buffer
	if err := writeFrame(&wire, []byte("123456789"), 8); err != errFrameTooLarge || wire.Len() != 0 {
		t.Errorf("above the limit: WriteFrame = %v after %d bytes, want a refusal and none", err, wire.Len())
	}
	failure := errors.New("write failed")
	broken := writerFunc(func([]byte) (int, error) { return 0, failure })
	if err := writeFrame(broken, []byte("x"), 8); err != failure {
		t.Errorf("WriteFrame = %v, want the writer's error", err)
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
		want   error // nil means any error
	}{
		{"cut inside the length", stream("\x00\x01", nil), io.ErrUnexpectedEOF},
		{"cut inside the payload", stream("\x00\x00\x00\x04ab", nil), io.ErrUnexpectedEOF},
		{"no payload after the length", stream("\x00\x00\x00\x04", nil), nil},
		{"error inside the length", stream("\x00\x00", failure), failure},
		{"error inside the payload", stream("\x00\x00\x00\x04ab", failure), failure},
		// The payload is not read: that would return the read failure.
		{"one above the limit", stream("\x00\x00\x00\x09", failure), errFrameTooLarge},
		{"largest announced length", stream("\xff\xff\xff\xff", failure), errFrameTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readFrame(tc.reader, 8)
			if err == nil || err == io.EOF || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("ReadFrame = %v, want %v and never a bare io.EOF", err, tc.want)
			}
		})
	}
}
