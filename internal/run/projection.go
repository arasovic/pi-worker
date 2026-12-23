package run

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/arasovic/pi-worker/internal/pi"
)

// PromptCap is the largest prompt a run record keeps, in bytes. A longer
// prompt is cut and marked truncated there. The worker always receives the
// full prompt.
const PromptCap = 4096

// TaskProjection is what a run record keeps of one task. It holds a bounded
// prompt and the path, size and hash of each carried file, never the content.
type TaskProjection struct {
	Model           string        `json:"model"`
	ThinkingLevel   string        `json:"thinkingLevel"`
	Prompt          string        `json:"prompt"`
	PromptTruncated bool          `json:"promptTruncated"`
	WritesDeclared  bool          `json:"writesDeclared"`
	Writes          []string      `json:"writes,omitempty"`
	Data            []pi.DataFile `json:"data,omitempty"`
}

// ProjectTasks builds the records. WritesDeclared keeps "declared nothing" apart
// from "declared that it writes nothing".
func ProjectTasks(tasks []Task) []TaskProjection {
	projected := make([]TaskProjection, len(tasks))
	for i, task := range tasks {
		prompt, truncated := capPrompt(task.Prompt)
		data := make([]pi.DataFile, 0, len(task.Data))
		for _, file := range task.Data {
			sum := sha256.Sum256(file.Content)
			data = append(data, pi.DataFile{Path: file.Path, Bytes: len(file.Content), SHA256: hex.EncodeToString(sum[:])})
		}
		projected[i] = TaskProjection{
			Model:           task.Model,
			ThinkingLevel:   string(task.ThinkingLevel),
			Prompt:          prompt,
			PromptTruncated: truncated,
			WritesDeclared:  task.Writes.Declared,
			Writes:          task.Writes.Paths,
			Data:            data,
		}
	}
	return projected
}

// capPrompt bounds a recorded prompt to PromptCap bytes and reports whether it
// cut anything.
func capPrompt(prompt string) (string, bool) {
	if len(prompt) <= PromptCap {
		return prompt, false
	}
	return pi.TruncateUTF8(prompt, PromptCap), true
}
