package supervisor

import "errors"

// joinErrors is errors.Join, except that a single error is returned as it is.
func joinErrors(errs ...error) error {
	var present []error
	for _, err := range errs {
		if err != nil {
			present = append(present, err)
		}
	}
	if len(present) == 1 {
		return present[0]
	}
	return errors.Join(present...)
}
