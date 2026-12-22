//go:build !darwin && !linux

package tui

import (
	"net"
	"runtime"
	"time"
)

// Windows uses TCP, not named pipes. A per-pane token is the named future
// mechanism; this release refuses instead of pretending TCP supplies identity.
func connPeerPID(net.Conn) (int, error)   { return 0, connPlatformError(runtime.GOOS) }
func connParentPID(int) (int, error)      { return 0, connPlatformError(runtime.GOOS) }
func connProcessName(int) (string, error) { return "", connPlatformError(runtime.GOOS) }
func connProcessStart(int) (time.Time, error) {
	return time.Time{}, connPlatformError(runtime.GOOS)
}
