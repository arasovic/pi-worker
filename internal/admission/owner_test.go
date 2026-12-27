package admission

import (
	"errors"
	"testing"
)

func TestCurrentOwnerNeedsACompleteIdentity(t *testing.T) {
	for name, tc := range map[string]struct {
		pid        int
		createTime int64
		err        error
	}{
		"no pid":                 {pid: 0, createTime: 1000},
		"failed lookup":          {pid: 100, createTime: 1000, err: errors.New("no process")},
		"zero creation time":     {pid: 100, createTime: 0},
		"negative creation time": {pid: 100, createTime: -1},
	} {
		procs := processes{
			self:       func() int { return tc.pid },
			createTime: func(int) (int64, error) { return tc.createTime, tc.err },
		}
		if owner, err := procs.current(); err == nil || owner != (OwnerIdentity{}) {
			t.Errorf("%s: current() = %+v, %v, want no identity and an error", name, owner, err)
		}
	}
}
