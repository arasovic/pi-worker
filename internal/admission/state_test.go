package admission

import (
	"strings"
	"testing"
)

func TestValidateRejectsMalformedState(t *testing.T) {
	valid := func() state {
		return state{SchemaVersion: 1, NextSequence: 3, Tickets: []ticket{
			queuedTicket("a", 1, testOwner), queuedTicket("b", 2, testOwner),
		}}
	}
	for name, tc := range map[string]struct {
		damage func(*state)
		want   string
	}{
		"other schema":              {func(s *state) { s.SchemaVersion = 2 }, "unsupported schemaVersion 2"},
		"zero nextSequence":         {func(s *state) { s.NextSequence = 0 }, "nextSequence must be positive"},
		"negative nextSequence":     {func(s *state) { s.NextSequence = -1 }, "nextSequence must be positive"},
		"no ticket list":            {func(s *state) { s.Tickets = nil }, "tickets must not be nil"},
		"empty id":                  {func(s *state) { s.Tickets[0].ID = "" }, "id must be non-empty"},
		"repeated id":               {func(s *state) { s.Tickets[1].ID = "a" }, "duplicate ticket id"},
		"zero sequence":             {func(s *state) { s.Tickets[0].Sequence = 0 }, "sequence must be positive"},
		"negative sequence":         {func(s *state) { s.Tickets[0].Sequence = -1 }, "sequence must be positive"},
		"repeated sequence":         {func(s *state) { s.Tickets[1].Sequence = 1 }, "must be greater than previous"},
		"descending sequences":      {func(s *state) { s.Tickets[0].Sequence, s.Tickets[1].Sequence = 2, 1 }, "must be greater than previous"},
		"empty runId":               {func(s *state) { s.Tickets[0].RunID = "" }, "runId must be non-empty"},
		"zero workerId":             {func(s *state) { s.Tickets[0].WorkerID = 0 }, "workerId must be positive"},
		"zero ownerPid":             {func(s *state) { s.Tickets[0].OwnerPID = 0 }, "ownerPid must be positive"},
		"zero ownerCreateTime":      {func(s *state) { s.Tickets[0].OwnerCreateTime = 0 }, "ownerCreateTime must be positive"},
		"unknown ticket state":      {func(s *state) { s.Tickets[0].State = "done" }, "unknown state"},
		"empty ticket state":        {func(s *state) { s.Tickets[0].State = "" }, "unknown state"},
		"nextSequence already used": {func(s *state) { s.NextSequence = 2 }, "must be greater than the largest"},
	} {
		st := valid()
		if err := st.validate(); err != nil {
			t.Fatalf("validate(valid state) = %v", err)
		}
		tc.damage(&st)
		if err := st.validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: validate() = %v, want %q", name, err, tc.want)
		}
	}
}
