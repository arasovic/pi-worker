package roleproc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

// FrameLimit is the largest payload of one role protocol frame.
const FrameLimit = 64 << 20

// ErrFrameTooLarge reports a payload, or an announced length, above the limit.
var ErrFrameTooLarge = errors.New("frame payload exceeds limit")

// WriteFrame writes payload after its length as a big-endian uint32. A payload
// above limit is refused before anything is written.
func WriteFrame(w io.Writer, payload []byte, limit int) error {
	if w == nil {
		return fmt.Errorf("writer must not be nil")
	}
	if limit <= 0 {
		return fmt.Errorf("limit must be positive")
	}
	if len(payload) > limit || uint64(len(payload)) > math.MaxUint32 {
		return ErrFrameTooLarge
	}
	if err := writeFull(w, binary.BigEndian.AppendUint32(nil, uint32(len(payload)))); err != nil {
		return err
	}
	return writeFull(w, payload)
}

// writeFull writes all of data. A write that makes no progress is an error.
func writeFull(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(data) {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// ReadFrame reads one frame. An announced length above limit is refused before
// anything is allocated. A stream that ends between frames returns io.EOF
// itself, and one that ends inside a frame returns a wrapped error.
func ReadFrame(r io.Reader, limit int) ([]byte, error) {
	if r == nil {
		return nil, fmt.Errorf("reader must not be nil")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("limit must be positive")
	}
	var prefix [4]byte
	if n, err := io.ReadFull(r, prefix[:]); err != nil {
		if n == 0 && errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("read prefix: %w", err)
	}
	length := binary.BigEndian.Uint32(prefix[:])
	if uint64(length) > uint64(limit) {
		return nil, ErrFrameTooLarge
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
