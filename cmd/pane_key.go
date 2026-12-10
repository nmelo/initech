package cmd

import (
	"os"

	"github.com/nmelo/initech/internal/tui"
)

// withPaneKey is req carrying this process's pane key (INITECH_PANE_KEY, set
// in every pane's environment), so a window can prove the caller's pane when
// the process walk cannot (ini-x8qm). The key rides in the request body only:
// never an argument, never printed. No key in the environment sends none.
func withPaneKey(req tui.IPCRequest) tui.IPCRequest {
	if req.PaneKey == "" {
		req.PaneKey = os.Getenv(tui.PaneKeyEnv)
	}
	return req
}
