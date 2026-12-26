//go:build darwin || linux

package skillinstall

import (
	"os"
	"syscall"
)

// becomeOwnerOf gives up root for the rest of the process when home belongs to
// another user. sudo on macOS keeps HOME, and that user could not open what root
// leaves there.
func becomeOwnerOf(home string) error {
	info, err := os.Stat(home)
	if err != nil || os.Geteuid() != 0 {
		return nil // Without a home the install fails later and says why.
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid == 0 {
		return nil
	}
	group := int(owner.Gid)
	if err := syscall.Setgroups([]int{group}); err != nil {
		return os.NewSyscallError("setgroups", err)
	}
	if err := syscall.Setgid(group); err != nil {
		return os.NewSyscallError("setgid", err)
	}
	return os.NewSyscallError("setuid", syscall.Setuid(int(owner.Uid)))
}
