package gitexec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// git says which variables belong to one repository. Two of them hold the
// settings of a "git -c", and those stay.
func TestWithoutRepositoryDropsWhatGitLists(t *testing.T) {
	listed, err := Run(t.Context(), t.TempDir(), "rev-parse", "--local-env-vars")
	if err != nil {
		t.Fatal(err)
	}
	env, want := []string{"PATH=/bin"}, []string{"PATH=/bin"}
	for _, name := range strings.Fields(listed) {
		env = append(env, name+"=value")
		if strings.HasPrefix(name, "GIT_CONFIG_") {
			want = append(want, name+"=value")
		}
	}
	if got := WithoutRepository(env); !slices.Equal(got, want) {
		t.Errorf("WithoutRepository = %q, want %q", got, want)
	}
}

func TestWhichRepositoryAnswers(t *testing.T) {
	entered, named := t.TempDir(), t.TempDir()
	for dir, place := range map[string]string{entered: "entered", named: "named"} {
		for _, args := range [][]string{{"init", "-q"}, {"config", "test.place", place}} {
			if _, err := RunAt(t.Context(), dir, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Only "git config" reads this file, so git itself does not go by it.
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, []byte("[test]\nplace = file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG", file)
	t.Setenv("GIT_DIR", filepath.Join(named, ".git"))

	if got, err := Run(t.Context(), entered, "config", "--get", "test.place"); got != "named\n" {
		t.Errorf("Run = %q, %v, want the repository that GIT_DIR names", got, err)
	}
	if got, err := RunAt(t.Context(), entered, "config", "--get", "test.place"); got != "entered\n" {
		t.Errorf("RunAt = %q, %v, want the repository of the directory", got, err)
	}
}
