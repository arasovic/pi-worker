package durable

import (
	"encoding/json"
	"errors"
	"io"
)

var errTrailingData = errors.New("trailing data after document")

// DecodeStrict decodes the single JSON document in r into v. It rejects unknown
// fields and any data after the document.
func DecodeStrict(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	return RequireEnd(dec)
}

// RequireEnd fails unless dec has nothing left after the document it decoded.
// Use it alone only for a document that may carry unknown fields.
func RequireEnd(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errTrailingData
		}
		return err
	}
	return nil
}
