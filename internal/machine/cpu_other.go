//go:build !darwin

package machine

import "errors"

// CPU is unavailable here. The gate uses the configured load limit.
func CPU() (float64, error) { return 0, errors.ErrUnsupported }
