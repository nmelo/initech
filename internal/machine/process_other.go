//go:build !darwin && !linux && !windows

package machine

// No process identity reader on this platform.
func liveProcessName(int) string { return "" }
