package roleproc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// FrameLimit is the largest payload of one role protocol frame.
const FrameLimit = 64 << 20

// errFrameTooLarge reports a payload, or an announced length, above the limit.
var errFrameTooLarge = errors.New("frame payload exceeds limit")

// WriteFrame writes payload after its length as a big-endian uint32. A payload
// above FrameLimit is refused before anything is written.
func WriteFrame(w io.Writer, payload []byte) error { return writeFrame(w, payload, FrameLimit) }

func writeFrame(w io.Writer, payload []byte, limit int) error {
	if len(payload) > limit {
		return errFrameTooLarge
	}
	if _, err := w.Write(binary.BigEndian.AppendUint32(nil, uint32(len(payload)))); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// ReadFrame reads one frame. An announced length above FrameLimit is refused
// before anything is allocated. A stream that ends between frames returns io.EOF
// itself, and one that ends inside a frame returns a wrapped error.
func ReadFrame(r io.Reader) ([]byte, error) { return readFrame(r, FrameLimit) }

func readFrame(r io.Reader, limit int) ([]byte, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err == io.EOF {
		return nil, io.EOF
	} else if err != nil {
		return nil, fmt.Errorf("read prefix: %w", err)
	}
	length := binary.BigEndian.Uint32(prefix[:])
	if uint64(length) > uint64(limit) {
		return nil, errFrameTooLarge
	}
	if length == 0 {
		return nil, nil
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, fmt.Errorf("read payload: %w", err)
	}
	return payload, nil
}
