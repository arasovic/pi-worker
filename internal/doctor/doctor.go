// Package doctor checks whether this machine is ready to run pi-worker. It
// changes nothing.
package doctor

import (
	"context"

	"github.com/arasovic/pi-worker/internal/config"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
)

// CheckStatus is the verdict of one check.
type CheckStatus string

// The verdicts. Only a failed check makes the machine not ready.
const (
	CheckOK      CheckStatus = "ok"
	CheckWarning CheckStatus = "warning"
	CheckFailed  CheckStatus = "failed"
)

// Check is one finding.
type Check struct {
	Name    string      `json:"name"`
	Status  CheckStatus `json:"status"`
	Message string      `json:"message"`
}

// Result is the document of one inspection.
type Result struct {
	SchemaVersion int     `json:"schemaVersion"`
	Ready         bool    `json:"ready"`
	Checks        []Check `json:"checks"`
}

// Dependencies is what Run asks about the machine. Workspace, CatalogFactory and
// InspectGit may be nil, and the check that needs one then says so.
type Dependencies struct {
	Lookup         func(string) (string, error)
	Version        func(ctx context.Context, executable string) (string, error)
	LoadConfig     func() (config.Config, error)
	CatalogFactory func(executable string) pi.ModelCatalog
	Workspace      func() (string, error)
	InspectGit     func(ctx context.Context, dir string) (*gitchange.State, error)
	Debug          *pi.DebugSink
}

// Run makes the six checks, always in the same order. It returns an error when
// ctx ends or the model catalog fails in an unexpected way, together with the
// checks made so far.
func Run(ctx context.Context, deps Dependencies) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, contextFailure(err)
	}
	in := inspection{deps: deps, result: Result{SchemaVersion: 1, Ready: true, Checks: make([]Check, 0, 6)}}
	in.checkExecutable()
	if err := in.checkVersion(ctx); err != nil {
		return in.result, err
	}
	in.checkConfig()
	if err := in.checkCatalog(ctx); err != nil {
		return in.result, err
	}
	in.checkDefaultModel()
	if err := in.checkWorkspace(ctx); err != nil {
		return in.result, err
	}
	return in.result, in.catalogFailure()
}
