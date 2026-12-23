package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidate(t *testing.T) {
	model := func(selector string) Config {
		return Config{SchemaVersion: 2, DefaultModel: selector, MaxModelWorkers: 3}
	}
	for _, tc := range []struct {
		name string
		cfg  Config
		ok   bool
	}{
		{"no default model", model(""), true},
		{"provider and id", model("acme/m-1-mini"), true},
		{"slash in the id", model("provider/upstream/model"), true},
		{"colon in the id", model("provider/model:thinking"), true},
		{"whitespace is not inspected", model(" my provider/mo\tdel \n"), true},
		{"no slash", model("model"), false},
		{"colon without slash", model("provider:model"), false},
		{"empty provider", model("/model"), false},
		{"empty id", model("provider/"), false},
		{"one worker", Config{SchemaVersion: 2, MaxModelWorkers: 1}, true},
		{"no workers", Config{SchemaVersion: 2, MaxModelWorkers: 0}, false},
		{"negative workers", Config{SchemaVersion: 2, MaxModelWorkers: -1}, false},
		{"old schema", Config{SchemaVersion: 1, MaxModelWorkers: 3}, false},
		{"future schema", Config{SchemaVersion: 3, MaxModelWorkers: 3}, false},
	} {
		if err := validate(tc.cfg); (err == nil) != tc.ok {
			t.Errorf("%s: validate(%+v) = %v, want ok=%v", tc.name, tc.cfg, err, tc.ok)
		}
	}
}

func TestUserPathAndAdmissionDirAreInTheUserConfigDirectory(t *testing.T) {
	path := isolatedUserConfigPath(t)
	root, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "pi-worker", "config.json"); path != want {
		t.Errorf("UserPath() = %q, want %q", path, want)
	}
	if got, want := AdmissionDir(path), filepath.Join(root, "pi-worker", "admission"); got != want {
		t.Errorf("AdmissionDir(%q) = %q, want %q", path, got, want)
	}
}

func TestUserPathFailsWithoutAUserConfigDirectory(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(name, "")
	}
	if path, err := UserPath(); err == nil {
		t.Fatalf("UserPath() = %q, want an error", path)
	}
}
