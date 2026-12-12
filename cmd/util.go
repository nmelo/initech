package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var utilCmd = &cobra.Command{
	Use:   "util <agents|glob|all> --since <duration|time> [--until <time>]",
	Short: "Show how local agents spent a period, with the group average",
	Long: `Read activity changes from this project's current and previous logs.
Select local agents by name, comma-separated list, quoted glob or all.
A duration counts back from --until (default now). Times are RFC 3339
or today's local HH:MM. Waiting means a prompt needs the operator.
Unknown time stays in the denominator. Covered is the time accounted for.
Without --until, Now shows the current state from initech status.`,
	Example: `  initech util 'eng*' --since 1h
  initech util eng1,eng2 --since 09:00 --until 10:00`,
	Args:          cobra.ExactArgs(1),
	SilenceErrors: true,
	SilenceUsage:  true,
	RunE:          runUtil,
}

var utilNow = time.Now

func init() {
	utilCmd.Flags().String("since", "", "duration before the end, or start time (required)")
	utilCmd.Flags().String("until", "", "end time (default now)")
	rootCmd.AddCommand(utilCmd)
}

func runUtil(cmd *cobra.Command, args []string) error {
	since, _ := cmd.Flags().GetString("since")
	until, _ := cmd.Flags().GetString("until")
	if cmd.Flags().Changed("until") && until == "" {
		return errors.New("--until needs an end time (RFC 3339 or HH:MM)")
	}
	// Both reports take the same local roles and time window. Util also
	// needs the full period to fit in a duration, with no future time.
	now := utilNow()
	start, end, err := ctxWindow(since, until, now)
	if err != nil {
		return err
	}
	if end.After(now) {
		return errors.New("--until must be no later than now")
	}
	if !start.Add(end.Sub(start)).Equal(end) {
		return errors.New("the requested period is too long to measure")
	}
	p := discoverProjectBestEffort()
	if p == nil {
		return errors.New("util needs a valid initech.yaml in this folder or a parent")
	}
	names, err := ctxAgents(args[0], p.Roles)
	if err != nil {
		return err
	}
	var current map[string]string
	if until == "" {
		current, err = utilCurrent(p)
		if err != nil {
			return err
		}
	}
	totals, err := utilHistory(p.Root, names, start, end, current)
	if err != nil {
		return err
	}
	return printUtil(cmd.OutOrStdout(), names, start, end, totals, current)
}

// Use the same list and labels as status. A stopped rig has no current
// observation. Never pair another project's snapshot with this one's log.
func utilCurrent(p *config.Project) (map[string]string, error) {
	sock := os.Getenv("INITECH_SOCKET")
	if sock == "" {
		sock = tui.SocketPath(p.Root, p.Name)
		if _, err := os.Stat(sock); errors.Is(err, os.ErrNotExist) {
			return map[string]string{}, nil
		}
	}
	resp, err := ipcCallSocket(sock, tui.IPCRequest{Action: "list"})
	if err != nil {
		return nil, fmt.Errorf("query TUI: %w", err)
	}
	if !resp.OK {
		return nil, fmt.Errorf("query TUI: %s", firstLine(resp.Error))
	}
	if socketIsAnotherProject(sock, p) && (resp.Project == nil || filepath.Clean(resp.Project.Root) != filepath.Clean(p.Root)) {
		return nil, errors.New("INITECH_SOCKET does not identify this project's log")
	}
	var panes []paneInfo
	if err := json.Unmarshal([]byte(resp.Data), &panes); err != nil {
		return nil, fmt.Errorf("parse pane list: %w", err)
	}
	states := make(map[string]string)
	for _, pi := range panes {
		if state := agentState(pi); pi.Host == "" && state != nil {
			states[pi.Name] = *state
		}
	}
	return states, nil
}

var utilStates = [...]string{"running", "waiting", "idle", "suspended", "dead", "unknown"}

type utilTimes map[string]time.Duration

func printUtil(out io.Writer, names []string, start, end time.Time, totals map[string]utilTimes, current map[string]string) error {
	d := end.Sub(start)
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "Period %s to %s (%s)\n", start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano), d)
	fmt.Fprint(w, "Agent")
	if current != nil {
		fmt.Fprint(w, "\tNow")
	}
	fmt.Fprintln(w, "\tRunning\tWaiting\tIdle\tSuspended\tDead\tUnknown\tCovered")
	sum := make(map[string]float64)
	for _, name := range names {
		fmt.Fprint(w, name)
		if current != nil {
			state := current[name]
			if state == "" {
				state = "unknown"
			}
			fmt.Fprint(w, "\t", state)
		}
		for _, state := range utilStates {
			ns := float64(totals[name][state])
			sum[state] += ns
			fmt.Fprintf(w, "\t%d%%", int(math.Round(ns*100/float64(d))))
		}
		fmt.Fprintf(w, "\t%s\n", d-totals[name]["unknown"])
	}
	fmt.Fprint(w, "Group")
	if current != nil {
		fmt.Fprint(w, "\t-")
	}
	for _, state := range utilStates {
		fmt.Fprintf(w, "\t%d%%", int(math.Round(sum[state]*100/(float64(d)*float64(len(names))))))
	}
	fmt.Fprintf(w, "\t%s\n", d-time.Duration(math.Round(sum["unknown"]/float64(len(names)))))
	return w.Flush()
}
