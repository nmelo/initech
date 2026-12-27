package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var protectOffFlag bool

var protectCmd = &cobra.Command{
	Use:   "protect [[host:]<agent>] [--off]",
	Short: "Keep an agent from being put to sleep by itself, under memory pressure or by idleness",
	Long: `Keep an agent from being put to sleep by itself, under memory pressure or by
idleness. --off takes the protection away. Without a name it lists who is
protected. It is the same mark P sets in the Agents panel, and it is kept
across a restart.

'initech suspend' still works on a protected agent. The p key and the pin
command are something else: they fix an agent's place in Live and protect
nothing. The agent named super is never put to sleep by idleness, protected
or not.

An agent on another machine is protected there. An initech that does not know
the command answers "older initech running; restart it for initech protect"
and exit 2, with nothing changed.

Requires a running initech TUI (connects via INITECH_SOCKET).`,
	Args: cobra.MaximumNArgs(1),
	RunE: runProtect,
}

func init() {
	protectCmd.Flags().BoolVar(&protectOffFlag, "off", false, "Take the protection away")
	rootCmd.AddCommand(protectCmd)
}

func runProtect(cmd *cobra.Command, args []string) error {
	req := tui.IPCRequest{Action: tui.ActionProtectList, From: os.Getenv("INITECH_AGENT")}
	if len(args) == 1 {
		req.Action = tui.ActionProtect
		req.Host, req.Target = splitHostAgent(args[0])
		if protectOffFlag {
			req.Text = "off"
		}
	} else if protectOffFlag {
		return errors.New("--off goes with an agent's name")
	}
	cmd.SilenceUsage = true
	resp, err := ipcCall(req)
	if err != nil {
		return err
	}
	if !resp.OK {
		if strings.HasPrefix(resp.Error, "unknown action") {
			cmd.SilenceErrors = true
			return &olderTUIError{"older initech running; restart it for initech protect"}
		}
		return errors.New(resp.Error)
	}
	fmt.Fprintln(cmd.OutOrStdout(), resp.Data)
	return nil
}
