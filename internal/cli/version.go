package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/arasovic/pi-worker/internal/buildinfo"
	"github.com/arasovic/pi-worker/internal/contracts"
)

func (a *app) parseVersion(args []string) (action, error) {
	format := humanOutput
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "--json":
		format = jsonOutput
	default:
		return nil, errors.New("invalid version syntax")
	}
	return func(context.Context) int { return a.printVersion(format) }, nil
}

func (a *app) printVersion(format outputFormat) int {
	info := buildinfo.Current()
	if format == humanOutput {
		fmt.Fprintf(a.stdout, "pi-worker %s\n", info)
		return exitOK
	}
	return a.printJSON("version", struct {
		SchemaVersion int    `json:"schemaVersion"`
		Version       string `json:"version"`
		Commit        string `json:"commit"`
		BuildDate     string `json:"buildDate"`
	}{contracts.SchemaVersion, info.Version, info.Commit, info.BuildDate})
}
