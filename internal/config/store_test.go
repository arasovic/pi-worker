package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var valid = Config{SchemaVersion: 2, DefaultModel: "acme/m-1", MaxModelWorkers: 5}

func TestLoad(t *testing.T) {
	// A zero want means that Load refuses the document.
	for _, tc := range []struct {
		name    string
		content string
		want    Config
	}{
		{"v1", `{"schemaVersion":1}`, Config{2, "", 3}},
		{"v1 with a model", "{\"schemaVersion\":1,\"defaultModel\":\"acme/m-1\"}\n", Config{2, "acme/m-1", 3}},
		{"v2", `{"schemaVersion":2,"maxModelWorkers":3}`, Config{2, "", 3}},
		{"v2 with a model", `{"schemaVersion":2,"defaultModel":"acme/m-1","maxModelWorkers":5}`, valid},
		{"empty file", ``, Config{}},
		{"unknown field", `{"schemaVersion":2,"maxModelWorkers":3,"apiKey":"x"}`, Config{}},
		{"trailing data", `{"schemaVersion":2,"maxModelWorkers":3}{}`, Config{}},
		{"no schemaVersion", `{"maxModelWorkers":3}`, Config{}},
		{"unsupported schemaVersion", `{"schemaVersion":3,"maxModelWorkers":3}`, Config{}},
		{"invalid selector", `{"schemaVersion":2,"defaultModel":"m-1","maxModelWorkers":3}`, Config{}},
		{"v1 with a worker limit", `{"schemaVersion":1,"maxModelWorkers":3}`, Config{}},
		{"v1 with a null worker limit", `{"schemaVersion":1,"maxModelWorkers":null}`, Config{}},
		{"v2 without a worker limit", `{"schemaVersion":2}`, Config{}},
		{"v2 with a null worker limit", `{"schemaVersion":2,"maxModelWorkers":null}`, Config{}},
		{"v2 with a zero worker limit", `{"schemaVersion":2,"maxModelWorkers":0}`, Config{}},
		{"v2 with a fractional worker limit", `{"schemaVersion":2,"maxModelWorkers":1.5}`, Config{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			writeFile(t, path, tc.content)
			got, err := Load(path)
			switch {
			case tc.want != Config{}:
				if err != nil || got != tc.want {
					t.Errorf("Load = %+v, %v, want %+v", got, err, tc.want)
				}
			case err == nil || !strings.HasPrefix(err.Error(), "load config "+path+": "):
				t.Errorf("Load = %+v, %v, want a refusal that names the file", got, err)
			}
			// Reading never rewrites the document, an old schema included.
			assertContent(t, path, tc.content)
		})
	}
}

func TestADanglingLinkIsNotAMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.Symlink(filepath.Join(t.TempDir(), "absent"), path); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadOrEmpty(path)
	if !errors.Is(err, errDanglingConfigLink) || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("LoadOrEmpty = %+v, %v, want the dangling link error", cfg, err)
	}
}

func TestUpdateKeepsEarlierChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if cfg, err := LoadOrEmpty(path); err != nil || cfg != (Config{2, "", 3}) {
		t.Fatalf("LoadOrEmpty(missing) = %+v, %v, want the empty configuration", cfg, err)
	}
	for _, apply := range []func(*Config){
		func(c *Config) { c.MaxModelWorkers = 5 },
		func(c *Config) { c.DefaultModel = "acme/m-1" },
	} {
		if err := Update(path, apply); err != nil {
			t.Fatal(err)
		}
	}
	if cfg, err := LoadOrEmpty(path); err != nil || cfg != valid {
		t.Fatalf("after two updates = %+v, %v, want %+v", cfg, err, valid)
	}

	writeFile(t, path, "{")
	if err := Update(path, func(*Config) { t.Error("applied to a broken document") }); err == nil {
		t.Fatal("Update of a broken document = nil error")
	}
	assertContent(t, path, "{")
}

func TestSaveWritesTheDocumentForItsOwnerOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new", "dirs")
	path := filepath.Join(dir, "config.json")
	if err := Save(path, valid); err != nil {
		t.Fatal(err)
	}
	assertContent(t, path, `{"schemaVersion":2,"defaultModel":"acme/m-1","maxModelWorkers":5}`+"\n")
	assertMode(t, path, 0o600)
	assertMode(t, dir, 0o700)
	assertMode(t, filepath.Dir(dir), 0o700)
}

func TestSaveTightensOnlyTheUserConfigDirectory(t *testing.T) {
	userPath := isolatedUserConfigPath(t)
	for _, tc := range []struct {
		name string
		path string
		want os.FileMode
	}{
		{"the user configuration directory", userPath, 0o700},
		{"another pi-worker directory", filepath.Join(t.TempDir(), "pi-worker", "config.json"), 0o755},
	} {
		dir := filepath.Dir(tc.path)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := Save(tc.path, valid); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		assertMode(t, dir, tc.want)
	}
}

func TestSaveRefusesALink(t *testing.T) {
	const document = "{\"schemaVersion\":1}\n"
	for _, tc := range []struct {
		name   string
		exists bool
	}{{"to a document", true}, {"to nothing", false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.json")
			target := filepath.Join(t.TempDir(), "absent", "pi-worker.json")
			if tc.exists {
				target = filepath.Join(t.TempDir(), "pi-worker.json")
				writeFile(t, target, document)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}

			err := Save(path, valid)
			if err == nil || !strings.Contains(err.Error(), "symbolic link") {
				t.Fatalf("Save = %v, want the symbolic link refusal", err)
			}
			if got, err := os.Readlink(path); err != nil || got != target {
				t.Errorf("link = %q, %v, want %q", got, err, target)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Errorf("directory = %v, %v, want only the link", entries, err)
			}
			if tc.exists {
				assertContent(t, target, document)
				assertMode(t, target, 0o600)
			} else if _, err := os.Stat(filepath.Dir(target)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("target directory was created: %v", err)
			}
		})
	}
}

func TestSaveFollowsALinkedParentDirectory(t *testing.T) {
	realDir := t.TempDir()
	linkDir := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if err := Save(filepath.Join(linkDir, "config.json"), valid); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(filepath.Join(realDir, "config.json")); err != nil || cfg != valid {
		t.Errorf("Load from the real directory = %+v, %v, want %+v", cfg, err, valid)
	}
	if info, err := os.Lstat(linkDir); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("parent link changed: %v, %v", info, err)
	}
}

func TestSaveFailures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string) string
		cfg   Config
		want  string
	}{
		{
			// The directory must not appear: validation comes before any write.
			name:  "invalid document",
			setup: func(t *testing.T, dir string) string { return filepath.Join(dir, "new", "config.json") },
			cfg:   Config{SchemaVersion: 9, MaxModelWorkers: 3},
			want:  "config.json: unsupported schemaVersion",
		},
		{
			name: "parent is a file",
			setup: func(t *testing.T, dir string) string {
				writeFile(t, filepath.Join(dir, "new"), "")
				return filepath.Join(dir, "new", "config.json")
			},
			cfg:  valid,
			want: "inspect path",
		},
		{
			name: "path is a directory",
			setup: func(t *testing.T, dir string) string {
				if err := os.Mkdir(filepath.Join(dir, "new"), 0o700); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(dir, "new")
			},
			cfg:  valid,
			want: "save config ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := tc.setup(t, dir)
			before, _ := os.ReadDir(dir)
			if err := Save(path, tc.cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Save = %v, want an error with %q", err, tc.want)
			}
			if after, err := os.ReadDir(dir); err != nil || len(after) != len(before) {
				t.Errorf("directory = %v, %v, want it as it was", after, err)
			}
		})
	}
}

func TestSaveKeepsTheDocumentWhenTheDirectoryCannotBeTightened(t *testing.T) {
	path := isolatedUserConfigPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "before")
	want := errors.New("chmod denied")
	failing := newSaver()
	failing.chmodDir = func(string, os.FileMode) error { return want }

	if err := failing.save(path, valid); !errors.Is(err, want) {
		t.Fatalf("save = %v, want %v", err, want)
	}
	assertContent(t, path, "before")
}

func TestSaveReportsAFailedDirectorySync(t *testing.T) {
	want := errors.New("directory sync failed")
	failing := newSaver()
	failing.syncDir = func(string) error { return want }

	path := filepath.Join(t.TempDir(), "config.json")
	err := failing.save(path, valid)
	if message := "save config " + path + ": sync parent directory: directory sync failed"; !errors.Is(err, want) || err.Error() != message {
		t.Fatalf("save = %v, want %q", err, message)
	}
}
