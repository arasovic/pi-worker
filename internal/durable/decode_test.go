package durable

import (
	"strings"
	"testing"
)

func TestDecodeStrict(t *testing.T) {
	for input, want := range map[string]string{
		`{"a":1}`:          "",
		"{\"a\":1}\n":      "",
		`{"a":1,"b":2}`:    `json: unknown field "b"`,
		`{"a":1} {"a":2}`:  "trailing data after document",
		`{"a":1} nonsense`: "invalid character 'o' in literal null (expecting 'u')",
		``:                 "EOF",
	} {
		var v struct {
			A int `json:"a"`
		}
		got := ""
		if err := DecodeStrict(strings.NewReader(input), &v); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("DecodeStrict(%q) = %q, want %q", input, got, want)
		}
	}
}
