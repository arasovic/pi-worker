package snapshot

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/pi"
)

// loadEdited stores a running snapshot as a JSON object changed by edit, plus
// suffix, and loads it.
func loadEdited(t *testing.T, edit func(map[string]any), suffix string) (Snapshot, error) {
	t.Helper()
	snap := running(newSnapshot(t))
	snap.Workers[0].Activity = &pi.Activity{LastEventAt: snap.UpdatedAt, ToolCalls: 3}
	var document map[string]any
	if err := json.Unmarshal(encoded(t, snap), &document); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	edit(document)
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	root := t.TempDir()
	plantSnapshot(t, root, snap.RunID, append(data, suffix...))
	return newStore(t, root).Load(snap.RunID)
}

func TestLoadRefusesADocumentItCannotTrust(t *testing.T) {
	keep := func(map[string]any) {}
	for _, tc := range []struct {
		name   string
		edit   func(map[string]any)
		suffix string
		want   string
	}{
		{"garbage after the document", keep, "}", "invalid character"},
		{"second document", keep, "\n{}", "trailing data"},
		{"wrong type", func(d map[string]any) { d["workers"] = "none" }, "", "decode"},
		{"newer schema", func(d map[string]any) { d["schemaVersion"] = 2 }, "", "schemaVersion must be 1"},
		{"another run's document", func(d map[string]any) { d["runId"] = strings.Repeat("a", 100_000) }, "", "does not match requested"},
		{"invalid", func(d map[string]any) { delete(d, "workspace") }, "", "validate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadEdited(t, tc.edit, tc.suffix)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load = %.300v, want %q", err, tc.want)
			}
			// The document's own values are quoted only in part.
			if len(err.Error()) > 1024 {
				t.Fatalf("Load error is %d bytes", len(err.Error()))
			}
		})
	}
}

// A newer binary may add fields.
func TestLoadIgnoresUnknownFields(t *testing.T) {
	got, err := loadEdited(t, func(d map[string]any) {
		worker := d["workers"].([]any)[0].(map[string]any)
		d["added"], worker["activity"].(map[string]any)["added"] = "x", "x"
	}, "")
	if err != nil || got.Workers[0].Activity.ToolCalls != 3 {
		t.Fatalf("Load = %+v, %v, want the known fields", got, err)
	}
}
