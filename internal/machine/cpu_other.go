//go:build !darwin

package machine

import (
	"context"
	"errors"
)

// CPU is unavailable here. The gate uses the configured load limit.
func CPU() (float64, error) { return 0, errors.ErrUnsupported }

// MinuteCPU is unavailable here, just like CPU.
func MinuteCPU(context.Context) (float64, error) { return 0, errors.ErrUnsupported }
