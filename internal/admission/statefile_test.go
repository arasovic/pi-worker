package admission

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const emptyDocument = `{"schemaVersion":1,"nextSequence":1,"tickets":[]}`

const wireDocument = `{"schemaVersion":1,"nextSequence":3,"tickets":[` +
	`{"id":"a","sequence":1,"runId":"r","workerId":1,"ownerPid":10,"ownerCreateTime":100,"state":"leased"},` +
	`{"id":"b","sequence":2,"runId":"r","workerId":2,"ownerPid":10,"ownerCreateTime":100,"state":"queued"}]}` + "\n"

func TestStateFileKeepsItsFormat(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing", "root")
	want := state{SchemaVersion: 1, NextSequence: 3, Tickets: []ticket{
		{ID: "a", Sequence: 1, RunID: "r", WorkerID: 1, OwnerPID: 10, OwnerCreateTime: 100, State: "leased"},
		{ID: "b", Sequence: 2, RunID: "r", WorkerID: 2, OwnerPID: 10, OwnerCreateTime: 100, State: "queued"},
	}}
	file := newStateFile(root)
	if err := file.save(want); err != nil {
		t.Fatal(err)
	}
	// The second save replaces a file and narrows a directory that was opened up.
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := file.save(want); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(root, "state.json")
	if got := readFile(t, path); got != wireDocument {
		t.Errorf("state.json = %q, want %q", got, wireDocument)
	}
	assertMode(t, root, 0o700)
	assertMode(t, path, 0o600)
	assertOnlyStateFile(t, root)
	got, err := file.load()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("load() = %+v, %v, want %+v", got, err, want)
	}
}

func TestLoadRefusesDamagedStateAndLeavesIt(t *testing.T) {
	for name, content := range map[string]string{
		"empty file":           "",
		"cut off":              `{"schemaVersion":`,
		"trailing text":        emptyDocument + "xyz",
		"second document":      emptyDocument + "\n" + `{"extra":1}`,
		"unknown field":        `{"schemaVersion":1,"nextSequence":1,"tickets":[],"unknown":true}`,
		"tickets omitted":      `{"schemaVersion":1,"nextSequence":1}`,
		"tickets null":         `{"schemaVersion":1,"nextSequence":1,"tickets":null}`,
		"other schema":         `{"schemaVersion":2,"nextSequence":1,"tickets":[]}`,
		"unknown ticket state": `{"schemaVersion":1,"nextSequence":2,"tickets":[{"id":"a","sequence":1,"runId":"r","workerId":1,"ownerPid":1,"ownerCreateTime":1,"state":"bogus"}]}`,
	} {
		root := t.TempDir()
		path := writeStateFile(t, root, content)
		if st, err := newStateFile(root).load(); err == nil {
			t.Errorf("%s: load() = %+v, want an error", name, st)
		}
		if got := readFile(t, path); got != content {
			t.Errorf("%s: state.json = %q, want it unchanged", name, got)
		}
	}
}

func TestLoadRefusesOversizedState(t *testing.T) {
	for name, growsAfterTheCheck := range map[string]bool{
		"already too large":     false,
		"grows after the check": true,
	} {
		root := t.TempDir()
		path := writeStateFile(t, root, emptyDocument)
		// Truncate makes a sparse file, so nothing this large is written.
		grow := func() {
			if err := os.Truncate(path, maxStateBytes+1); err != nil {
				t.Fatal(err)
			}
		}
		file := newStateFile(root)
		if growsAfterTheCheck {
			file.beforeOpen = grow
		} else {
			grow()
		}
		if _, err := file.load(); err == nil || !strings.Contains(err.Error(), "too large") {
			t.Errorf("%s: load() = %v, want a size refusal", name, err)
		}
		if info, err := os.Stat(path); err != nil || info.Size() != maxStateBytes+1 {
			t.Errorf("%s: state.json changed: %v, %v", name, info, err)
		}
	}
}

func TestLoadAndSaveRefuseSymlinkedState(t *testing.T) {
	for name, dangling := range map[string]bool{"link to a state file": false, "dangling link": true} {
		target := filepath.Join(t.TempDir(), "target")
		if !dangling {
			if err := os.WriteFile(target, []byte(wireDocument), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		root := t.TempDir()
		path := filepath.Join(root, "state.json")
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		file := newStateFile(root)
		_, loadErr := file.load()
		for operation, err := range map[string]error{"load": loadErr, "save": file.save(emptyState())} {
			if err == nil || !strings.Contains(err.Error(), "symbolic link") {
				t.Errorf("%s: %s = %v, want a symbolic link refusal", name, operation, err)
			}
		}
		if got, err := os.Readlink(path); got != target {
			t.Errorf("%s: link = %q, %v, want it unchanged", name, got, err)
		}
		if !dangling {
			if got := readFile(t, target); got != wireDocument {
				t.Errorf("%s: target = %q, want it unchanged", name, got)
			}
		} else if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the link target was created: %v", name, err)
		}
	}
}

func TestFailedSaveKeepsWhatWasThere(t *testing.T) {
	invalid := state{SchemaVersion: 99, NextSequence: 1, Tickets: []ticket{}}
	root := t.TempDir()
	file := newStateFile(root)
	path := filepath.Join(root, "state.json")

	if err := file.save(invalid); err == nil {
		t.Error("save(invalid) = nil, want an error")
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("save(invalid) created state.json: %v", err)
	}
	writeStateFile(t, root, wireDocument)
	if err := file.save(invalid); err == nil {
		t.Error("save(invalid) over a state = nil, want an error")
	}
	if got := readFile(t, path); got != wireDocument {
		t.Errorf("state.json = %q, want it unchanged", got)
	}

	// A directory under the state name makes the last step, the rename, fail.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := file.save(emptyState()); err == nil {
		t.Error("save() over a directory = nil, want an error")
	}
	assertOnlyStateFile(t, root)
}

func assertMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("mode of %s = %o, want %o", path, got, want)
	}
}

// assertOnlyStateFile fails when a save left a temporary file behind.
func assertOnlyStateFile(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "state.json" {
		t.Errorf("entries of the state directory = %v, want state.json only", entries)
	}
}
