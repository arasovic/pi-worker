//go:build darwin || linux

package pi

import (
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// spawnHold launches a blocking fakepi in its own process group, so no test
// can signal the test runner's group.
func spawnHold(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(fakePiBin, "--hold")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("spawn hold: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd
}

// identityOf returns the pid and creation time of a live process.
func identityOf(t *testing.T, pid int) ProcessIdentity {
	t.Helper()
	item, err := process.NewProcess(int32(pid))
	if err != nil {
		t.Fatalf("inspect %d: %v", pid, err)
	}
	created, err := item.CreateTime()
	if err != nil {
		t.Fatalf("creation time of %d: %v", pid, err)
	}
	return ProcessIdentity{PID: pid, CreateTime: created}
}

// Real children must show up while processes come and go and another
// goroutine reads the table. A reused pid answers nothing.
func TestLiveDescendantsSeesRealChildrenUnderChurn(t *testing.T) {
	self := identityOf(t, os.Getpid())
	reused := ProcessIdentity{PID: self.PID, CreateTime: self.CreateTime + 1}
	stop := make(chan struct{})
	var other sync.WaitGroup
	other.Add(1)
	go func() {
		defer other.Done()
		for {
			select {
			case <-stop:
				return
			default:
				LiveDescendants([]ProcessIdentity{self})
			}
		}
	}()
	defer other.Wait()
	defer close(stop)

	for range 3 {
		cmd := spawnHold(t)
		isChild := func(p ProcessIdentity) bool { return p.PID == cmd.Process.Pid }
		deadline := time.Now().Add(3 * time.Second)
		for {
			got := LiveDescendants([]ProcessIdentity{self, reused})
			if len(got) == 2 && slices.ContainsFunc(got[0], isChild) {
				if len(got[1]) != 0 {
					t.Fatalf("descendants of a reused pid = %v, want none", got[1])
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("descendants = %v, want child %d", got, cmd.Process.Pid)
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
}

func TestDescendantsOfRoots(t *testing.T) {
	id := func(pid int, created int64) ProcessIdentity { return ProcessIdentity{PID: pid, CreateTime: created} }
	tree := []procRow{
		{id(100, 1000), 99},
		{id(200, 2000), 100},
		{id(300, 3000), 200},
		{id(400, 4000), 300},
		{id(250, 2500), 100},
		{id(500, 5000), 99},
		{id(600, 6000), 500},
	}
	tests := []struct {
		name  string
		table []procRow
		roots []ProcessIdentity
		want  [][]ProcessIdentity
	}{
		{
			name:  "every depth and branch of each root, a promoted child too",
			table: tree,
			roots: []ProcessIdentity{id(100, 1000), id(500, 5000), id(200, 2000)},
			want: [][]ProcessIdentity{
				{id(200, 2000), id(250, 2500), id(300, 3000), id(400, 4000)},
				{id(600, 6000)},
				{id(300, 3000), id(400, 4000)},
			},
		},
		{
			name:  "an absent root and a reused pid have none",
			table: tree,
			roots: []ProcessIdentity{id(900, 9000), id(100, 1001)},
			want:  [][]ProcessIdentity{nil, nil},
		},
		{
			name:  "pid 1 is never a root",
			table: []procRow{{id(1, 1), 0}, {id(2, 2), 1}},
			roots: []ProcessIdentity{id(1, 1)},
			want:  [][]ProcessIdentity{nil},
		},
		{
			name: "a self-parented root and a cycle end, each pid once",
			table: []procRow{
				{id(10, 1), 10},
				{id(11, 2), 10},
				{id(12, 3), 11},
				{id(11, 4), 12},
			},
			roots: []ProcessIdentity{id(10, 1)},
			want:  [][]ProcessIdentity{{id(11, 4), id(12, 3)}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := descendantsOfRoots(tt.roots, tt.table); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("descendantsOfRoots = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDescendantKillRejectsReusedPID(t *testing.T) {
	cmd := spawnHold(t)
	hold := identityOf(t, cmd.Process.Pid)
	killIdentified([]ProcessIdentity{{PID: hold.PID, CreateTime: hold.CreateTime + 1}})
	if !processAlive(hold.PID) {
		t.Fatal("kill with another creation time hit the process")
	}
	killIdentified([]ProcessIdentity{hold})
	_ = cmd.Wait() // an unreaped child stays a zombie
	waitProcessGone(t, hold.PID)
}

func TestChildTreeKill(t *testing.T) {
	newTree := func(t *testing.T) (*childTree, *exec.Cmd) {
		t.Helper()
		cmd := spawnHold(t)
		tree, err := newChildTree(cmd.Process)
		if err != nil {
			t.Fatalf("new child tree: %v", err)
		}
		return tree, cmd
	}
	t.Run("kills the child when inspection finds nothing", func(t *testing.T) {
		tree, cmd := newTree(t)
		tree.inspect = func(ProcessIdentity) []ProcessIdentity { return nil }
		if err := tree.kill(); err != nil {
			t.Fatalf("kill: %v", err)
		}
		_ = cmd.Wait()
		waitProcessGone(t, cmd.Process.Pid)
	})
	t.Run("signals nothing after the reap", func(t *testing.T) {
		tree, cmd := newTree(t)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if err := tree.kill(); !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("kill = %v, want os.ErrProcessDone", err)
		}
	})
}

// A pid of 0 or -1 would signal the caller's group or every process.
func TestNewChildTreeRefusesAPIDThatIsNoChild(t *testing.T) {
	for _, pid := range []int{-1, 0, 1} {
		if _, err := newChildTree(&os.Process{Pid: pid}); err == nil {
			t.Errorf("newChildTree(%d) = nil, want a refusal", pid)
		}
	}
}
