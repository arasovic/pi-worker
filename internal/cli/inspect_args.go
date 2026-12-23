package cli

import "time"

// inspectTimeout bounds a command that only asks Pi something and was given no
// --timeout: models, doctor and config set default-model.
const inspectTimeout = 30 * time.Second

// inspectOptions are the flags of the read-only Pi inspections, models and
// doctor.
type inspectOptions struct {
	timeout time.Duration
	format  outputFormat
	debug   bool
}

func parseInspectArgs(args []string) (inspectOptions, error) {
	opts := inspectOptions{timeout: inspectTimeout}
	s := scanArgs(args)
	for s.scan() {
		var err error
		switch s.name {
		case "--timeout":
			opts.timeout, err = s.timeout()
		case "--json":
			opts.format = jsonOutput
			err = s.boolean()
		case "--debug":
			opts.debug = true
			err = s.boolean()
		default:
			err = s.unexpected()
		}
		if err != nil {
			return opts, err
		}
	}
	return opts, nil
}
