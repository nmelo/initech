package machine

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// A process handle remains valid after exit. Only an unsignalled handle
// identifies a running process, even if its exit code is STILL_ACTIVE.
func liveProcessName(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	var path [windows.MAX_PATH]uint16
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(h, 0, &path[0], &size); err != nil {
		return ""
	}
	if event, err := windows.WaitForSingleObject(h, 0); err != nil || event != uint32(windows.WAIT_TIMEOUT) {
		return ""
	}
	base := filepath.Base(windows.UTF16ToString(path[:size]))
	return strings.TrimSuffix(strings.ToLower(base), ".exe")
}
