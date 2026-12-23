package supervisor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/durable"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// requestSchemaVersion is the only version of the request frame.
const requestSchemaVersion = 1

// requestJSON is the request frame.
type requestJSON struct {
	SchemaVersion    int           `json:"schemaVersion"`
	RunID            string        `json:"runId"`
	AcceptedAt       time.Time     `json:"acceptedAt"`
	Workspace        string        `json:"workspace"`
	Tasks            []taskJSON    `json:"tasks"`
	Verify           []string      `json:"verify,omitempty"`
	ExecutionTimeout string        `json:"executionTimeout"`
	BackgroundRoot   string        `json:"backgroundRoot"`
	AdmissionRoot    string        `json:"admissionRoot"`
	MaxModelWorkers  int           `json:"maxModelWorkers"`
	Worktree         *worktreeJSON `json:"worktree,omitempty"`
	PiExecutable     string        `json:"piExecutable"`
	Debug            bool          `json:"debug"`
	NoTranscript     bool          `json:"noTranscript,omitempty"`
	// RunlogDir is what an older starter sends. It is ignored, and stays
	// because the decoder refuses unknown fields.
	RunlogDir string `json:"runlogDir,omitempty"`
}

type taskJSON struct {
	Prompt         string         `json:"prompt"`
	Model          string         `json:"model"`
	ThinkingLevel  string         `json:"thinkingLevel,omitempty"`
	WritesDeclared bool           `json:"writesDeclared"`
	Writes         []string       `json:"writes,omitempty"`
	Data           []dataFileJSON `json:"data,omitempty"`
}

// dataFileJSON carries Content as base64, which encoding/json does for []byte.
type dataFileJSON struct {
	Path    string `json:"path"`
	Content []byte `json:"content"`
}

type worktreeJSON struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Head   string `json:"head"`
}

func encodeRequest(req Request) ([]byte, error) {
	if err := validateRequest(req); err != nil {
		return nil, fmt.Errorf("encode supervisor start request: %w", err)
	}
	data, err := json.Marshal(req.toJSON())
	if err != nil {
		return nil, fmt.Errorf("encode supervisor start request: %w", err)
	}
	return data, nil
}

// decodeRequest reads one request frame. It refuses unknown fields, trailing
// data and invalid values.
func decodeRequest(data []byte) (Request, error) {
	fail := func(err error) (Request, error) {
		return Request{}, fmt.Errorf("decode supervisor start request: %w", err)
	}
	if !utf8.Valid(data) {
		return fail(fmt.Errorf("input is not valid UTF-8"))
	}
	var wire requestJSON
	if err := durable.DecodeStrict(bytes.NewReader(data), &wire); err != nil {
		return fail(err)
	}
	if wire.SchemaVersion != requestSchemaVersion {
		return fail(fmt.Errorf("schemaVersion must be %d, got %d", requestSchemaVersion, wire.SchemaVersion))
	}
	req, err := wire.toRequest()
	if err != nil {
		return fail(err)
	}
	if err := validateRequest(req); err != nil {
		return fail(err)
	}
	return req, nil
}

func (req Request) toJSON() requestJSON {
	wire := requestJSON{
		SchemaVersion:    requestSchemaVersion,
		RunID:            req.RunID,
		AcceptedAt:       req.AcceptedAt,
		Workspace:        req.Workspace,
		Verify:           req.Verify,
		ExecutionTimeout: req.ExecutionTimeout.String(),
		BackgroundRoot:   req.BackgroundRoot,
		AdmissionRoot:    req.AdmissionRoot,
		MaxModelWorkers:  req.MaxModelWorkers,
		PiExecutable:     req.PiExecutable,
		Debug:            req.Debug,
		NoTranscript:     req.NoTranscript,
	}
	for _, task := range req.Tasks {
		wired := taskJSON{
			Prompt:         task.Prompt,
			Model:          task.Model,
			ThinkingLevel:  string(task.ThinkingLevel),
			WritesDeclared: task.Writes.Declared,
			Writes:         task.Writes.Paths,
		}
		for _, file := range task.Data {
			wired.Data = append(wired.Data, dataFileJSON{Path: file.Path, Content: file.Content})
		}
		wire.Tasks = append(wire.Tasks, wired)
	}
	if w := req.Worktree; w != nil {
		wire.Worktree = &worktreeJSON{Name: w.Name, Path: w.Path, Branch: w.Branch, Head: w.Head}
	}
	return wire
}

// toRequest returns a request that shares no memory with wire.
func (wire requestJSON) toRequest() (Request, error) {
	timeout, err := time.ParseDuration(wire.ExecutionTimeout)
	if err != nil {
		return Request{}, fmt.Errorf("executionTimeout is not a valid duration: %q", wire.ExecutionTimeout)
	}
	req := Request{
		RunID:            wire.RunID,
		AcceptedAt:       wire.AcceptedAt,
		Workspace:        wire.Workspace,
		Verify:           slices.Clone(wire.Verify),
		ExecutionTimeout: timeout,
		BackgroundRoot:   wire.BackgroundRoot,
		AdmissionRoot:    wire.AdmissionRoot,
		MaxModelWorkers:  wire.MaxModelWorkers,
		PiExecutable:     wire.PiExecutable,
		Debug:            wire.Debug,
		NoTranscript:     wire.NoTranscript,
	}
	for _, task := range wire.Tasks {
		unwired := run.Task{
			Prompt:        task.Prompt,
			Model:         task.Model,
			ThinkingLevel: pi.ThinkingLevel(task.ThinkingLevel),
			Writes:        run.WriteDeclaration{Declared: task.WritesDeclared, Paths: slices.Clone(task.Writes)},
		}
		for _, file := range task.Data {
			unwired.Data = append(unwired.Data, run.DataFile{Path: file.Path, Content: slices.Clone(file.Content)})
		}
		req.Tasks = append(req.Tasks, unwired)
	}
	if w := wire.Worktree; w != nil {
		req.Worktree = &worktree.Prepared{Name: w.Name, Path: w.Path, Branch: w.Branch, Head: w.Head}
	}
	return req, nil
}
