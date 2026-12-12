package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

func addForFlag(cmd *cobra.Command) {
	cmd.Flags().String("for", "", "Agent of this rig to act for (defaults to your own pane)")
}

// Keep the caller separate from the requested owner. An explicit owner uses
// a distinct action so an older window cannot ignore it and change the
// caller's own watch or job instead.
func ownerCall(cmd *cobra.Command, req tui.IPCRequest) (*tui.IPCResponse, error) {
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if flag := cmd.Flags().Lookup("for"); flag != nil && flag.Changed {
		req.For = flag.Value.String()
		if req.For == "" {
			return nil, errors.New(tui.NeedAgent)
		}
		req.Action += "_for"
	}
	req.From = os.Getenv("INITECH_AGENT")
	// A window before --for reads Target.
	if req.Action == "strip" {
		req.Target = req.From
	}
	resp, err := ipcCall(withPaneKey(req))
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		line := resp.Error
		if req.For != "" && strings.HasPrefix(line, "unknown action") ||
			strings.Contains(line, "this command acts for the agent whose pane runs it") ||
			strings.Contains(line, "initech cannot tell which agent's pane a call comes from") ||
			strings.HasPrefix(line, "run initech watch from inside") ||
			strings.HasPrefix(line, "outside any agent's pane there are no own watches") ||
			strings.HasPrefix(line, "initech strip runs inside") ||
			strings.HasPrefix(line, "initech strip sets only the strip") ||
			strings.HasPrefix(line, "a Codex pane cannot set a strip yet") {
			window := "window 1 of the target rig"
			if strings.HasPrefix(req.Action, "strip") {
				window = "the window or initech serve that hosts the strip"
			}
			return nil, fmt.Errorf("older initech running, restart %s to use this command from anywhere", window)
		}
	}
	return resp, nil
}
