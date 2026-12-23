package runlog

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadRecordRefusesAllButAPlainSmallFile(t *testing.T) {
	const irregular, tooLarge, changed = "record is not a regular file", "record is too large", "record changed before reading"
	// swap renames replacement over path between the check of the file and its open.
	swap := func(t *testing.T, replacement, path string) func() {
		return func() {
			if err := os.Rename(replacement, path); err != nil {
				t.Error(err)
			}
		}
	}
	for _, tt := range []struct {
		name string
		want string
		// plant returns the path to read and what happens before its open.
		plant func(t *testing.T, record string) (string, func())
	}{
		{"symlink to a record", irregular, func(t *testing.T, record string) (string, func()) {
			link := record + ".link"
			if err := os.Symlink(record, link); err != nil {
				t.Skip(err)
			}
			return link, func() {}
		}},
		// A listing sees a symlink as a file, whatever it points at.
		{"symlink to a directory", irregular, func(t *testing.T, record string) (string, func()) {
			link := record + ".link"
			if err := os.Symlink(filepath.Dir(record), link); err != nil {
				t.Skip(err)
			}
			return link, func() {}
		}},
		{"larger than 32 MiB", tooLarge, func(t *testing.T, record string) (string, func()) {
			if err := os.Truncate(record, 33<<20); err != nil {
				t.Fatal(err)
			}
			return record, func() {}
		}},
		{"grown past 32 MiB after the check", tooLarge, func(t *testing.T, record string) (string, func()) {
			return record, func() {
				if err := os.Truncate(record, 33<<20); err != nil {
					t.Error(err)
				}
			}
		}},
		{"replaced by a copy of itself", changed, func(t *testing.T, record string) (string, func()) {
			content, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(record+".copy", content, 0o600); err != nil {
				t.Fatal(err)
			}
			return record, swap(t, record+".copy", record)
		}},
		{"replaced by a named pipe", changed, func(t *testing.T, record string) (string, func()) {
			if openNonBlock == 0 {
				t.Skip("the open of a pipe blocks on this platform")
			}
			if err := mkfifo(record + ".pipe"); err != nil {
				t.Skip(err)
			}
			return record, swap(t, record+".pipe", record)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			record := writeRecord(t, t.TempDir(), "20260830T101500Z-1", startOf(4242, 0))
			if _, err := loadRecord(record); err != nil {
				t.Fatalf("the record itself: %v", err)
			}
			path, beforeOpen := tt.plant(t, record)
			reader := NewReader(filepath.Dir(record))
			reader.beforeOpen = beforeOpen
			// The open of a pipe without a writer cannot be interrupted.
			read := make(chan error, 1)
			go func() {
				_, err := reader.readRecord(path)
				read <- err
			}()
			select {
			case err := <-read:
				if err == nil || err.Error() != tt.want {
					t.Fatalf("readRecord = %v, want %q", err, tt.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("readRecord blocked")
			}
		})
	}
}
