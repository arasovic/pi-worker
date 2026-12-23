package bgtest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

const modulePath = "github.com/arasovic/pi-worker/"

// binary is a command of this module, built at most once per test run.
type binary struct {
	pkg  string
	once sync.Once
	dir  string
	path string
	err  error
}

var (
	fakePi   = binary{pkg: "internal/testutil/fakepi"}
	piWorker = binary{pkg: "cmd/pi-worker"}
)

// FakePi returns the path of the fake Pi executable.
func FakePi(t *testing.T) string {
	t.Helper()
	return fakePi.build(t)
}

// PiWorker returns the path of the pi-worker binary as it ships.
func PiWorker(t *testing.T) string {
	t.Helper()
	return piWorker.build(t)
}

// RemoveBuilds deletes what FakePi and PiWorker built. Call it from TestMain.
func RemoveBuilds() {
	for _, b := range []*binary{&fakePi, &piWorker} {
		if b.dir != "" {
			_ = os.RemoveAll(b.dir)
		}
	}
}

func (b *binary) build(t *testing.T) string {
	t.Helper()
	b.once.Do(func() {
		b.dir, b.err = os.MkdirTemp("", "pi-worker-bgtest-*")
		if b.err != nil {
			return
		}
		b.path = filepath.Join(b.dir, filepath.Base(b.pkg))
		if out, err := exec.Command("go", "build", "-o", b.path, modulePath+b.pkg).CombinedOutput(); err != nil {
			b.err = fmt.Errorf("%v\n%s", err, out)
		}
	})
	if b.err != nil {
		t.Fatalf("build %s: %v", b.pkg, b.err)
	}
	return b.path
}
