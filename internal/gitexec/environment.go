package gitexec

import (
	"slices"
	"strings"
)

// repositoryVariables choose the repository, the worktree and the index for git,
// whatever directory it runs in. git sets some of them for a hook or an alias.
// They are what "git rev-parse --local-env-vars" lists, except
// GIT_CONFIG_PARAMETERS and GIT_CONFIG_COUNT, which hold settings of the user.
var repositoryVariables = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_COMMON_DIR",
	"GIT_CONFIG",
	"GIT_DIR",
	"GIT_GRAFT_FILE",
	"GIT_IMPLICIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_INTERNAL_SUPER_PREFIX", // listed by versions before 2.40
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_OBJECT_DIRECTORY",
	"GIT_PREFIX",
	"GIT_REPLACE_REF_BASE",
	"GIT_SHALLOW_FILE",
	"GIT_WORK_TREE",
}

// WithoutRepository returns env without the variables that choose a repository,
// so that git goes by the directory it runs in.
func WithoutRepository(env []string) []string {
	return without(env, repositoryVariables)
}

// WithoutIndex returns env without the index that a git command names for its
// hooks. It can be a temporary file, which is gone when the command ends.
func WithoutIndex(env []string) []string {
	return without(env, []string{"GIT_INDEX_FILE"})
}

func without(env, names []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(names, name)
	})
}
