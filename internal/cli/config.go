package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/arasovic/pi-worker/internal/config"
	"github.com/arasovic/pi-worker/internal/pi"
)

// The settings "config set" writes.
const (
	setDefaultModel    = "default-model"
	setMaxModelWorkers = "max-model-workers"
)

type configOptions struct {
	// set names the setting to write. It is empty for "config show".
	set        string
	format     outputFormat
	model      string
	maxWorkers int
	// timeout and debug belong to the catalog query of default-model.
	timeout time.Duration
	debug   bool
}

func (a *app) parseConfig(args []string) (action, error) {
	opts, err := parseConfigArgs(args)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) int { return a.configure(ctx, opts) }, nil
}

func parseConfigArgs(args []string) (configOptions, error) {
	opts := configOptions{timeout: inspectTimeout}
	if len(args) == 0 {
		return opts, errors.New("config requires a subcommand")
	}
	switch args[0] {
	case "show":
		if len(args) > 1 {
			if len(args) != 2 || args[1] != "--json" {
				return opts, errors.New("invalid config show syntax")
			}
			opts.format = jsonOutput
		}
		return opts, nil
	case "set":
		return opts, opts.parseSet(args[1:])
	default:
		return opts, fmt.Errorf("unknown config subcommand %q", args[0])
	}
}

// parseSet reads what follows "config set": a setting, its value and, for the
// default model, the flags of the catalog query.
func (o *configOptions) parseSet(args []string) error {
	badSyntax := errors.New("invalid config set syntax")
	if len(args) < 2 {
		return badSyntax
	}
	o.set = args[0]
	value, flags := args[1], args[2:]
	switch o.set {
	case setDefaultModel:
		o.model = value
		if err := validateModel(value); err != nil {
			return err
		}
		return o.parseQueryFlags(flags)
	case setMaxModelWorkers:
		workers, err := strconv.Atoi(value)
		if err != nil || workers <= 0 {
			return fmt.Errorf("invalid max-model-workers %q: must be a positive integer", value)
		}
		o.maxWorkers = workers
		if len(flags) > 0 {
			return badSyntax
		}
		return nil
	default:
		return badSyntax
	}
}

// parseQueryFlags words two errors differently from the other commands: a
// misused --debug is an "invalid flag", and a bad duration gives no reason.
func (o *configOptions) parseQueryFlags(args []string) error {
	s := scanArgs(args)
	for s.scan() {
		switch s.name {
		case "--debug":
			if s.boolean() != nil {
				return fmt.Errorf("invalid flag %s", s.name)
			}
			o.debug = true
		case "--timeout":
			value, err := s.valueOnce()
			if err != nil {
				return err
			}
			if o.timeout, err = time.ParseDuration(value); err != nil || o.timeout <= 0 {
				return fmt.Errorf("invalid timeout %q", value)
			}
		default:
			return fmt.Errorf("unknown flag %q", s.arg)
		}
	}
	return nil
}

func (a *app) configure(ctx context.Context, opts configOptions) int {
	path, err := a.env.configPath()
	if err != nil {
		return a.fail("determine config path: %v", err)
	}
	// Every form reads the file first, so that a broken one fails before any
	// work, the catalog query in particular.
	cfg, err := config.LoadOrEmpty(path)
	if err != nil {
		return a.fail("load config: %v", err)
	}
	switch opts.set {
	case setDefaultModel:
		return a.saveDefaultModel(ctx, path, opts)
	case setMaxModelWorkers:
		return a.saveMaxModelWorkers(path, opts.maxWorkers)
	}
	if opts.format == jsonOutput {
		return a.printJSON("config", cfg)
	}
	fmt.Fprintf(a.stdout, "default-model: %s\n", cfg.DefaultModel)
	fmt.Fprintf(a.stdout, "max-model-workers: %d\n", cfg.MaxModelWorkers)
	return exitOK
}

func (a *app) saveMaxModelWorkers(path string, workers int) int {
	if err := config.Update(path, func(c *config.Config) { c.MaxModelWorkers = workers }); err != nil {
		return a.fail("save config: %v", err)
	}
	fmt.Fprintf(a.stdout, "max-model-workers: %d\n", workers)
	return exitOK
}

// saveDefaultModel saves the model only when Pi's catalog lists it exactly.
func (a *app) saveDefaultModel(ctx context.Context, path string, opts configOptions) int {
	ctx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()
	models, code := a.listCatalog(ctx, opts.debug)
	if code != exitOK {
		return code
	}
	// A catalog answer that arrives as ctx ends changes nothing.
	if err := ctx.Err(); err != nil {
		return a.reportCatalogError(ctx, err)
	}
	if !catalogContains(models, opts.model) {
		fmt.Fprintf(a.stderr, "pi-worker: model %q is not in the available catalog; no fallback attempted\n", opts.model)
		return exitNotReady
	}
	if err := config.Update(path, func(c *config.Config) { c.DefaultModel = opts.model }); err != nil {
		return a.fail("save config: %v", err)
	}
	fmt.Fprintf(a.stdout, "default-model: %s\n", opts.model)
	return exitOK
}

func catalogContains(models []pi.ModelProjection, selector string) bool {
	provider, id, ok := pi.SplitModelSelector(selector)
	return ok && slices.ContainsFunc(models, func(m pi.ModelProjection) bool {
		return m.Provider == provider && m.ID == id
	})
}
