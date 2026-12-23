package doctor

import (
	"context"
	"errors"
	"io/fs"

	"github.com/arasovic/pi-worker/internal/config"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/piversion"
)

// inspection is one Run. It holds the result so far and what a later check
// needs from an earlier one.
type inspection struct {
	deps   Dependencies
	result Result

	executable string
	lookupErr  error

	config    config.Config
	configErr error

	workspace    string
	workspaceErr error

	models     []pi.ModelProjection
	catalogErr error
}

func (in *inspection) add(name string, status CheckStatus, message string) {
	in.result.Checks = append(in.result.Checks, Check{Name: name, Status: status, Message: message})
	if status == CheckFailed {
		in.result.Ready = false
	}
}

func (in *inspection) checkExecutable() {
	in.executable, in.lookupErr = in.deps.Lookup("pi")
	if in.lookupErr != nil {
		in.add("pi-executable", CheckFailed, "Pi executable is unavailable")
		return
	}
	in.add("pi-executable", CheckOK, "Pi executable found")
}

func (in *inspection) checkVersion(ctx context.Context) error {
	const unchecked = "Pi version could not be checked"
	if in.lookupErr != nil {
		in.add("pi-version", CheckFailed, unchecked)
		return nil
	}
	version, err := in.deps.Version(ctx, in.executable)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return contextFailure(ctxErr)
		}
		in.add("pi-version", CheckFailed, unchecked)
		return nil
	}
	switch piversion.Classify(version).Status {
	case piversion.StatusVerified:
		in.add("pi-version", CheckOK, "Pi version "+piversion.VerifiedVersion+" is supported")
	case piversion.StatusUnverified:
		in.add("pi-version", CheckWarning, "Pi version "+version+" is unverified; verified version is "+piversion.VerifiedVersion)
	default:
		in.add("pi-version", CheckFailed, "Pi version is unsupported")
	}
	return nil
}

func (in *inspection) checkConfig() {
	in.config, in.configErr = in.deps.LoadConfig()
	switch {
	case errors.Is(in.configErr, fs.ErrNotExist):
		in.add("config", CheckWarning, "No pi-worker configuration found")
	case in.configErr != nil:
		in.add("config", CheckFailed, "Pi-worker configuration is invalid")
	default:
		in.add("config", CheckOK, "Pi-worker configuration is valid")
	}
}

// checkCatalog lists the models in the workspace.
func (in *inspection) checkCatalog(ctx context.Context) error {
	in.resolveWorkspace()
	in.models, in.catalogErr = in.listModels(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return contextFailure(ctxErr)
	}
	if in.catalogErr != nil || len(in.models) == 0 {
		in.add("model-catalog", CheckFailed, "Pi model catalog is unavailable")
		return nil
	}
	in.add("model-catalog", CheckOK, "Pi model catalog is available")
	return nil
}

func (in *inspection) resolveWorkspace() {
	if in.deps.Workspace == nil {
		in.workspaceErr = errors.New("workspace resolver unavailable")
		return
	}
	in.workspace, in.workspaceErr = in.deps.Workspace()
}

func (in *inspection) listModels(ctx context.Context) ([]pi.ModelProjection, error) {
	if in.lookupErr != nil {
		return nil, &pi.ReadinessError{Message: "pi executable is unavailable"}
	}
	unavailable := errors.New("catalog unavailable")
	if in.workspaceErr != nil || in.deps.CatalogFactory == nil {
		return nil, unavailable
	}
	catalog := in.deps.CatalogFactory(in.executable)
	if catalog == nil {
		return nil, unavailable
	}
	return catalog.List(ctx, pi.CatalogRequest{Workspace: in.workspace, Debug: in.deps.Debug})
}

func (in *inspection) checkDefaultModel() {
	missing := errors.Is(in.configErr, fs.ErrNotExist)
	switch {
	case in.configErr != nil && !missing:
		in.add("default-model", CheckFailed, "Configured default model could not be checked")
	case missing || in.config.DefaultModel == "":
		in.add("default-model", CheckWarning, "No default model is configured")
	case in.catalogErr != nil || !pi.CatalogContains(in.models, in.config.DefaultModel):
		in.add("default-model", CheckFailed, "Configured default model is unavailable")
	default:
		in.add("default-model", CheckOK, "Configured default model is available")
	}
}

// checkWorkspace only warns, because a run outside a git work tree still works.
// Such a run has no change manifest and no declared-writes check. The check asks
// the guard that a run asks, so the two cannot disagree about a directory.
func (in *inspection) checkWorkspace(ctx context.Context) error {
	switch {
	case in.workspaceErr != nil:
		in.add("workspace", CheckWarning, "Workspace could not be determined; git state was not checked")
		return nil
	case in.deps.GitInspector == nil:
		in.add("workspace", CheckWarning, "No git inspector is configured; git state was not checked")
		return nil
	}
	state, err := in.deps.GitInspector.Inspect(ctx, in.workspace)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return contextFailure(ctxErr)
	}
	switch {
	case err != nil:
		// The guard passed and a later git command failed.
		in.add("workspace", CheckWarning, "Workspace is inside a confirmed git work tree, but its git state could not be fully measured; a run there would omit its change manifest and skip its declared-writes check")
	case state != nil:
		in.add("workspace", CheckOK, "Workspace is inside a confirmed git work tree")
	default:
		in.add("workspace", CheckWarning, "Workspace is not inside a confirmed git work tree; a run there would omit its change manifest and skip its declared-writes check")
	}
	return nil
}

// catalogFailure returns the error of a finished inspection. It is set when the
// catalog failed for another reason than a machine that is not ready.
func (in *inspection) catalogFailure() error {
	var readiness *pi.ReadinessError
	if in.catalogErr == nil || errors.As(in.catalogErr, &readiness) {
		return nil
	}
	return &failure{kind: FailureInternal, modelCatalog: true}
}
