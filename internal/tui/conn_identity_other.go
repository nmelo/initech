//go:build !darwin && !linux

package tui

import (
	"net"
	"runtime"
)

// A TCP connection has no peer PID. Commands can still use the pane key
// and the caller's stamp.
func connPeerPID(net.Conn) (int, error)   { return 0, connPlatformError(runtime.GOOS) }
func connParentPID(int) (int, error)      { return 0, connPlatformError(runtime.GOOS) }
func connProcessName(int) (string, error) { return "", connPlatformError(runtime.GOOS) }
