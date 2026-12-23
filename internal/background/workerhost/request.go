package workerhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/durable"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// requestSchemaVersion is the only version of the request frame.
const requestSchemaVersion = 1

// request is the one task a host runs. It carries everything the host needs.
type request struct {
	workerID         int // labels the progress frames
	workspace        string
	model            string
	thinkingLevel    pi.ThinkingLevel
	prompt           string
	piExecutable     string
	executionTimeout time.Duration
	debugLog         string // debugLog and debugStart are set together or not at all
	debugStart       time.Time
	transcriptDir    string // <run directory>/worker-<workerID>, or empty for none
}

// requestJSON is the request frame.
type requestJSON struct {
	SchemaVersion    int       `json:"schemaVersion"`
	WorkerID         int       `json:"workerId"`
	Workspace        string    `json:"workspace"`
	Model            string    `json:"model"`
	ThinkingLevel    string    `json:"thinkingLevel,omitempty"`
	Prompt           string    `json:"prompt"`
	PiExecutable     string    `json:"piExecutable"`
	ExecutionTimeout string    `json:"executionTimeout"`
	DebugLog         string    `json:"debugLog,omitempty"`
	DebugStart       time.Time `json:"debugStart,omitzero"`
	TranscriptDir    string    `json:"transcriptDir,omitempty"`
}

func encodeRequest(req request) ([]byte, error) {
	if err := validateRequest(req); err != nil {
		return nil, fmt.Errorf("encode worker host request: %w", err)
	}
	data, err := json.Marshal(requestJSON{
		SchemaVersion:    requestSchemaVersion,
		WorkerID:         req.workerID,
		Workspace:        req.workspace,
		Model:            req.model,
		ThinkingLevel:    string(req.thinkingLevel),
		Prompt:           req.prompt,
		PiExecutable:     req.piExecutable,
		ExecutionTimeout: req.executionTimeout.String(),
		DebugLog:         req.debugLog,
		DebugStart:       req.debugStart,
		TranscriptDir:    req.transcriptDir,
	})
	if err != nil {
		return nil, fmt.Errorf("encode worker host request: %w", err)
	}
	return data, nil
}

// decodeRequest reads one request frame. It refuses unknown fields, trailing
// data and invalid values.
func decodeRequest(data []byte) (request, error) {
	req, err := parseRequest(data)
	if err == nil {
		err = validateRequest(req)
	}
	if err != nil {
		return request{}, fmt.Errorf("decode worker host request: %w", err)
	}
	return req, nil
}

// parseRequest turns a frame into a request without judging its values.
func parseRequest(data []byte) (request, error) {
	if !utf8.Valid(data) {
		return request{}, fmt.Errorf("input is not valid UTF-8")
	}
	var wire requestJSON
	if err := durable.DecodeStrict(bytes.NewReader(data), &wire); err != nil {
		return request{}, err
	}
	if wire.SchemaVersion != requestSchemaVersion {
		return request{}, fmt.Errorf("schemaVersion must be %d, got %d", requestSchemaVersion, wire.SchemaVersion)
	}
	timeout, err := time.ParseDuration(wire.ExecutionTimeout)
	if err != nil {
		return request{}, fmt.Errorf("executionTimeout is not a valid duration: %q", wire.ExecutionTimeout)
	}
	return request{
		workerID:         wire.WorkerID,
		workspace:        wire.Workspace,
		model:            wire.Model,
		thinkingLevel:    pi.ThinkingLevel(wire.ThinkingLevel),
		prompt:           wire.Prompt,
		piExecutable:     wire.PiExecutable,
		executionTimeout: timeout,
		debugLog:         wire.DebugLog,
		debugStart:       wire.DebugStart,
		transcriptDir:    wire.TranscriptDir,
	}, nil
}

// validateRequest applies to both directions. Its checks repeat those of
// pi.Worker, so a request it refuses never reaches a host.
func validateRequest(req request) error {
	if req.workerID <= 0 {
		return fmt.Errorf("workerId must be positive, got %d", req.workerID)
	}
	if req.workspace == "" {
		return fmt.Errorf("workspace is required")
	}
	if req.model == "" {
		return fmt.Errorf("model is required")
	}
	if _, _, ok := pi.SplitModelSelector(req.model); !ok {
		return fmt.Errorf("model must be provider/id with non-empty halves")
	}
	if req.thinkingLevel != "" {
		if _, ok := pi.ParseThinkingLevel(string(req.thinkingLevel)); !ok {
			return fmt.Errorf("thinkingLevel is not a valid Pi thinking level")
		}
	}
	if !utf8.ValidString(req.prompt) {
		return fmt.Errorf("prompt is not valid UTF-8")
	}
	if strings.TrimSpace(req.prompt) == "" {
		return fmt.Errorf("prompt must not be blank")
	}
	if req.piExecutable == "" {
		return fmt.Errorf("piExecutable is required")
	}
	if req.executionTimeout <= 0 {
		return fmt.Errorf("executionTimeout must be positive, got %s", req.executionTimeout)
	}
	return validateRunFiles(req)
}

// validateRunFiles checks the two paths under the run directory, which is named
// by its run id.
func validateRunFiles(req request) error {
	if (req.debugLog == "") != req.debugStart.IsZero() {
		return fmt.Errorf("debugLog and debugStart must be set together")
	}
	if req.debugLog != "" && (!isCleanAbs(req.debugLog) || filepath.Base(req.debugLog) != runlog.DebugLogFileName) {
		return fmt.Errorf("debugLog must be a clean absolute path to a %s file", runlog.DebugLogFileName)
	}
	if req.transcriptDir == "" {
		return nil
	}
	runDir := filepath.Dir(req.transcriptDir)
	_, runIDErr := runlog.ParseRunID(filepath.Base(runDir))
	if !isCleanAbs(req.transcriptDir) || runIDErr != nil ||
		req.transcriptDir != filepath.Join(runDir, runlog.WorkerDirName(req.workerID)) ||
		(req.debugLog != "" && filepath.Dir(req.debugLog) != runDir) {
		return fmt.Errorf("transcriptDir must be a clean absolute path to the run directory's %s directory", runlog.WorkerDirName(req.workerID))
	}
	return nil
}

func isCleanAbs(path string) bool { return filepath.IsAbs(path) && filepath.Clean(path) == path }
