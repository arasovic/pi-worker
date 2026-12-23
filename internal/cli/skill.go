package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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
		if opts.command == "receipt-path" {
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
	case "status", "receipt-path":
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
	switch {
	case errors.Is(err, os.ErrNotExist):
		inspection = missingReceipt(path)
	case err != nil:
		return a.fail("inspect skill status: %v", err)
	}
	inspection = withoutNulls(inspection)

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

// missingReceipt is the status of a machine with no receipt at path.
func missingReceipt(path string) skillinstall.Inspection {
	return skillinstall.Inspection{
		SchemaVersion: skillinstall.SchemaVersion,
		ReceiptPath:   path,
		Status:        skillinstall.StatusMissing,
		Recovery:      []string{skillinstall.SafeRecoveryCommand},
	}
}

// withoutNulls fills what an inspection left unset, so that the JSON document
// has no null and no empty state.
func withoutNulls(inspection skillinstall.Inspection) skillinstall.Inspection {
	inspection.VerifiedTargets = orEmpty(inspection.VerifiedTargets)
	inspection.TrackedTargets = orEmpty(inspection.TrackedTargets)
	inspection.AffectedTargets = orEmpty(inspection.AffectedTargets)
	inspection.Recovery = orEmpty(inspection.Recovery)
	if inspection.ExternalInspection.State == "" {
		inspection.ExternalInspection.State = skillinstall.ExternalInspectionUnavailable
	}
	inspection.ExternalInspection.Targets = orEmpty(inspection.ExternalInspection.Targets)
	return inspection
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
			fmt.Fprintf(w, "- %s (%s)\n", shownSkillValue(target.Path), shownSkillValue(string(target.Identity)))
		}
	}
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
