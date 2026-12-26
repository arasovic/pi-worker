package skillinstall

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSkillIdentity(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(t *testing.T, root string)
		want   ExternalIdentity
	}{
		{name: "installed skill", change: func(*testing.T, string) {}, want: ExternalIdentityCurrent},
		{name: "linked directory", change: moveAndLink, want: ExternalIdentityCurrent},
		{name: "marker with other content", change: func(t *testing.T, root string) {
			writeFile(t, filepath.Join(root, IdentityFile), "changed\n")
		}, want: ExternalIdentityUnknown},
		{name: "no marker", change: func(t *testing.T, root string) {
			removeFile(t, filepath.Join(root, IdentityFile))
		}, want: ExternalIdentityNone},
		{name: "linked marker", change: func(t *testing.T, root string) {
			moveAndLink(t, filepath.Join(root, IdentityFile))
		}, want: ExternalIdentityNone},
		{name: "no skill file", change: func(t *testing.T, root string) {
			removeFile(t, filepath.Join(root, skillFile))
		}, want: ExternalIdentityNone},
		{name: "linked skill file", change: func(t *testing.T, root string) {
			moveAndLink(t, filepath.Join(root, skillFile))
		}, want: ExternalIdentityNone},
		{name: "skill file without metadata", change: func(t *testing.T, root string) {
			writeFile(t, filepath.Join(root, skillFile), "# notes\n")
		}, want: ExternalIdentityNone},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := installSkill(t, filepath.Join(t.TempDir(), "pi-worker")).Path
			test.change(t, root)
			if got, err := identityOf(root); err != nil || got != test.want {
				t.Fatalf("identityOf() = %q, %v, want %q", got, err, test.want)
			}
		})
	}
}

func TestPiWorkerFrontMatter(t *testing.T) {
	for _, test := range []struct {
		name, data string
		want       bool
	}{
		{"other keys and a comment", "---\nname: pi-worker\ndescription: a skill\n# comment\n---\n", true},
		{"quoted name and CRLF", "---\r\nname: \"pi-worker\"\r\n---\r\n", true},
		{"no opening delimiter", "name: pi-worker\n---\n", false},
		{"no closing delimiter", "---\nname: pi-worker\n", false},
		{"line that is not metadata", "---\nnot metadata\nname: pi-worker\n---\n", false},
		{"two names", "---\nname: pi-worker\nname: pi-worker\n---\n", false},
		{"another name", "---\nname: other\n---\n", false},
		{"no name", "---\ndescription: a skill\n---\n", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := hasPiWorkerFrontMatter([]byte(test.data)); got != test.want {
				t.Fatalf("hasPiWorkerFrontMatter(%q) = %v, want %v", test.data, got, test.want)
			}
		})
	}
}

// Git must check the shipped marker out byte for byte on every system.
func TestShippedIdentityMarker(t *testing.T) {
	const marker = "pi-worker-skill/v1\n"
	if IdentityContent != marker {
		t.Errorf("IdentityContent = %q, want %q", IdentityContent, marker)
	}
	for path, want := range map[string]string{
		filepath.Join("..", "..", "skills", "pi-worker", IdentityFile): marker,
		filepath.Join("..", "..", ".gitattributes"):                    "skills/pi-worker/PI_WORKER_IDENTITY -text\n",
	} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Errorf("%s = %q, %v, want %q", path, data, err, want)
		}
	}
}
