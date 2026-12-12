package cmd

import (
	"fmt"
	"strings"

	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var restartBead string

var restartCmd = &cobra.Command{
	Use:   "restart <role>",
	Short: "Kill and restart a specific agent",
	Long: `Kills and respawns the specified agent's process via IPC.
A local Codex seat resumes the latest interactive CLI conversation in its
folder. Stop then start it for a new session. With no history, restart
starts normally. If continuation fails, restart starts fresh and exits 1.
If still unconfirmed after 30 seconds, it leaves the seat running and exits 2.
Use --bead to dispatch after restart, including a fresh fallback. An
unconfirmed restart leaves the bead unsent.`,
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
		msg := resp.Error
		if resp.Data != "" && (resp.RestartFresh || msg == tui.ResumeUnconfirmed(roleName)) {
			msg += "; " + resp.Data
		}
		if resp.Error == tui.ResumeUnconfirmed(roleName) {
			if restartBead != "" {
				msg += fmt.Sprintf("; bead not sent, use initech send %s 'Resume %s.'", roleName, restartBead)
			}
			return &noOpError{msg: msg}
		}
		if !resp.RestartFresh || restartBead == "" {
			return fmt.Errorf("%s", msg)
		}
		// The fallback is already up. Report its actual send verdict in
		// the same line as the loss, even for a hold or refusal.
		base := strings.Replace(msg, "; re-dispatch its bead", "", 1)
		var report strings.Builder
		if err := dispatchResume(&report, sockPath, roleName, restartMessage()); err != nil {
			return fmt.Errorf("%s; %w", base, err)
		}
		return fmt.Errorf("%s; bead %s", base, strings.TrimSpace(report.String()))
	}

	if strings.HasPrefix(resp.Data, tui.CodexClearedStart(roleName)) {
		fmt.Fprintln(out, resp.Data)
	} else if resp.Data != "" {
		// The messages held for the agent went to the new process (ini-f6kg).
		fmt.Fprintf(out, "Restarted %s; %s.\n", roleName, resp.Data)
	} else {
		fmt.Fprintf(out, "Restarted %s.\n", roleName)
	}
	printKeptWatches(out, roleName) // a restarted agent keeps its watches

	// Dispatch bead if requested.
	if restartBead != "" {
		return dispatchResume(out, sockPath, roleName, restartMessage())
	}

	return nil
}

func restartMessage() string {
	return fmt.Sprintf("[from initech] Restarted. Resume %s.", restartBead)
}
