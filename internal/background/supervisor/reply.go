package supervisor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/durable"
)

// replySchemaVersion is the only version of the reply frame.
const replySchemaVersion = 1

// reply answers a request with an accepted snapshot or with the reason for a
// rejection, never both.
type reply struct {
	snapshot snapshot.Snapshot
	reason   string
}

func (r reply) accepted() bool { return r.reason == "" }

// replyJSON is the reply frame as written, with one of the two keys.
type replyJSON struct {
	SchemaVersion int                `json:"schemaVersion"`
	Snapshot      *snapshot.Snapshot `json:"accepted,omitempty"`
	Reason        *string            `json:"rejected,omitempty"`
}

// replyDecodeJSON is the reply frame as read. Raw values keep an absent key
// apart from an explicit null.
type replyDecodeJSON struct {
	SchemaVersion int             `json:"schemaVersion"`
	Accepted      json.RawMessage `json:"accepted"`
	Rejected      json.RawMessage `json:"rejected"`
}

func encodeAccepted(snap snapshot.Snapshot) ([]byte, error) {
	if err := snap.Validate(); err != nil {
		return nil, fmt.Errorf("encode supervisor start reply: validate snapshot: %w", err)
	}
	if snap.State != snapshot.RunAccepted {
		return nil, fmt.Errorf("encode supervisor start reply: snapshot state must be %q, got %q", snapshot.RunAccepted, snap.State)
	}
	return marshalReply(reply{snapshot: snap})
}

func encodeRejected(reason string) ([]byte, error) {
	if !utf8.ValidString(reason) {
		return nil, fmt.Errorf("encode supervisor start reply: reason is not valid UTF-8")
	}
	if strings.TrimSpace(reason) == "" {
		return nil, fmt.Errorf("encode supervisor start reply: reason must not be blank")
	}
	return marshalReply(reply{reason: reason})
}

func marshalReply(r reply) ([]byte, error) {
	wire := replyJSON{SchemaVersion: replySchemaVersion}
	if r.accepted() {
		wire.Snapshot = &r.snapshot
	} else {
		wire.Reason = &r.reason
	}
	data, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("encode supervisor start reply: %w", err)
	}
	return data, nil
}

// decodeReply reads one reply frame. It refuses unknown fields, trailing data,
// both or neither key, a null value and a snapshot that is not a valid accepted
// one.
func decodeReply(data []byte) (reply, error) {
	fail := func(err error) (reply, error) {
		return reply{}, fmt.Errorf("decode supervisor start reply: %w", err)
	}
	if !utf8.Valid(data) {
		return fail(fmt.Errorf("input is not valid UTF-8"))
	}
	var wire replyDecodeJSON
	if err := durable.DecodeStrict(bytes.NewReader(data), &wire); err != nil {
		return fail(err)
	}
	if wire.SchemaVersion != replySchemaVersion {
		return fail(fmt.Errorf("schemaVersion must be %d, got %d", replySchemaVersion, wire.SchemaVersion))
	}
	var r reply
	var err error
	switch {
	case wire.Accepted != nil && wire.Rejected != nil:
		err = fmt.Errorf("accepted and rejected are mutually exclusive")
	case wire.Accepted != nil:
		r.snapshot, err = decodeAccepted(wire.Accepted)
	case wire.Rejected != nil:
		r.reason, err = decodeRejected(wire.Rejected)
	default:
		err = fmt.Errorf("exactly one of accepted or rejected is required")
	}
	if err != nil {
		return fail(err)
	}
	return r, nil
}

func decodeAccepted(raw json.RawMessage) (snapshot.Snapshot, error) {
	var snap snapshot.Snapshot
	if isJSONNull(raw) {
		return snap, fmt.Errorf("accepted must not be null")
	}
	if err := durable.DecodeStrict(bytes.NewReader(raw), &snap); err != nil {
		return snapshot.Snapshot{}, fmt.Errorf("accepted: %w", err)
	}
	if err := snap.Validate(); err != nil {
		return snapshot.Snapshot{}, fmt.Errorf("accepted snapshot is invalid: %w", err)
	}
	if snap.State != snapshot.RunAccepted {
		return snapshot.Snapshot{}, fmt.Errorf("snapshot state must be %q, got %q", snapshot.RunAccepted, snap.State)
	}
	return snap, nil
}

func decodeRejected(raw json.RawMessage) (string, error) {
	if isJSONNull(raw) {
		return "", fmt.Errorf("rejected must not be null")
	}
	var reason string
	if err := json.Unmarshal(raw, &reason); err != nil {
		return "", fmt.Errorf("rejected: %w", err)
	}
	if !utf8.ValidString(reason) {
		return "", fmt.Errorf("rejected reason is not valid UTF-8")
	}
	if strings.TrimSpace(reason) == "" {
		return "", fmt.Errorf("rejected reason must not be blank")
	}
	return reason, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(raw, []byte("null"))
}
