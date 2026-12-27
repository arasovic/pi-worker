package runlog

import (
	"errors"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// A reader must never call a live run dead, so every doubt reads as alive.
func TestProcessAlive(t *testing.T) {
	future := scanTime.Add(time.Hour).UnixMilli()
	failed := errors.New("no process table entry")
	for _, tt := range []struct {
		name      string
		pid       int64
		created   int64 // the recorded creation time
		gone      bool
		existsErr error
		current   int64 // the creation time of the holder of the pid
		lookupErr error
		alive     bool
		unasked   string // the question that must not be put to the process table
	}{
		{name: "the same process", created: 1000, current: 1000, alive: true},
		{name: "the boot time read a second later", created: 2000, current: 3000, alive: runtime.GOOS == "linux"},
		{name: "the boot time read a second earlier", created: 3000, current: 2000, alive: runtime.GOOS == "linux"},
		{name: "the pid was reused", created: 1000, current: 9999},
		{name: "the pid was reused in the same second", created: 2000, current: 2990},
		{name: "the process is gone", created: 1000, gone: true},
		{name: "the pid lookup fails", created: 1000, gone: true, existsErr: failed, alive: true},
		{name: "the creation time lookup fails", created: 1000, lookupErr: failed, alive: true},
		{name: "the holder has no creation time", created: 1000, current: 0, alive: true},
		{name: "the holder is from the first second of the epoch", created: 1000, current: 1, alive: true},
		{name: "the holder is from the future", created: 1000, current: future, alive: true},
		{name: "a record without a creation time", alive: true, unasked: "creation time"},
		{name: "a negative recorded time", created: -1, alive: true, unasked: "creation time"},
		{name: "a recorded time in the first second of the epoch", created: 1, alive: true, unasked: "creation time"},
		{name: "a recorded time in the future", created: future, alive: true, unasked: "creation time"},
		{name: "pid zero", pid: 0, alive: true, unasked: "pid"},
		{name: "a negative pid", pid: -1, alive: true, unasked: "pid"},
		// Cut to the 32 bits of the lookup, this pid would be 1.
		{name: "a pid beyond the lookup", pid: 4294967297, alive: true, unasked: "pid"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.pid == 0 && tt.unasked != "pid" {
				tt.pid = livePID
			}
			if strconv.IntSize < 64 && tt.pid > 1<<31-1 {
				t.Skip("such a pid does not fit an int here")
			}
			machine := scanMachine()
			machine.onExists = func(int) (bool, error) {
				if tt.unasked == "pid" {
					t.Error("asked whether the pid exists")
				}
				return !tt.gone, tt.existsErr
			}
			machine.onCreateTime = func(int) (int64, error) {
				if tt.unasked != "" {
					t.Error("asked for the creation time")
				}
				return tt.current, tt.lookupErr
			}
			if got := machine.reader(t.TempDir()).processAlive(int(tt.pid), tt.created); got != tt.alive {
				t.Errorf("processAlive = %v, want %v", got, tt.alive)
			}
		})
	}
}
