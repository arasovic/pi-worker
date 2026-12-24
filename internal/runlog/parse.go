package runlog

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

// record is what the readers need from one record file.
type record struct {
	// pid and createTime name the process that wrote the record. createTime is
	// zero when the start line has none.
	pid         int
	createTime  int64
	workers     []pi.ProcessIdentity
	descendants []pi.ProcessIdentity

	startedAt string
	workspace string
	tasks     int
	models    []string // distinct, in task order, never nil

	finished bool // the last line is a finish line
	// finishedAtMillis is zero when there is no finish line, or its finishedAt
	// does not parse.
	finishedAtMillis int64
	result           *run.Result // nil when the finish line carries none
}

// readRecord reads and parses one record file.
func (r Reader) readRecord(path string) (record, error) {
	data, err := r.readFile(path)
	if err != nil {
		return record{}, err
	}
	return parseRecord(data)
}

// parseRecord needs only a usable start line. A torn or malformed later line is
// skipped, so a record that is still being written can be read.
func parseRecord(data []byte) (record, error) {
	var lines []string
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return record{}, errors.New("record has no lines")
	}
	rec, err := parseStart(lines[0])
	if err != nil {
		return record{}, err
	}
	for _, line := range lines {
		rec.addProcess(line)
	}
	rec.parseFinish(lines[len(lines)-1])
	return rec, nil
}

func parseStart(line string) (record, error) {
	var start struct {
		Event      string `json:"event"`
		PID        int    `json:"pid"`
		CreateTime int64  `json:"createTime"`
	}
	if err := json.Unmarshal([]byte(line), &start); err != nil || start.Event != eventStart || start.PID <= 0 {
		return record{}, errors.New("record has no usable start line")
	}
	rec := record{pid: start.PID, createTime: start.CreateTime, models: []string{}}

	// Decoded apart from the fields above, so that a damaged display field
	// cannot change how the run is classified.
	var display struct {
		StartedAt string            `json:"startedAt"`
		Workspace string            `json:"workspace"`
		Tasks     []json.RawMessage `json:"tasks"`
	}
	if json.Unmarshal([]byte(line), &display) == nil {
		rec.startedAt = display.StartedAt
		rec.workspace = display.Workspace
		rec.tasks = len(display.Tasks)
		rec.models = taskModels(display.Tasks)
	}
	return rec, nil
}

// addProcess keeps the process a worker or descendant line names.
func (rec *record) addProcess(line string) {
	var named processLine
	if json.Unmarshal([]byte(line), &named) != nil || named.PID <= 0 {
		return
	}
	process := pi.ProcessIdentity{PID: named.PID, CreateTime: named.CreateTime}
	switch named.Event {
	case eventWorker:
		rec.workers = append(rec.workers, process)
	case eventDescendant:
		rec.descendants = append(rec.descendants, process)
	}
}

func (rec *record) parseFinish(line string) {
	var finish struct {
		Event      string `json:"event"`
		FinishedAt string `json:"finishedAt"`
	}
	if json.Unmarshal([]byte(line), &finish) != nil || finish.Event != eventFinish {
		return
	}
	rec.finished = true
	if at, err := time.Parse(time.RFC3339, finish.FinishedAt); err == nil {
		rec.finishedAtMillis = at.UnixMilli()
	}
	var carried struct {
		Result *run.Result `json:"result"`
	}
	if json.Unmarshal([]byte(line), &carried) == nil {
		rec.result = carried.Result
	}
}

// taskModels returns the distinct models the tasks name, in task order. It never
// returns nil, so that a listing prints [].
func taskModels(tasks []json.RawMessage) []string {
	models := []string{}
	seen := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		var element struct {
			Model string `json:"model"`
		}
		if json.Unmarshal(task, &element) != nil || element.Model == "" || seen[element.Model] {
			continue
		}
		seen[element.Model] = true
		models = append(models, element.Model)
	}
	return models
}
