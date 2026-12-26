package skillinstall

import (
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"testing"
)

func TestInspectReportsInstallsTheReceiptDoesNotName(t *testing.T) {
	home := newHome(t)
	at := func(agent string) string { return filepath.Join(home, agent, "skills", skillName) }
	receipt := writeReceipt(t, newReceipt(OutcomeInstalled, installSkill(t, at(".agents"))))
	installSkill(t, at(".augment"))
	moveAndLink(t, at(".augment"))
	installSkill(t, at(".claude"))
	writeFile(t, filepath.Join(at(".claude"), IdentityFile), "pi-worker-skill/v2\n")
	writeFile(t, filepath.Join(at(".hermes"), skillFile), skillText)

	got, err := Inspect(receipt)
	want := ExternalInspection{State: ExternalInspectionPerformed, Targets: []ExternalTarget{
		{at(".augment"), ExternalIdentityCurrent},
		{at(".claude"), ExternalIdentityUnknown},
		{at(".hermes"), ExternalIdentityNone},
	}}
	if err != nil || !reflect.DeepEqual(got.ExternalInspection, want) {
		t.Fatalf("external inspection = %+v, %v, want %+v", got.ExternalInspection, err, want)
	}

	// One place that cannot be read leaves the others unsaid.
	replaceWithLink(t, at(".hermes"), "missing")
	got, err = Inspect(receipt)
	external := got.ExternalInspection
	if err != nil || external.State != ExternalInspectionUnavailable || external.Targets == nil || len(external.Targets) != 0 {
		t.Fatalf("external inspection with a broken link = %+v, %v, want unavailable without targets", external, err)
	}
	if !errors.Is(external.Err, fs.ErrNotExist) {
		t.Errorf("reason = %v, want the broken link", external.Err)
	}
}
