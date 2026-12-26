package skillinstall

import (
	"fmt"
	"path/filepath"
	"testing"
)

func targetStatus(target Target) InspectionStatus {
	return inspectTargets([]Target{target}).status(OutcomeInstalled)
}

// A canonical target and a copy hold the recorded files and nothing else.
func TestInspectExactTree(t *testing.T) {
	for _, test := range []struct {
		name   string
		kind   string
		change func(t *testing.T, root string, target *Target)
		want   InspectionStatus
	}{
		{name: "untouched", want: StatusVerified},
		{name: "changed file", change: func(t *testing.T, root string, _ *Target) {
			writeFile(t, filepath.Join(root, "tool.txt"), "changed")
		}, want: StatusDrifted},
		{name: "changed nested file", change: func(t *testing.T, root string, _ *Target) {
			writeFile(t, filepath.Join(root, "nested", "deep.txt"), "changed")
		}, want: StatusDrifted},
		{name: "removed file", change: func(t *testing.T, root string, _ *Target) {
			removeFile(t, filepath.Join(root, "tool.txt"))
		}, want: StatusMissing},
		{name: "extra file", change: addExtraFile, want: StatusDrifted},
		{name: "extra file in a copy", kind: targetKindCopy, change: addExtraFile, want: StatusDrifted},
		{name: "extra empty directory", change: func(t *testing.T, root string, _ *Target) {
			makeDir(t, filepath.Join(root, "empty"))
		}, want: StatusDrifted},
		{name: "more files than one directory read", change: func(t *testing.T, root string, target *Target) {
			for i := range directoryReadBatchSize {
				name := fmt.Sprintf("more-%03d.txt", i)
				writeFile(t, filepath.Join(root, name), name)
				target.Files = append(target.Files, FileHash{Path: name, SHA256: hashOf([]byte(name))})
			}
		}, want: StatusVerified},

		// The links below lead to the recorded bytes.
		{name: "target replaced by a link", change: func(t *testing.T, root string, _ *Target) {
			moveAndLink(t, root)
		}, want: StatusDrifted},
		{name: "directory replaced by a link", change: func(t *testing.T, root string, _ *Target) {
			moveAndLink(t, filepath.Join(root, "nested"))
		}, want: StatusDrifted},
		{name: "file replaced by a link", change: func(t *testing.T, root string, _ *Target) {
			moveAndLink(t, filepath.Join(root, "tool.txt"))
		}, want: StatusDrifted},

		{name: "file replaced by a directory", change: func(t *testing.T, root string, _ *Target) {
			removeFile(t, filepath.Join(root, "tool.txt"))
			makeDir(t, filepath.Join(root, "tool.txt"))
		}, want: StatusDrifted},
		{name: "file replaced by a named pipe", change: func(t *testing.T, root string, _ *Target) {
			removeFile(t, filepath.Join(root, "tool.txt"))
			makePipe(t, filepath.Join(root, "tool.txt"))
		}, want: StatusDrifted},
	} {
		t.Run(test.name, func(t *testing.T) {
			kind := test.kind
			if kind == "" {
				kind = targetKindCanonical
			}
			root := filepath.Join(t.TempDir(), "target")
			target := installTarget(t, root, kind, map[string]string{"tool.txt": "tool", "nested/deep.txt": "deep"})
			if test.change != nil {
				test.change(t, root, &target)
			}
			if got := targetStatus(target); got != test.want {
				t.Fatalf("status = %q, want %q", got, test.want)
			}
		})
	}
}

func addExtraFile(t *testing.T, root string, _ *Target) {
	writeFile(t, filepath.Join(root, "extra.txt"), "extra")
}

// A directory of links may hold other entries, and only the links count.
func TestInspectLinks(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(t *testing.T, link string)
		want   InspectionStatus
	}{
		{name: "untouched", change: func(*testing.T, string) {}, want: StatusVerified},
		{name: "points elsewhere", change: func(t *testing.T, link string) {
			replaceWithLink(t, link, "elsewhere")
		}, want: StatusDrifted},
		{name: "removed", change: removeFile, want: StatusMissing},
		{name: "replaced by a file", change: func(t *testing.T, link string) {
			removeFile(t, link)
			writeFile(t, link, "destination")
		}, want: StatusDrifted},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "unrelated"), "another skill")
			link := filepath.Join(root, "pi-worker")
			replaceWithLink(t, link, "destination")
			test.change(t, link)

			target := Target{Path: root, Kind: targetKindSymlink, Files: []FileHash{{Path: "pi-worker", SHA256: hashOf([]byte("destination"))}}}
			if got := targetStatus(target); got != test.want {
				t.Fatalf("status = %q, want %q", got, test.want)
			}
		})
	}
}
