package run

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/pi"
)

// This is what a run record stores. A carried file appears without content.
func TestProjectTasks(t *testing.T) {
	got, err := json.Marshal(ProjectTasks([]Task{
		{Prompt: "one", Model: "m1", ThinkingLevel: pi.ThinkingOff},
		{Prompt: "two", Model: "m2", ThinkingLevel: pi.ThinkingMax, Writes: declaredPaths()},
		{Prompt: "three", Model: "m3", Writes: declaredPaths("a.txt"), Data: []DataFile{{Path: "s.txt", Content: []byte("secret")}}},
	}))

	want := `[{"model":"m1","thinkingLevel":"off","prompt":"one","promptTruncated":false,"writesDeclared":false},` +
		`{"model":"m2","thinkingLevel":"max","prompt":"two","promptTruncated":false,"writesDeclared":true},` +
		`{"model":"m3","thinkingLevel":"","prompt":"three","promptTruncated":false,"writesDeclared":true,"writes":["a.txt"],` +
		`"data":[{"path":"s.txt","byteCount":6,"sha256":"2bb80d537b1da3e38bd30361aa855686bde0eacd7162fef6a25fe97bf527a25b"}]}]`
	if err != nil || string(got) != want {
		t.Errorf("records:\n got %s, %v\nwant %s", got, err, want)
	}
}

func TestProjectTasksCapsThePrompt(t *testing.T) {
	full := strings.Repeat("A", PromptCap)
	// Each clef is 4 bytes, so the cap falls inside the last one.
	clefs := "a" + strings.Repeat("\U0001D11E", PromptCap/4)
	for _, test := range []struct {
		name, prompt, want string
		truncated          bool
	}{
		{"at the cap", full, full, false},
		{"over the cap", full + "tail", full, true},
		{"cut inside a character", clefs, clefs[:len(clefs)-4], true},
	} {
		got := ProjectTasks([]Task{{Prompt: test.prompt}})[0]
		if got.Prompt != test.want || got.PromptTruncated != test.truncated || !utf8.ValidString(got.Prompt) {
			t.Errorf("%s: %d bytes, truncated %v, want %d and %v", test.name, len(got.Prompt), got.PromptTruncated, len(test.want), test.truncated)
		}
	}
}
