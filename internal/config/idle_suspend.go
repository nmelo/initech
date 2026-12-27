package config

import (
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

// MinIdleSuspend is the shortest resource.idle_suspend: below it an agent
// would go to sleep in the ordinary pause between two messages.
const MinIdleSuspend = 10 * time.Minute

// IdleSuspend is resource.idle_suspend in initech.yaml: how long an agent
// sits idle before it is put to sleep. Absent is off. The text is kept as
// written, so a write that does not change the key leaves its bytes alone.
type IdleSuspend struct {
	d   time.Duration
	raw string
}

// ParseIdleSuspend reads a resource.idle_suspend value: a Go duration of at
// least MinIdleSuspend.
func ParseIdleSuspend(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a duration such as 30m or 1h", s)
	}
	if d < MinIdleSuspend {
		return 0, fmt.Errorf("%q is less than 10m", s)
	}
	return d, nil
}

// UnmarshalYAML fails the load on a value that cannot be used, naming the key
// and the line.
func (s *IdleSuspend) UnmarshalYAML(n *yaml.Node) error {
	d, err := ParseIdleSuspend(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: resource.idle_suspend: %w", n.Line, err)
	}
	s.d, s.raw = d, n.Value
	return nil
}

// MarshalYAML writes the value as it was read.
func (s IdleSuspend) MarshalYAML() (any, error) {
	if s.raw != "" {
		return s.raw, nil
	}
	return s.d.String(), nil
}

// IsZero reports the key as absent, so a config without it never gains it.
func (s IdleSuspend) IsZero() bool { return s.d == 0 }

// Value is the set time, zero when the rig set none: the sleep is off.
func (s IdleSuspend) Value() time.Duration { return s.d }
