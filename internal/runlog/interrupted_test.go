package runlog

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The processes of the writers below, and the time the scans run at.
const (
	deadPID    = 4242
	livePID    = 4244
	unknownPID = 4245 // its lookup fails
)

var scanTime = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

const (
	idA = "20260830T101500Z-1"
	idB = "20260830T102000Z-2"
	idC = "20260830T103000Z-3"
)

func scanMachine() *scriptedMachine {
	machine := newScriptedMachine()
	machine.pinClock(scanTime)
	machine.onExists = func(pid int) (bool, error) {
		if pid == unknownPID {
			return false, errors.New("liveness unavailable")
		}
		return pid == livePID, nil
	}
	return machine
}

// flat writes a record of the older layout without a finish line.
func flat(t *testing.T, dir, id string, pid int) string {
	return writeRecord(t, dir, id, startOf(pid, 0))
}

func finishedRun(t *testing.T, dir, id string) string {
	return writeRecord(t, dir, id, startOf(deadPID, 0), finishOf(finished))
}

// lockAway removes all permissions of path until the test ends.
func lockAway(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, info.Mode().Perm()) })
}

// Each row scans twice. The second scan returns nothing unless the directory
// changed in between.
func TestInterrupted(t *testing.T) {
	recent := RunID(scanTime.Add(-10 * time.Minute))
	late := RunID(scanTime.Add(-15 * time.Minute))
	marker := func(watermark string, reported ...string) string {
		list := ""
		if len(reported) > 0 {
			list = `,"reported":["` + strings.Join(reported, `","`) + `"]`
		}
		return `{"schemaVersion":1,"watermark":"` + watermark + `"` + list + "}\n"
	}
	for _, tt := range []struct {
		name   string
		plant  func(t *testing.T, dir string)
		want   []string // entry names
		marker string
		then   func(t *testing.T, dir string)
		want2  []string
	}{
		{name: "a dead run once, a finished and a running one never",
			plant: func(t *testing.T, dir string) {
				flat(t, dir, idA, deadPID)
				finishedRun(t, dir, idB)
				flat(t, dir, idC, livePID)
			},
			want: []string{idA + ".jsonl"}, marker: marker(idB)},
		{name: "a dead run behind a running one is remembered",
			plant: func(t *testing.T, dir string) {
				flat(t, dir, idA, livePID)
				flat(t, dir, idB, deadPID)
			},
			want: []string{idB + ".jsonl"}, marker: marker("", idB)},
		{name: "a failed lookup counts as alive",
			plant: func(t *testing.T, dir string) {
				flat(t, dir, idA, unknownPID)
				flat(t, dir, idB, deadPID)
			},
			want: []string{idB + ".jsonl"}, marker: marker("", idB)},
		{name: "an empty record is not written yet",
			plant: func(t *testing.T, dir string) {
				writeRecord(t, dir, idA)
				if err := os.Truncate(filepath.Join(dir, idA+".jsonl"), 0); err != nil {
					t.Fatal(err)
				}
				finishedRun(t, dir, idB)
			},
			marker: marker(""),
			then:   func(t *testing.T, dir string) { flat(t, dir, idA, deadPID) },
			want2:  []string{idA + ".jsonl"}},
		{name: "a record that cannot be parsed is passed",
			plant: func(t *testing.T, dir string) {
				writeRecord(t, dir, idA, "not json at all")
				writeRecord(t, dir, idB, `{"event":"start"}`)
				flat(t, dir, idC, deadPID)
			},
			want: []string{idC + ".jsonl"}, marker: marker(idC)},
		{name: "runs up to the watermark are skipped",
			plant: func(t *testing.T, dir string) {
				flat(t, dir, idA, deadPID)
				flat(t, dir, idB, deadPID)
				flat(t, dir, idC, deadPID)
				if err := os.WriteFile(filepath.Join(dir, markerFileName), []byte(marker(idB)), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{idC + ".jsonl"}, marker: marker(idC)},

		{name: "the snapshot decides for a run directory",
			plant: func(t *testing.T, dir string) {
				writeRunDir(t, dir, idA, map[string]string{
					SnapshotFileName: snapshotOf(deadPID, true), RecordFileName: startOf(deadPID, 0)})
			},
			marker: marker(idA)},
		{name: "a directory without a snapshot is not written yet",
			plant: func(t *testing.T, dir string) {
				writeRunDir(t, dir, idA, nil)
				flat(t, dir, idB, deadPID)
			},
			want: []string{idB + ".jsonl"}, marker: marker("", idB)},
		{name: "nor is one with an empty snapshot",
			plant: func(t *testing.T, dir string) {
				writeRunDir(t, dir, idA, map[string]string{SnapshotFileName: ""})
				flat(t, dir, idB, deadPID)
			},
			want: []string{idB + ".jsonl"}, marker: marker("", idB)},
		{name: "an old directory without a snapshot is passed",
			plant: func(t *testing.T, dir string) {
				flat(t, dir, idA, deadPID)
				left := writeRunDir(t, dir, idB, nil)
				old := scanTime.Add(-UnknownGrace - time.Minute)
				if err := os.Chtimes(left, old, old); err != nil {
					t.Fatal(err)
				}
				writeRunDir(t, dir, idC, map[string]string{SnapshotFileName: snapshotOf(deadPID, false)})
			},
			want: []string{idA + ".jsonl", idC}, marker: marker(idC)},
		{name: "a damaged snapshot is passed",
			plant: func(t *testing.T, dir string) {
				writeRunDir(t, dir, idA, map[string]string{SnapshotFileName: "{"})
				writeRunDir(t, dir, idB, map[string]string{SnapshotFileName: `{"terminal":false}`})
			},
			marker: marker(idB)},
		{name: "a snapshot that cannot be opened is passed",
			plant: func(t *testing.T, dir string) {
				run := writeRunDir(t, dir, idA, map[string]string{SnapshotFileName: snapshotOf(deadPID, false)})
				lockAway(t, filepath.Join(run, SnapshotFileName))
			},
			marker: marker(idA)},
		{name: "a snapshot that cannot be looked at is passed",
			plant: func(t *testing.T, dir string) {
				lockAway(t, writeRunDir(t, dir, idA, map[string]string{SnapshotFileName: snapshotOf(deadPID, false)}))
			},
			marker: marker(idA)},
		// "." sorts before every digit, as the id "-1" sorts before "-12".
		{name: "both layouts in the order of their ids",
			plant: func(t *testing.T, dir string) {
				flat(t, dir, idA, deadPID)
				writeRunDir(t, dir, idA+"2", map[string]string{SnapshotFileName: snapshotOf(deadPID, false)})
				flat(t, dir, "20260830T101500Z-2", livePID)
			},
			want: []string{idA + ".jsonl", idA + "2"}, marker: marker(idA + "2")},

		{name: "the watermark stops before a recent run",
			plant: func(t *testing.T, dir string) {
				finishedRun(t, dir, idA)
				finishedRun(t, dir, recent)
			},
			marker: marker(idA)},
		{name: "a directory that appears after a newer recent run",
			plant: func(t *testing.T, dir string) {
				writeRunDir(t, dir, recent, map[string]string{SnapshotFileName: snapshotOf(deadPID, true)})
			},
			marker: marker(""),
			then: func(t *testing.T, dir string) {
				writeRunDir(t, dir, late, map[string]string{SnapshotFileName: snapshotOf(deadPID, false)})
			},
			want2: []string{late}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.plant(t, dir)
			machine := scanMachine()
			scan := func(want []string) {
				t.Helper()
				got, err := machine.reader(dir).Interrupted()
				var paths []string
				for _, name := range want {
					paths = append(paths, filepath.Join(dir, name))
				}
				if err != nil || !slices.Equal(got, paths) {
					t.Fatalf("Interrupted = %v, %v, want %v", got, err, paths)
				}
			}
			scan(tt.want)
			if got, err := os.ReadFile(filepath.Join(dir, markerFileName)); err != nil || string(got) != tt.marker {
				t.Errorf("marker = %q, %v, want %q", got, err, tt.marker)
			}
			if tt.then != nil {
				tt.then(t, dir)
			}
			scan(tt.want2)
		})
	}
}

func TestInterruptedTreatsAnUnusableMarkerAsAbsent(t *testing.T) {
	const passed = `{"schemaVersion":1,"watermark":"` + idC + `"}`
	write := func(content string) func(t *testing.T, path string) {
		return func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, plant := range map[string]func(t *testing.T, path string){
		"not json":        write("not json at all"),
		"another version": write(strings.Replace(passed, "1", "2", 1)),
		"unreadable": func(t *testing.T, path string) {
			write(passed)(t, path)
			lockAway(t, path)
		},
		"a named pipe": func(t *testing.T, path string) {
			if openNonBlock == 0 {
				t.Skip("the open of a pipe blocks on this platform")
			}
			if err := mkfifo(path); err != nil {
				t.Skip(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			record := flat(t, dir, idA, deadPID)
			plant(t, filepath.Join(dir, markerFileName))
			got, err := scanMachine().reader(dir).Interrupted()
			if err != nil || !slices.Equal(got, []string{record}) {
				t.Fatalf("Interrupted = %v, %v, want %s", got, err, record)
			}
		})
	}
}

func TestInterruptedWithoutADirectoryWritesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if got, err := NewReader(dir).Interrupted(); err != nil || got != nil {
		t.Fatalf("Interrupted = %v, %v, want nil, nil", got, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the records directory was created: %v", err)
	}
}

// The command warns about the error and still prints the runs it got.
func TestInterruptedErrors(t *testing.T) {
	dir := t.TempDir()
	record := flat(t, dir, idA, deadPID)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	got, err := scanMachine().reader(dir).Interrupted()
	if err == nil || !strings.HasPrefix(err.Error(), "write reported.json: ") || !slices.Equal(got, []string{record}) {
		t.Errorf("marker cannot be written: Interrupted = %v, %v", got, err)
	}

	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	if got, err := scanMachine().reader(dir).Interrupted(); err == nil || got != nil {
		t.Errorf("directory cannot be read: Interrupted = %v, %v", got, err)
	}
}
