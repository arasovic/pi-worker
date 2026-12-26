package worktree

import (
	"context"
	"strings"
)

// printIfAtRisk runs in each submodule. It prints the path of one that has a
// change, or a commit that no remote and no tag has. A stash is a commit too,
// and FETCH_HEAD is one that git fetched by its hash, because no branch of the
// remote has it. A submodule that cannot be examined counts as at risk.
const printIfAtRisk = `own=$(git status --porcelain --untracked-files=all && ` +
	`git rev-list --ignore-missing --max-count=1 --all --not --remotes --tags FETCH_HEAD) && ` +
	`test -z "$own" || echo "$displaypath"`

// SubmoduleAtRisk returns the path of a submodule in checkout that holds work
// which is nowhere else, or "". The repository of a submodule belongs to the
// checkout that it is in, and is deleted with it.
func SubmoduleAtRisk(ctx context.Context, checkout string) (string, error) {
	return newRepository().submoduleAtRisk(ctx, checkout)
}

func (r repository) submoduleAtRisk(ctx context.Context, checkout string) (string, error) {
	found, err := r.git(ctx, checkout, "submodule", "foreach", "--quiet", "--recursive", printIfAtRisk)
	first, _, _ := strings.Cut(found, "\n")
	return first, err
}
