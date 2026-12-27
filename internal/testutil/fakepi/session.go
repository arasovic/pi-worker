package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// errExit ends the process at an exit step.
var errExit = errors.New("exit step")

// request is what fakepi reads of a request.
type request struct {
	ID   string `json:"id,omitempty"`
	Type string `json:"type"`
}

// session answers the requests of one process from the script.
type session struct {
	script script.Script
	next   map[string]int             // the next of the TriggerSequences of a request type
	file   string                     // the session file, empty without a session directory
	shell  atomic.Pointer[os.Process] // what the last shell step started
	out    io.Writer
}

func newSession(dir string, out io.Writer) (*session, error) {
	s := &session{next: map[string]int{}, out: out}
	if dir != "" {
		s.file = filepath.Join(dir, "fakepi-session.jsonl")
	}
	if path := os.Getenv("FAKEPI_SCRIPT"); path != "" {
		if err := readJSON(path, &s.script); err != nil {
			return nil, fmt.Errorf("script: %w", err)
		}
	}
	if path := os.Getenv("FAKEPI_SEQUENCE_STATE"); path != "" {
		if err := readJSON(path, &s.next); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("sequence state: %w", err)
		}
	}
	return s, nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// serve answers requests until stdin ends.
func (s *session) serve(stdin io.Reader) error {
	lines := bufio.NewScanner(stdin)
	lines.Buffer(make([]byte, 64*1024), 128<<20)
	for lines.Scan() {
		var req request
		if json.Unmarshal(lines.Bytes(), &req) != nil {
			continue // the client under test never sends malformed requests
		}
		if err := s.answer(req); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) answer(req request) error {
	appendLine(os.Getenv("FAKEPI_LOG"), req)
	if req.Type == "prompt" {
		// Like Pi, the session file appears with the first prompt.
		appendLine(s.file, request{Type: req.Type})
	}
	if req.Type == "abort" {
		s.killShell()
	}
	steps, err := s.steps(req.Type)
	if err != nil {
		return err
	}
	if len(steps) == 0 {
		s.respond(req, script.Response{Success: true})
	}
	for _, step := range steps {
		if err := s.play(req, step); err != nil {
			return err
		}
	}
	return nil
}

// steps returns what the script plays for a request type. TriggerSequences win
// over Triggers. Each request takes the next sequence, and one that comes after
// the last gets none.
func (s *session) steps(requestType string) ([]script.Step, error) {
	sequences := s.script.TriggerSequences[requestType]
	if len(sequences) == 0 {
		return s.script.Triggers[requestType], nil
	}
	index := s.next[requestType]
	s.next[requestType]++
	if err := s.saveNext(); err != nil {
		return nil, fmt.Errorf("sequence state: %w", err)
	}
	if index >= len(sequences) {
		return nil, nil
	}
	return sequences[index], nil
}

// saveNext renames the state into place, because the worker can kill fakepi at
// any time and the next process must still find a whole file.
func (s *session) saveNext() error {
	path := os.Getenv("FAKEPI_SEQUENCE_STATE")
	if path == "" {
		return nil
	}
	if err := os.WriteFile(path+".tmp", mustMarshal(s.next), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// killShell kills a running shell step at once, as Pi does with a command.
func (s *session) killShell() {
	if shell := s.shell.Load(); shell != nil {
		_ = shell.Kill()
	}
}

func (s *session) play(req request, step script.Step) error {
	switch {
	case step.Exit:
		return errExit
	case step.WaitFile != "":
		for _, err := os.Stat(step.WaitFile); err != nil; _, err = os.Stat(step.WaitFile) {
			time.Sleep(10 * time.Millisecond)
		}
	case step.Shell != "":
		shell, err := startShell(step.Shell)
		s.shell.Store(shell)
		return err
	case step.SleepMS > 0:
		time.Sleep(time.Duration(step.SleepMS) * time.Millisecond)
	case step.Response != nil:
		response := *step.Response
		if req.Type == "get_state" && s.file != "" {
			response.Data = withSessionFile(response.Data, s.file)
		}
		s.respond(req, response)
	case len(step.Event) > 0:
		s.write(step.Event)
	case step.WriteFile != "":
		return os.WriteFile(step.WriteFile, []byte("stray\n"), 0o600)
	default:
		s.write([]byte(step.Raw))
	}
	return nil
}

func (s *session) respond(req request, r script.Response) {
	frame := map[string]any{
		"type":    "response",
		"command": cmp.Or(r.Command, req.Type),
		"success": r.Success,
	}
	if id := cmp.Or(r.ID, req.ID); id != "" {
		frame["id"] = id
	}
	if len(r.Data) > 0 {
		frame["data"] = r.Data
	}
	if r.Error != "" {
		frame["error"] = r.Error
	}
	s.write(mustMarshal(frame))
}

// write sends one line, and adds the line end when payload has none.
func (s *session) write(payload []byte) {
	if !bytes.HasSuffix(payload, []byte("\n")) {
		payload = append(bytes.Clone(payload), '\n')
	}
	_, _ = s.out.Write(payload)
}

// withSessionFile adds sessionFile to get_state data that is a JSON object
// without one. It returns other data unchanged, so that a script can send a
// malformed state.
func withSessionFile(data json.RawMessage, sessionFile string) json.RawMessage {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return data
	}
	if _, ok := fields["sessionFile"]; ok {
		return data
	}
	fields["sessionFile"] = mustMarshal(sessionFile)
	return mustMarshal(fields)
}

// appendLine adds one line to the file at path. An empty path is no file.
func appendLine(path string, line request) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(mustMarshal(line), '\n'))
}
