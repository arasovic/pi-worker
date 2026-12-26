package durable

import "errors"

// ErrLocked is what TryLock returns while the lock is taken.
var ErrLocked = errors.New("the lock is taken")
