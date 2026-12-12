package cmd

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var cronCmd = &cobra.Command{
	Use:   "cron",
	Short: "Schedule a message or a short command into a pane",
	Long: `Window 1 runs the schedule whenever the rig is up, through restarts and
after the session that added a job has ended. Recurring jobs live in
.initech/schedule.yaml. One-shots live in .initech/schedule-once.yaml.

Use --at "YYYY-MM-DD HH:MM" for one future minute in the rig's local time.
The job is removed when claimed, even if skipped or delivery fails.
For a recurring job use a time of day (09:30, optionally followed by weekdays,
weekends or days like mon,thu) or an interval of a minute or more (--every 15m).
Each job delivers a message or the output of a one-line command to one pane.
A command runs in the rig root and stops after 30 seconds. The message
includes its exit code and up to 2 KB of output.
With --quiet, a command job's run that exits 0 and prints
nothing but whitespace delivers nothing: no message, no wake, no line to
super. For a recurring job, cron list shows "quiet: exit 0, no output".
Any output, a non-zero exit, a stop or a command that did not run
delivers as usual. Deliveries go through the send path, so a dialog or
do-not-disturb holds them as usual. A job more than 15 minutes late, because
initech was down or the Mac slept, is skipped, once however many runs it
missed. The log records skips and cron list shows them for recurring jobs.
With --run-late it runs once instead and says how late. A delivery or command
failure goes to super. A failed one-shot delivery also goes to its owner.
A repeated delivery failure is reported once until the job delivers again.

Not a job runner: one line, no retries, no chaining, and no secrets in the
file. To change a job, remove it and add it again.`,
}

var cronListCmd = &cobra.Command{
	Use:   "list",
	Short: "Every job, its owner and its next run",
	Args:  cobra.NoArgs,
	RunE:  runCronList,
}

var (
	cronTo, cronAt, cronEvery, cronMessage, cronCommand string
	cronQuiet, cronRunLate                              bool
)

var cronAddCmd = &cobra.Command{
	Use:   "add --to <pane> (--at <time> | --every <interval>) (--message <text> | --command <line> [--quiet]) [--run-late]",
	Short: "Add a job for your pane or the named owner",
	Args:  cobra.NoArgs,
	RunE:  runCronAdd,
}

var cronRemoveCmd = &cobra.Command{
	Use:   "remove <id>",
	Short: "Remove your own job, or any job as super or from a terminal",
	Args:  cobra.ExactArgs(1),
	RunE:  runCronRemove,
}

func init() {
	addForFlag(cronAddCmd)
	addForFlag(cronRemoveCmd)
	cronAddCmd.Flags().StringVar(&cronTo, "to", "", "The pane to deliver to")
	cronAddCmd.Flags().StringVar(&cronAt, "at", "", `Once at a future local "YYYY-MM-DD HH:MM", or repeat at "09:30" or "09:30 weekdays"`)
	cronAddCmd.Flags().StringVar(&cronEvery, "every", "", "An interval of a minute or more, like 15m")
	cronAddCmd.Flags().StringVar(&cronMessage, "message", "", "The message to deliver")
	cronAddCmd.Flags().StringVar(&cronCommand, "command", "", "One line to run in the rig root; its output is delivered")
	cronAddCmd.Flags().BoolVar(&cronQuiet, "quiet", false, "With --command: a run that exits 0 with no output delivers nothing")
	cronAddCmd.Flags().BoolVar(&cronRunLate, "run-late", false, "Run once even when more than 15 minutes late (by default such a run is skipped)")
	cronCmd.AddCommand(cronListCmd, cronAddCmd, cronRemoveCmd)
	rootCmd.AddCommand(cronCmd)
}

func cronCall(cmd *cobra.Command, req tui.IPCRequest) (*tui.IPCResponse, error) {
	resp, err := ownerCall(cmd, req)
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		if strings.HasPrefix(resp.Error, "unknown action") {
			return nil, fmt.Errorf("this initech does not keep a schedule: upgrade initech and restart the rig")
		}
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return resp, nil
}

func runCronAdd(cmd *cobra.Command, _ []string) error {
	// Execute prints the refusal once. Cobra must not also print it.
	cmd.SilenceErrors = true
	if cronQuiet && cronMessage != "" {
		cmd.SilenceUsage = true
		return fmt.Errorf("--quiet goes with --command, not --message: only a command's run can be quiet")
	}
	body, _ := json.Marshal(tui.CronAddRequest{To: cronTo, At: cronAt, Every: cronEvery, Message: cronMessage, Command: cronCommand, Quiet: cronQuiet, RunLate: cronRunLate})
	resp, err := cronCall(cmd, tui.IPCRequest{Action: "cron_add", Text: string(body)})
	if err != nil {
		return err
	}
	// An initech from before --quiet ignores it and stores the job without
	// it; its reply then does not name quiet. Such an add never reports ok:
	// the job is removed again, nothing reaches stdout, one line, exit 1
	// (ini-bqqk). A job due between the add and the remove can run once.
	// Each flag is checked by its own word in the reply, wherever it sits.
	if cronQuiet && !strings.Contains(resp.Data, ", quiet") {
		return &cronQuietRefusal{rollBackQuietAdd(resp.Data)}
	}
	if cronRunLate && !strings.Contains(resp.Data, ", run late") {
		return &cronQuietRefusal{rollBackAdd(resp.Data, "--run-late", "would store the job without it")}
	}
	fmt.Fprintln(cmd.OutOrStdout(), resp.Data)
	return nil
}

// cronQuietRefusal is an add asked with --quiet that the running initech could
// not keep quiet: exit 1, its one line printed once, by Execute.
type cronQuietRefusal struct{ line string }

func (e *cronQuietRefusal) Error() string { return e.line }
func (e *cronQuietRefusal) ExitCode() int { return 1 }

// rollBackQuietAdd removes the job an add without quiet just stored, and says
// what became of it, in one line.
func rollBackQuietAdd(reply string) string {
	return rollBackAdd(reply, "--quiet", "would deliver every run")
}

// rollBackAdd removes the job an add just stored without flag (an initech
// older than flag dropped it), and says what became of it, in one line;
// consequence is what that older initech would do with the job.
func rollBackAdd(reply, flag, consequence string) string {
	name := strings.TrimPrefix(flag, "--")
	if name == "run-late" {
		name = "run late"
	}
	notAdded := "not added: the running initech is older than " + flag + " and " + consequence + "; restart initech on " + Version + " or later and add it again"
	id := addedJobID(reply)
	if id == "" {
		return "not added as " + name + ": the running initech is older than " + flag + ", and its reply named no job to remove (" + strconv.Quote(reply) + "): check initech cron list and remove the job; restart initech on " + Version + " or later and add it again"
	}
	resp, err := ipcCall(withPaneKey(tui.IPCRequest{Action: "cron_remove", Target: id}))
	switch {
	case err != nil:
		return "added " + id + " without " + name + " and could not remove it (" + err.Error() + "): remove it with initech cron remove " + id + "; restart initech on " + Version + " or later and add it again"
	case !resp.OK:
		return "added " + id + " without " + name + " and could not remove it (" + resp.Error + "): remove it with initech cron remove " + id + "; restart initech on " + Version + " or later and add it again"
	}
	return notAdded
}

// addedJobID is the id in an add reply, "added <id>, owned by <owner>"; "" when
// the reply does not have that shape.
func addedJobID(reply string) string {
	rest, ok := strings.CutPrefix(reply, "added ")
	if !ok {
		return ""
	}
	id, _, ok := strings.Cut(rest, ",")
	if !ok || id == "" || strings.ContainsAny(id, " \t") {
		return ""
	}
	return id
}

func runCronRemove(cmd *cobra.Command, args []string) error {
	resp, err := cronCall(cmd, tui.IPCRequest{Action: "cron_remove", Target: args[0]})
	if err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), resp.Data)
	return nil
}

func runCronList(cmd *cobra.Command, _ []string) error {
	resp, err := cronCall(cmd, tui.IPCRequest{Action: "cron_list"})
	if err != nil {
		return err
	}
	var jobs []tui.CronListing
	if err := json.Unmarshal([]byte(resp.Data), &jobs); err != nil {
		return fmt.Errorf("unreadable schedule from initech: %v", err)
	}
	out := cmd.OutOrStdout()
	if len(jobs) == 0 {
		fmt.Fprintln(out, "no jobs")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "OWNER\tID\tTO\tWHEN\tNEXT\tLAST\tWHAT")
	for _, j := range jobs {
		when := j.At
		if when == "" {
			when = "every " + j.Every
		}
		what := "message: " + j.Message
		if j.Command != "" {
			what = "command: " + j.Command
			if j.Quiet {
				what = "quiet " + what
			}
		}
		if j.RunLate {
			what = "run late " + what
		}
		if r := []rune(what); len(r) > 60 {
			what = string(r[:57]) + "..."
		}
		if note := tui.SetFromNote(j.SetFrom); note != "" {
			what += " (" + note + ")"
		}
		next := "-"
		if !j.Next.IsZero() {
			next = j.Next.Local().Format("Mon 15:04")
		}
		last := "-"
		if j.LastRun != nil {
			last = j.LastRun.Local().Format("Mon 15:04") + " " + j.LastResult
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", j.Owner, j.ID, j.To, when, next, last, what)
	}
	return w.Flush()
}
