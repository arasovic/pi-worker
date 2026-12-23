package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/arasovic/pi-worker/internal/buildinfo"
	"github.com/arasovic/pi-worker/internal/contracts"
)

func (a *app) parseVersion(args []string) (action, error) {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return nil, errors.New("invalid version syntax")
	}
	return func(context.Context) int { return a.printVersion(asJSON) }, nil
}

func (a *app) printVersion(asJSON bool) int {
	info := buildinfo.Current()
	if !asJSON {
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
