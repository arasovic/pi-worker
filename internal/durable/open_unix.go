//go:build darwin || linux || freebsd || openbsd || netbsd

package durable

import "syscall"

const noFollowFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
