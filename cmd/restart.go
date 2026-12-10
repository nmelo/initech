package cmd

import (
	"fmt"

	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var restartBead string

var restartCmd = &cobra.Command{
	Use:   "restart <role>",
	Short: "Kill and restart a specific agent",
	Long: `Kills and respawns the specified agent's process via IPC.
Use --bead to dispatch a bead after the agent restarts.`,
	Args: cobra.ExactArgs(1),
	RunE: runRestart,
}

func init() {
	restartCmd.Flags().StringVar(&restartBead, "bead", "", "Bead ID to dispatch after restart")
	rootCmd.AddCommand(restartCmd)
}

func runRestart(cmd *cobra.Command, args []string) error {
	// A failure prints its one line, never the usage block (qa2, ini-rwci).
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	sockPath, _, err := resolveSocket()
	if err != nil {
		return err
	}

	roleName := args[0]
	out := cmd.OutOrStdout()

	resp, err := ipcCallSocket(sockPath, tui.IPCRequest{
		Action: "restart",
		Target: roleName,
	})
	if err != nil {
		return fmt.Errorf("restart %s: %w", roleName, err)
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}

	if resp.Data != "" {
		// The messages held for the agent went to the new process (ini-f6kg).
		fmt.Fprintf(out, "Restarted %s; %s.\n", roleName, resp.Data)
	} else {
		fmt.Fprintf(out, "Restarted %s.\n", roleName)
	}
	printKeptWatches(out, roleName) // a restarted agent keeps its watches

	// Dispatch bead if requested.
	if restartBead != "" {
		return dispatchResume(out, sockPath, roleName, fmt.Sprintf("[from initech] Restarted. Resume %s.", restartBead))
	}

	return nil
}
