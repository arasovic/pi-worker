package pi

import (
	"cmp"
	"context"
	"io"
	"slices"
	"strings"
	"time"
)

// CatalogRequest describes one catalog query: the workspace the read-only
// catalog process runs in, and the optional run-level debug sink.
type CatalogRequest struct {
	Workspace string
	Debug     *DebugSink
}

// ModelCatalog lists the available-model catalog of the host pi executable.
type ModelCatalog interface {
	List(context.Context, CatalogRequest) ([]ModelProjection, error)
}

// catalog asks a read-only pi process for its model catalog.
type catalog struct {
	executable string
	// stdout and closeGrace are replaced by tests. Zero values mean the
	// process's own stdout and the default grace.
	stdout     func(*piProcess) io.ReadCloser
	closeGrace time.Duration
}

// NewCatalog returns a ModelCatalog that launches the given host pi
// executable.
func NewCatalog(executable string) ModelCatalog {
	return &catalog{executable: executable}
}

// List returns the catalog sorted by provider then id. It issues that one
// request only. An empty catalog means Pi is configured but unusable.
func (c *catalog) List(ctx context.Context, req CatalogRequest) ([]ModelProjection, error) {
	proc, err := newCatalogProcess(c.executable, req.Workspace)
	if err != nil {
		return nil, err
	}
	proc.closeGrace = c.closeGrace
	var client *rpcClient
	defer func() { closeProcessThenClient(proc, client) }()

	// The kill callback can close the stream before the client sees that ctx
	// ended, so an ended ctx wins over any other error.
	if err := proc.Start(ctx); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &ReadinessError{Message: "unable to start Pi; verify executable availability"}
	}
	stdout := proc.Stdout()
	if c.stdout != nil {
		stdout = c.stdout(proc)
	}
	// A catalog query has no worker id, so it is labelled as worker 1.
	client = newRPCClient(proc.Stdin(), stdout, nil, req.Debug.Worker(1))
	models, err := client.GetAvailableModels(ctx)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, err
	}
	if len(models) == 0 {
		return nil, &ReadinessError{Message: "get_available_models returned an empty catalog; verify Pi compatibility and provider login"}
	}
	slices.SortFunc(models, func(a, b ModelProjection) int {
		return cmp.Or(strings.Compare(a.Provider, b.Provider), strings.Compare(a.ID, b.ID))
	})
	return models, nil
}
