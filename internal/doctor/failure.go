package doctor

import (
	"context"
	"errors"
)

// FailureKind is why Run did not finish.
type FailureKind string

// The failure kinds.
const (
	FailureInternal     FailureKind = "internal"
	FailureTimeout      FailureKind = "timeout"
	FailureCancellation FailureKind = "cancellation"
)

// failure is the error of Run.
type failure struct {
	kind         FailureKind
	modelCatalog bool // the model catalog is what failed
}

func (f *failure) Error() string { return string(f.kind) }

// FailureKindOf returns why Run returned err.
func FailureKindOf(err error) FailureKind {
	var failed *failure
	if errors.As(err, &failed) {
		return failed.kind
	}
	return FailureInternal
}

// IsModelCatalogFailure reports whether err says that the model catalog could
// not be listed.
func IsModelCatalogFailure(err error) bool {
	var failed *failure
	return errors.As(err, &failed) && failed.modelCatalog
}

func contextFailure(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &failure{kind: FailureTimeout}
	}
	return &failure{kind: FailureCancellation}
}
