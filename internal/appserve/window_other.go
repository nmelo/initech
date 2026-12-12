//go:build !darwin

package appserve

// RunWindowCopy leaves the installed executable in use outside macOS.
func RunWindowCopy(version string) error { return nil }
