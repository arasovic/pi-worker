package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/skillinstall"
)

// useInspection makes "skill status" report inspection or err.
func (cli *testCLI) useInspection(inspection skillinstall.Inspection, err error) {
	cli.useReceiptPath(absoluteReceiptPath)
	cli.env.inspectReceipt = func(string) (skillinstall.Inspection, error) { return inspection, err }
}

// No test writes there.
var absoluteReceiptPath = filepath.Join(os.TempDir(), "receipt.json")

// The values of a report come from files anyone may have edited, so each stays
// on one line of at most 1024 runes.
func TestSkillStatusHuman(t *testing.T) {
	for _, test := range []struct {
		name       string
		inspection skillinstall.Inspection
		code       int
		stdout     string
		stderr     string
	}{
		{
			name: "everything",
			code: 3,
			inspection: skillinstall.Inspection{
				Status: skillinstall.StatusStale, InstallerVersion: "0.5.0", ProgramVersion: "0.6.0",
				ReceiptPath:     "/receipt\nstatus: verified\x7f",
				VerifiedTargets: []string{"/verified\nforged"},
				TrackedTargets:  []string{"/tracked"},
				AffectedTargets: []skillinstall.AffectedTarget{{Path: "/affected\t1", State: "drifted", Recovery: []string{strings.Repeat("x", 1024), strings.Repeat("y", 1025)}}},
				Recovery:        []string{skillinstall.SafeRecoveryCommand},
				ExternalInspection: skillinstall.ExternalInspection{
					State:   skillinstall.ExternalInspectionPerformed,
					Targets: []skillinstall.ExternalTarget{{Path: "/external\rforged", Identity: skillinstall.ExternalIdentityCurrent}},
				},
			},
			stdout: "status: stale\n" +
				"stale: installed by 0.5.0, running 0.6.0; recovery: pi-worker skill install\n" +
				"receipt-path: /receipt status: verified \n" +
				"verified-targets:\n- /verified forged\n" +
				"affected-targets:\n- /affected 1 (drifted)\n  - " + strings.Repeat("x", 1024) + "\n  - " + strings.Repeat("y", 1023) + "…\n" +
				"recovery:\n- pi-worker skill install\n" +
				"external-inspection: performed\n" +
				"external-targets:\n- /external forged (current; externally managed; may be stale)\n",
		},
		{
			name: "nothing to list",
			inspection: skillinstall.Inspection{
				Status: skillinstall.StatusVerified, ReceiptPath: "/r",
				ExternalInspection: skillinstall.ExternalInspection{State: skillinstall.ExternalInspectionUnavailable, Err: errors.New("broken link")},
			},
			stdout: "status: verified\nreceipt-path: /r\nexternal-inspection: unavailable\n",
			stderr: "pi-worker: external skill inspection unavailable: broken link\n",
		},
	} {
		cli := newTestCLI()
		cli.useInspection(test.inspection, nil)
		code, stdout, stderr := cli.run(t, []string{"skill", "status"}, "")
		if code != test.code || stdout != test.stdout || stderr != test.stderr {
			t.Errorf("%s = (%d, %q, %q), want (%d, %q, %q)", test.name, code, stdout, stderr, test.code, test.stdout, test.stderr)
		}
	}
}

func TestSkillStatusJSON(t *testing.T) {
	cli := newTestCLI()
	cli.useInspection(skillinstall.Inspection{
		SchemaVersion: 1, ReceiptPath: "/r", Status: skillinstall.StatusDrifted, InstallerVersion: "0.5.0", ProgramVersion: "0.6.0",
		VerifiedTargets: []string{"/v"}, TrackedTargets: []string{"/v", "/a"},
		AffectedTargets: []skillinstall.AffectedTarget{{Path: "/a", State: "drifted", Recovery: []string{"fix"}}},
		Recovery:        []string{"redo"},
		ExternalInspection: skillinstall.ExternalInspection{
			State:   skillinstall.ExternalInspectionPerformed,
			Targets: []skillinstall.ExternalTarget{{Path: "/e", Identity: skillinstall.ExternalIdentityUnknown}},
		},
	}, nil)
	code, stdout, stderr := cli.run(t, []string{"skill", "status", "--json"}, "")
	want := `{"schemaVersion":1,"receiptPath":"/r","status":"drifted","installerVersion":"0.5.0","programVersion":"0.6.0",` +
		`"verifiedTargets":["/v"],"trackedTargets":["/v","/a"],"affectedTargets":[{"path":"/a","state":"drifted","recovery":["fix"]}],` +
		`"recovery":["redo"],"externalInspection":{"state":"performed","targets":[{"path":"/e","identity":"unknown"}]}}` + "\n"
	if code != 3 || stdout != want || stderr != "" {
		t.Errorf("drifted = (%d, %q, %q), want exit 3 and %q", code, stdout, stderr, want)
	}

	// The real inspection, of a receipt that does not exist and of a corrupt one.
	t.Setenv("HOME", t.TempDir())
	cli = newTestCLI()
	path := filepath.Join(t.TempDir(), "skill-install.json")
	cli.useReceiptPath(path)
	code, stdout, stderr = cli.run(t, []string{"skill", "status", "--json"}, "")
	want = fmt.Sprintf(`{"schemaVersion":1,"receiptPath":%q,"status":"missing","verifiedTargets":[],"trackedTargets":[],"affectedTargets":[],`+
		`"recovery":["pi-worker skill install"],"externalInspection":{"state":"performed","targets":[]}}`, path) + "\n"
	if code != 3 || stdout != want || stderr != "" {
		t.Errorf("missing = (%d, %q, %q), want exit 3 and %q", code, stdout, stderr, want)
	}

	writeFile(t, path, "{")
	code, stdout, stderr = cli.run(t, []string{"skill", "status", "--json"}, "")
	if code != 9 || stdout != "" || !strings.HasPrefix(stderr, "pi-worker: inspect skill status: ") {
		t.Errorf("corrupt receipt = (%d, %q, %q), want exit 9 and no document", code, stdout, stderr)
	}
}

func TestSkillReceiptPathAndFailures(t *testing.T) {
	relative := filepath.Join("relative", "receipt.json")
	at := func(path string, err error) func(*testCLI) {
		return func(cli *testCLI) { cli.env.receiptPath = func() (string, error) { return path, err } }
	}
	for _, test := range []struct {
		args   string
		setup  func(*testCLI)
		code   int
		stdout string
		stderr string
	}{
		{args: "skill receipt-path", setup: at(absoluteReceiptPath, nil), stdout: absoluteReceiptPath + "\n"},
		{args: "skill receipt-path --json", setup: at(absoluteReceiptPath, nil), stdout: fmt.Sprintf(`{"schemaVersion":1,"receiptPath":%q}`, absoluteReceiptPath) + "\n"},
		{args: "skill receipt-path --json", setup: at(relative, nil), code: 9, stderr: fmt.Sprintf("skill receipt path must be absolute: %q", relative)},
		{args: "skill status", setup: at(relative, nil), code: 9, stderr: fmt.Sprintf("skill receipt path must be absolute: %q", relative)},
		{args: "skill receipt-path", setup: at("", errors.New("no home")), code: 9, stderr: "determine skill receipt path: no home"},
		{args: "skill status --json", setup: func(cli *testCLI) { cli.useInspection(skillinstall.Inspection{}, errors.New("broken")) }, code: 9, stderr: "inspect skill status: broken"},
		{args: "skill install --json", setup: func(*testCLI) {}, code: 3, stderr: "the skill comes with the npm package; install it with: npx --yes pi-worker skill install"},
	} {
		cli := newTestCLI()
		test.setup(cli)
		if test.stderr != "" {
			test.stderr = "pi-worker: " + test.stderr + "\n"
		}
		code, stdout, stderr := cli.run(t, strings.Fields(test.args), "")
		if code != test.code || stdout != test.stdout || stderr != test.stderr {
			t.Errorf("%s = (%d, %q, %q), want (%d, %q, %q)", test.args, code, stdout, stderr, test.code, test.stdout, test.stderr)
		}
	}
}

// A command whose context ends at any step reports that and prints no result.
func TestSkillEnded(t *testing.T) {
	for _, during := range []string{"start", "path", "inspection"} {
		for _, args := range []string{"skill status --json", "skill receipt-path"} {
			if during == "inspection" && strings.HasPrefix(args, "skill receipt-path") {
				continue
			}
			cli := newTestCLI()
			ctx, cancel := context.WithCancel(context.Background())
			end := func(at string) {
				if at == during {
					cancel()
				}
			}
			end("start")
			cli.env.receiptPath = func() (string, error) {
				end("path")
				return absoluteReceiptPath, nil
			}
			cli.env.inspectReceipt = func(string) (skillinstall.Inspection, error) {
				if during != "inspection" {
					t.Errorf("%s ended at %s inspected the receipt", args, during)
				}
				end("inspection")
				return skillinstall.Inspection{Status: skillinstall.StatusVerified}, nil
			}
			code, stdout, stderr := cli.runContext(t, ctx, strings.Fields(args), "")
			if code != 8 || stdout != "" || stderr != "pi-worker: skill cancelled\n" {
				t.Errorf("%s ended at %s = (%d, %q, %q), want exit 8", args, during, code, stdout, stderr)
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	code, stdout, stderr := newTestCLI().runContext(t, ctx, []string{"skill", "status"}, "")
	if code != 7 || stdout != "" || stderr != "pi-worker: skill timed out\n" {
		t.Errorf("past its deadline = (%d, %q, %q), want exit 7", code, stdout, stderr)
	}
}

// The installer writes this document and Load reads it back.
func TestDurableReceiptJSONShape(t *testing.T) {
	data, err := json.Marshal(skillinstall.Receipt{
		SchemaVersion:    skillinstall.SchemaVersion,
		InstallerVersion: "0.1.0",
		SkillsVersion:    "1.7.0",
		Outcome:          skillinstall.OutcomeSkipped,
		Targets:          []skillinstall.Target{},
		AffectedTargets:  []skillinstall.AffectedTarget{},
		Recovery:         []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"schemaVersion":1,"installerVersion":"0.1.0","skillsVersion":"1.7.0","outcome":"skipped","targets":[],"affectedTargets":[],"recovery":[]}`
	if string(data) != want {
		t.Errorf("receipt = %s, want %s", data, want)
	}
	path := filepath.Join(t.TempDir(), "receipt.json")
	writeFile(t, path, want+"\n")
	if _, err := skillinstall.Load(path); err != nil {
		t.Errorf("load the written receipt: %v", err)
	}
}
