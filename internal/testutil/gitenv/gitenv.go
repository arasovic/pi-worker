// Package gitenv keeps tests out of the repository of the developer.
package gitenv

import (
	"os"
	"strings"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// UnsetRepository removes the variables that choose a repository for git from
// the environment of this process. git sets them for a hook or for the command
// of "git rebase --exec", and they come before the directory that a test runs
// git in. A test package that starts git, itself or through the code under test,
// calls this in TestMain.
func UnsetRepository() {
	for _, entry := range os.Environ() {
		if len(gitexec.WithoutRepository([]string{entry})) == 0 {
			name, _, _ := strings.Cut(entry, "=")
			os.Unsetenv(name)
		}
	}
}
