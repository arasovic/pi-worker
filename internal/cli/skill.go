package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/arasovic/pi-worker/internal/skillinstall"
)

// shownSkillValueRunes bounds one value of the human status report.
const shownSkillValueRunes = 1024

type skillOptions struct {
	command string
	format  outputFormat
}

func (a *app) parseSkill(args []string) (action, error) {
	opts, err := parseSkillArgs(args)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) int {
		if code, ended := a.skillEnded(ctx); ended {
			return code
		}
		switch opts.command {
		case "install":
			return a.skillInstall(ctx, opts.format)
		case "receipt-path":
			return a.skillReceiptPath(ctx, opts.format)
		}
		return a.skillStatus(ctx, opts.format)
	}, nil
}

func parseSkillArgs(args []string) (skillOptions, error) {
	var opts skillOptions
	if len(args) == 0 {
		return opts, errors.New("skill requires a subcommand")
	}
	switch args[0] {
	case "install", "status", "receipt-path":
		opts.command = args[0]
	default:
		return opts, fmt.Errorf("unknown skill command %q", args[0])
	}
	s := scanArgs(args[1:])
	for s.scan() {
		if s.name != "--json" {
			return opts, s.unexpected()
		}
		if err := s.boolean(); err != nil {
			return opts, err
		}
		opts.format = jsonOutput
	}
	return opts, nil
}

// skillEnded reports a skill command whose ctx has ended. It is asked after
// each read, so that a cancel wins over what the read returned.
func (a *app) skillEnded(ctx context.Context) (code int, ended bool) {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		fmt.Fprintln(a.stderr, "pi-worker: skill timed out")
		return exitTimeout, true
	case errors.Is(ctx.Err(), context.Canceled):
		fmt.Fprintln(a.stderr, "pi-worker: skill cancelled")
		return exitCancelled, true
	}
	return exitOK, false
}

// receiptPath resolves where the installer keeps its receipt. It returns a
// non-zero exit code, the reason reported, when there is no usable path.
func (a *app) receiptPath(ctx context.Context) (string, int) {
	path, err := a.env.receiptPath()
	if code, ended := a.skillEnded(ctx); ended {
		return "", code
	}
	if err != nil {
		return "", a.fail("determine skill receipt path: %v", err)
	}
	if !filepath.IsAbs(path) {
		return "", a.fail("skill receipt path must be absolute: %q", path)
	}
	return path, exitOK
}

// skillInstall installs the skill and then reports as "skill status" does. Only
// a verified skill exits 0.
func (a *app) skillInstall(ctx context.Context, format outputFormat) int {
	path, code := a.receiptPath(ctx)
	if code != exitOK {
		return code
	}
	outcome, err := a.env.installSkill(ctx, path)
	switch {
	case err != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()):
		code, _ := a.skillEnded(ctx)
		return code
	case err != nil:
		fmt.Fprintf(a.stderr, "pi-worker: skill installation failed: %v\n", err)
	case outcome == skillinstall.OutcomeBlocked:
		fmt.Fprintln(a.stderr, "pi-worker: skill installation is blocked")
	case outcome == skillinstall.OutcomeSkipped:
		fmt.Fprintln(a.stderr, "pi-worker: the skill was installed in another way and stays as it is")
	}
	// The report of a finished install does not depend on a later cancel.
	code = a.skillStatus(context.WithoutCancel(ctx), format)
	if err != nil && code == exitOK {
		return exitNotReady
	}
	return code
}

func (a *app) skillReceiptPath(ctx context.Context, format outputFormat) int {
	path, code := a.receiptPath(ctx)
	if code != exitOK {
		return code
	}
	if format == jsonOutput {
		return a.printJSON("skill receipt path", struct {
			SchemaVersion int    `json:"schemaVersion"`
			ReceiptPath   string `json:"receiptPath"`
		}{skillinstall.SchemaVersion, path})
	}
	fmt.Fprintln(a.stdout, path)
	return exitOK
}

func (a *app) skillStatus(ctx context.Context, format outputFormat) int {
	path, code := a.receiptPath(ctx)
	if code != exitOK {
		return code
	}
	inspection, err := a.env.inspectReceipt(path)
	if code, ended := a.skillEnded(ctx); ended {
		return code
	}
	if err != nil {
		return a.fail("inspect skill status: %v", err)
	}
	if err := inspection.ExternalInspection.Err; err != nil {
		fmt.Fprintf(a.stderr, "pi-worker: external skill inspection unavailable: %v\n", err)
	}

	code = exitOK
	if inspection.Status != skillinstall.StatusVerified {
		code = exitNotReady
	}
	if format == jsonOutput {
		if failed := a.printJSON("skill status", inspection); failed != exitOK {
			return failed
		}
		return code
	}
	printSkillStatus(a.stdout, inspection)
	return code
}

func printSkillStatus(w io.Writer, inspection skillinstall.Inspection) {
	fmt.Fprintf(w, "status: %s\n", shownSkillValue(string(inspection.Status)))
	if inspection.Status == skillinstall.StatusStale {
		fmt.Fprintf(w, "stale: installed by %s, running %s; recovery: %s\n",
			shownSkillValue(inspection.InstallerVersion),
			shownSkillValue(inspection.ProgramVersion),
			shownSkillValue(skillinstall.SafeRecoveryCommand))
	}
	fmt.Fprintf(w, "receipt-path: %s\n", shownSkillValue(inspection.ReceiptPath))
	printSkillList(w, "verified-targets:", inspection.VerifiedTargets)
	if len(inspection.AffectedTargets) > 0 {
		fmt.Fprintln(w, "affected-targets:")
		for _, target := range inspection.AffectedTargets {
			fmt.Fprintf(w, "- %s (%s)\n", shownSkillValue(target.Path), shownSkillValue(string(target.State)))
			for _, recovery := range target.Recovery {
				fmt.Fprintf(w, "  - %s\n", shownSkillValue(recovery))
			}
		}
	}
	printSkillList(w, "recovery:", inspection.Recovery)
	fmt.Fprintf(w, "external-inspection: %s\n", shownSkillValue(string(inspection.ExternalInspection.State)))
	if len(inspection.ExternalInspection.Targets) > 0 {
		fmt.Fprintln(w, "external-targets:")
		for _, target := range inspection.ExternalInspection.Targets {
			fmt.Fprintf(w, "- %s (%s)\n", shownSkillValue(target.Path), externalIdentityMeaning[target.Identity])
		}
	}
}

var externalIdentityMeaning = map[skillinstall.ExternalIdentity]string{
	skillinstall.ExternalIdentityCurrent: "current; externally managed; may be stale",
	skillinstall.ExternalIdentityUnknown: "unknown; possibly newer version; inspect manually",
	skillinstall.ExternalIdentityNone:    "no recognized identity; inspect manually",
}

// printSkillList prints a heading and its values, and nothing when there are
// none.
func printSkillList(w io.Writer, heading string, values []string) {
	if len(values) == 0 {
		return
	}
	fmt.Fprintln(w, heading)
	for _, value := range values {
		fmt.Fprintf(w, "- %s\n", shownSkillValue(value))
	}
}

// shownSkillValue keeps one value on one line and of bounded length. The values
// come from files anyone may have edited.
func shownSkillValue(value string) string {
	flat := strings.Map(func(r rune) rune {
		if r < ' ' || r == '\x7f' {
			return ' '
		}
		return r
	}, value)
	runes := []rune(flat)
	if len(runes) <= shownSkillValueRunes {
		return flat
	}
	return string(runes[:shownSkillValueRunes-1]) + "…"
}
