//go:build !darwin && !linux

package admission

func lockState(string) (func(), error) {
	return nil, ErrUnsupported
}
