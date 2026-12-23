package runlog

import (
	"strings"
	"testing"
)

// The finish time is the upper limit of Survivors, so a time that cannot be read
// must stay zero.
func TestParseRecordReadsTheLastLine(t *testing.T) {
	start := startOf(4242, 0)
	for _, tt := range []struct {
		name     string
		lines    []string
		finished bool
		millis   int64
		workers  int
	}{
		{"a finish line", []string{start, finishOf(finished)}, true, finishedMillis, 0},
		{"no finish line", []string{start}, false, 0, 0},
		{"a finish line without a time", []string{start, `{"event":"finish"}`}, true, 0, 0},
		{"a time that does not parse", []string{start, finishOf("yesterday")}, true, 0, 0},
		{"a torn last line", []string{start, workerOf(5001, 1000), `{"event":"fin`}, false, 0, 1},
	} {
		rec, err := parseRecord([]byte(strings.Join(tt.lines, "\n")))
		if err != nil || rec.pid != 4242 || rec.finished != tt.finished || rec.finishedAtMillis != tt.millis || len(rec.workers) != tt.workers {
			t.Errorf("%s: parseRecord = %+v, %v", tt.name, rec, err)
		}
	}
}
