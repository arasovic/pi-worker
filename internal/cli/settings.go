package cli

import (
	"fmt"

	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/config"
)

// runSettings is what the configuration file says about runs.
type runSettings struct {
	defaultModel    string
	maxModelWorkers int
	admissionRoot   string
}

// configLoadError marks a configuration that could not be read. It is an
// internal failure, where a missing default model is a usage error.
type configLoadError struct{ err error }

func (e *configLoadError) Error() string { return e.err.Error() }

func (e *configLoadError) Unwrap() error { return e.err }

// runSettings reads the configuration file. A missing file is the empty
// configuration.
func (a *app) runSettings() (runSettings, error) {
	path, err := a.env.configPath()
	if err != nil {
		return runSettings{}, &configLoadError{err: fmt.Errorf("determine config path: %w", err)}
	}
	cfg, err := config.LoadOrEmpty(path)
	if err != nil {
		return runSettings{}, &configLoadError{err: fmt.Errorf("load config: %w", err)}
	}
	return runSettings{
		defaultModel:    cfg.DefaultModel,
		maxModelWorkers: cfg.MaxModelWorkers,
		admissionRoot:   config.AdmissionDir(path),
	}, nil
}

// openManager returns the Manager of the runs under the records directory: the
// one a run is started through and is read back through.
func (a *app) openManager(settings runSettings) (*background.Manager, error) {
	records, err := a.env.recordsDir()
	if err != nil {
		return nil, fmt.Errorf("determine records directory: %w", err)
	}
	legacy, err := a.env.legacyRoot()
	if err != nil {
		return nil, fmt.Errorf("determine the older background directory: %w", err)
	}
	return a.env.newManager(records, legacy, settings.admissionRoot, settings.maxModelWorkers)
}
