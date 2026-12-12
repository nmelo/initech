package cmd

import (
	"fmt"
	"slices"

	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var startBead string

var startCmd = &cobra.Command{
	Use:   "start <role> [role...]",
	Short: "Bring stopped agents back into the session",
	Long: `Respawns the process for the specified agent(s) via IPC.
Use --bead to dispatch a bead after the agent restarts.`,
	Args: cobra.MinimumNArgs(1),
	RunE: runStart,
}

func init() {
	startCmd.Flags().StringVar(&startBead, "bead", "", "Bead ID to dispatch after agent starts")
	rootCmd.AddCommand(startCmd)
}

func runStart(cmd *cobra.Command, args []string) error {
	// A failure prints its one line, never the usage block (qa2, ini-rwci).
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if startBead != "" && len(args) > 1 {
		return fmt.Errorf("--bead can only be used when starting a single agent")
	}

	sockPath, proj, err := resolveSocket()
	if err != nil {
		return err
	}

	if proj != nil && !socketIsAnotherProject(sockPath, proj) {
		if note := startNotice(proj, args); note != "" {
			fmt.Fprintln(cmd.ErrOrStderr(), note)
		}
	}

	out := cmd.OutOrStdout()
	for _, roleName := range args {
		resp, err := ipcCallSocket(sockPath, tui.IPCRequest{
			Action: "start",
			Target: roleName,
		})
		if err != nil {
			fmt.Fprintf(out, "Warning: could not start %s: %v\n", roleName, err)
			continue
		}
		if !resp.OK {
			fmt.Fprintf(out, "Warning: %s: %s\n", roleName, resp.Error)
			continue
		}
		if resp.Data == "already running" {
			fmt.Fprintf(out, "%s is already running.\n", roleName)
		} else {
			fmt.Fprintf(out, "Started %s.\n", roleName)
		}

		// Dispatch bead if requested.
		if startBead != "" {
			if err := dispatchResume(out, sockPath, roleName, fmt.Sprintf("[from initech] Resume %s.", startBead)); err != nil {
				return err
			}
		}
	}
	return nil
}

// startNotice checks only roles the local project can resolve, before the
// first request even when the relevant role comes later in the batch.
func startNotice(proj *config.Project, targets []string) string {
	for _, role := range targets {
		if !slices.Contains(proj.Roles, role) {
			continue
		}
		agentType, _, _ := resolvePaneBehavior(proj.RoleOverrides[role])
		argv, _ := agentCommand(role, proj)
		if note := tui.BackgroundSessionNotice(agentType, argv); note != "" {
			return note
		}
	}
	return ""
}
