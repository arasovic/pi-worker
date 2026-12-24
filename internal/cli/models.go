package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/arasovic/pi-worker/internal/pi"
)

// modelsSchemaVersion versions the document of "models --json".
const modelsSchemaVersion = 1

type modelsOutput struct {
	SchemaVersion int           `json:"schemaVersion"`
	Models        []modelOutput `json:"models"`
}

type modelOutput struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Selector string `json:"selector"`
}

func (a *app) parseModels(args []string) (action, error) {
	opts, err := parseInspectArgs(args)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) int { return a.listModels(ctx, opts) }, nil
}

func (a *app) listModels(ctx context.Context, opts inspectOptions) int {
	ctx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()
	models, code := a.listCatalog(ctx, opts.debug)
	if code != exitOK {
		return code
	}
	slices.SortFunc(models, func(x, y pi.ModelProjection) int {
		if x.Provider != y.Provider {
			return strings.Compare(x.Provider, y.Provider)
		}
		return strings.Compare(x.ID, y.ID)
	})
	// A selector is split at its first slash, so an entry whose provider has
	// one cannot be named. Such entries are counted and left out.
	named := make([]modelOutput, 0, len(models))
	for _, model := range models {
		if selector, ok := pi.ExactModelSelector(model.Provider, model.ID); ok {
			named = append(named, modelOutput{Provider: model.Provider, ID: model.ID, Selector: selector})
		}
	}
	if opts.format == jsonOutput {
		if code := a.printJSON("models", modelsOutput{SchemaVersion: modelsSchemaVersion, Models: named}); code != exitOK {
			return code
		}
	} else {
		for _, model := range named {
			fmt.Fprintln(a.stdout, model.Selector)
		}
	}
	a.reportUnnamedModels(len(models) - len(named))
	return exitOK
}

// reportUnnamedModels says how many catalog entries were left out, so that a
// missing model is never silent.
func (a *app) reportUnnamedModels(unnamed int) {
	switch {
	case unnamed == 1:
		fmt.Fprintln(a.stderr, "pi-worker: 1 catalog entry cannot be named and was left out")
	case unnamed > 1:
		fmt.Fprintf(a.stderr, "pi-worker: %d catalog entries cannot be named and were left out\n", unnamed)
	}
}

// listCatalog asks Pi for its models in the current directory. On failure it
// reports the reason and returns the exit code.
func (a *app) listCatalog(ctx context.Context, debug bool) ([]pi.ModelProjection, int) {
	workspace, err := os.Getwd()
	if err != nil {
		return nil, a.fail("determine workspace: %v", err)
	}
	request := pi.CatalogRequest{Workspace: workspace}
	if debug {
		request.Debug = pi.NewDebugSink(a.stderr)
	}
	models, err := a.env.catalog().List(ctx, request)
	if err != nil {
		return nil, a.reportCatalogError(ctx, err)
	}
	return models, exitOK
}

// reportCatalogError reports a failed catalog query. An ended ctx decides the
// code whatever the error says.
func (a *app) reportCatalogError(ctx context.Context, err error) int {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		fmt.Fprintf(a.stderr, "pi-worker: timed out: %v\n", err)
		return exitTimeout
	case errors.Is(ctx.Err(), context.Canceled):
		fmt.Fprintf(a.stderr, "pi-worker: cancelled: %v\n", err)
		return exitCancelled
	}
	var readiness *pi.ReadinessError
	if errors.As(err, &readiness) {
		fmt.Fprintf(a.stderr, "pi-worker: %v\n", err)
		return exitNotReady
	}
	return a.fail("%v", err)
}
