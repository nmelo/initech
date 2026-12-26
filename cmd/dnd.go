package cmd

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var (
	dndAgent    string
	dndFor      time.Duration
	dndUntilOff bool
	dndThrough  string
)

var dndCmd = &cobra.Command{
	Use:   "dnd on|off|list|clear [<receipt>...]",
	Short: "Hold other agents' messages while you work (do-not-disturb), read and clear them",
	Long: `Puts your pane in do-not-disturb, or takes it out; lists and clears what
is held for it meanwhile.

While it is on, a message another agent sends you with initech send waits
in your pane's message queue instead of being typed into your input box.
The sender sees "held: <agent> is in do-not-disturb (<age>, <N> messages
ahead)" and exit 0. initech status shows "dnd <age>" beside your state. When the
queue is full (500 messages or 1 MiB) a new message is refused with "not delivered
to <agent>: do-not-disturb queue is full" and exit 1; the oldest is never
dropped.

It ends, and the held messages are delivered in the order they arrived,
one at a time through the normal path, when your turn ends (your pane stops
running: idle, waiting on a dialog, or quiet with a background job), when
you run dnd off, or, with --for, when that timer runs out, of any length.
A timer holds through the end of your turn. With --until-off it holds
through every turn end, with no timer, until dnd off (or super breaks it).
--for and --until-off together is an error.

dnd on again: a plain dnd on never shortens a hold in force (it keeps a
timer or an until-off); --for replaces a timer or an until-off with the new
timer; --until-off replaces a timer. The reply names what is in force:
until your turn ends, until <time>, or until off. Run against a pane that
is already idle, a plain dnd on says "pane is idle; do-not-disturb ends at
turn end". A message that cannot be delivered then is reported to the
operator once, with how long it waited.

The flag lives in the running initech only, and a restart clears it; the
messages it held are kept across the restart and delivered after it.
Your own typing is never held, nor is a
send run outside any pane (the operator's); super can
break through with initech send --urgent, which is logged. It trusts the
sender's word (INITECH_AGENT): a courtesy, not a security wall.

dnd list shows every message held for your own pane, whole, with its sender,
time and receipt, and ends with the command that clears them. dnd clear takes
out what you name, by receipt, or with --through everything in the list up to
that one; it is never typed, also not after a restart. Do-not-disturb stays as
it is. Only a message your list has shown can be cleared, so one that came
after it stays held. All that you name or nothing: exit 1 says why. A message
being typed at that moment is shown and cannot be cleared. The messages a
Codex or Antigravity agent has queued itself are not in the list. Both work on
your own pane only (INITECH_AGENT), without --agent.

The sender hears nothing: you clear by receipts from the list, which shows
each message whole, so it was read. A sender that asks for the receipt, or
watches it, is told that you read and cleared it and that it was not typed.

A restart of initech ends do-not-disturb and types what is still held; clear
first.

Inside a TUI pane (INITECH_AGENT set automatically):
  initech dnd list
  initech dnd clear --through <receipt>
  initech dnd clear <receipt> <receipt>
  initech dnd on
  initech dnd on --for 30m
  initech dnd on --until-off
  initech dnd off

Outside the TUI (must specify agent):
  initech dnd --agent eng1 off

Against an initech that does not know do-not-disturb, dnd prints "older
initech running; restart it for do-not-disturb" and exits 2. Against one
that does not know --until-off, or caps --for, dnd prints one line saying
so and when the hold will really end, and exits 0.`,
	Args:      cobra.MinimumNArgs(1),
	ValidArgs: []string{"on", "off", "list", "clear"},
	RunE:      runDND,
}

func init() {
	dndCmd.Flags().StringVar(&dndAgent, "agent", "", "Target agent name (auto-detected inside TUI via INITECH_AGENT)")
	dndCmd.Flags().DurationVar(&dndFor, "for", 0, "With on: end after this long (e.g. 30m, 3h) instead of at turn end")
	dndCmd.Flags().BoolVar(&dndUntilOff, "until-off", false, "With on: hold through turn ends until initech dnd off")
	dndCmd.Flags().StringVar(&dndThrough, "through", "", "With clear: every message in the list up to this receipt, that one included")
	rootCmd.AddCommand(dndCmd)
}

// exitOlderTUI is dnd's exit status when the running initech does not know
// the action: distinct from a refusal (1), so a script can tell them apart.
const exitOlderTUI = 2

// olderTUIDNDLine is what dnd prints against an initech that answers the
// action "unknown action".
const olderTUIDNDLine = "older initech running; restart it for do-not-disturb"

// olderTUIError is a request the running initech does not know.
type olderTUIError struct{ line string }

func (e *olderTUIError) Error() string { return e.line }
func (e *olderTUIError) ExitCode() int { return exitOlderTUI }

func runDND(cmd *cobra.Command, args []string) error {
	onOff := args[0]
	if onOff == "list" || onOff == "clear" {
		return runDNDHeld(cmd, onOff, args[1:])
	}
	if onOff != "on" && onOff != "off" {
		return fmt.Errorf("dnd takes on, off, list or clear, not %q", onOff)
	}
	if len(args) > 1 {
		return fmt.Errorf("dnd %s takes no more words, not %q", onOff, args[1])
	}
	if cmd.Flags().Changed("through") {
		return fmt.Errorf("--through goes with dnd clear")
	}
	agent := dndAgent
	if agent == "" {
		agent = os.Getenv("INITECH_AGENT")
	}
	if agent == "" {
		return fmt.Errorf("no agent specified (set --agent or run inside a TUI pane where INITECH_AGENT is set)")
	}
	untilOff := cmd.Flags().Changed("until-off") && dndUntilOff
	if untilOff && cmd.Flags().Changed("for") {
		return fmt.Errorf("--for and --until-off cannot go together")
	}
	if untilOff && onOff != "on" {
		return fmt.Errorf("--until-off goes with dnd on")
	}
	forSec := 0
	if cmd.Flags().Changed("for") {
		switch {
		case onOff != "on":
			return fmt.Errorf("--for goes with dnd on")
		case dndFor <= 0:
			return fmt.Errorf("--for must be more than 0")
		}
		forSec = int((dndFor + time.Second - 1) / time.Second) // a part second counts
	}
	cmd.SilenceUsage = true
	resp, err := ipcCall(tui.IPCRequest{Action: "dnd", Target: agent, Text: onOff, ForSec: forSec, UntilOff: untilOff})
	if err != nil {
		return err
	}
	if !resp.OK {
		if strings.HasPrefix(resp.Error, "unknown action") {
			cmd.SilenceErrors = true
			return &olderTUIError{olderTUIDNDLine}
		}
		return fmt.Errorf("%s", resp.Error)
	}
	fmt.Fprintln(cmd.OutOrStdout(), resp.Data)
	for _, n := range resp.Notices {
		fmt.Fprintln(cmd.ErrOrStderr(), n)
	}
	if line := olderDNDLine(agent, resp, forSec, untilOff); line != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), line)
	}
	return nil
}

// olderTUIHeldLine is what list and clear print against an initech that does not
// know them. It says what a restart does, because it is the only way to get them.
const olderTUIHeldLine = "older initech running; it knows dnd list and clear after a restart, and a restart types what is held"

// runDNDHeld lists or clears what is held for the caller's own pane (ini-zq8f).
func runDNDHeld(cmd *cobra.Command, what string, receipts []string) error {
	flags := cmd.Flags()
	switch {
	case flags.Changed("agent"):
		return fmt.Errorf("--agent goes with dnd on and off only")
	case flags.Changed("for"):
		return fmt.Errorf("--for goes with dnd on")
	case flags.Changed("until-off"):
		return fmt.Errorf("--until-off goes with dnd on")
	}
	agent := os.Getenv("INITECH_AGENT")
	if agent == "" {
		return fmt.Errorf("dnd %s works on your own pane: run it inside one (INITECH_AGENT is not set)", what)
	}
	req := tui.IPCRequest{Action: tui.ActionDNDList, Target: agent, From: agent}
	through := flags.Changed("through")
	if what == "list" {
		if through {
			return fmt.Errorf("--through goes with dnd clear")
		}
		if len(receipts) > 0 {
			return fmt.Errorf("dnd list takes no more words, not %q", receipts[0])
		}
	} else {
		if through == (len(receipts) > 0) || through && dndThrough == "" {
			return fmt.Errorf("name what to clear: --through <receipt>, or receipts from initech dnd list")
		}
		req.Action, req.Items = tui.ActionDNDClear, receipts
		if through {
			req.Text, req.Items = tui.ClearThrough, []string{dndThrough}
		}
	}
	cmd.SilenceUsage = true
	resp, err := ipcCall(req)
	if err != nil {
		return err
	}
	if !resp.OK {
		if strings.HasPrefix(resp.Error, "unknown action") {
			cmd.SilenceErrors = true
			return &olderTUIError{olderTUIHeldLine}
		}
		return fmt.Errorf("%s", resp.Error)
	}
	fmt.Fprintln(cmd.OutOrStdout(), resp.Data)
	return nil
}

// olderDNDLine is the one line dnd prints when the running initech did not
// hold as asked (ini-pt3j), saying when the hold will really end; "" when it
// did. An initech that does not know --until-off ignores it: its reply does
// not name until off. One from before timers drops --for: its reply names no
// end time. One that caps --for cuts it to an hour and says so in a notice.
func olderDNDLine(agent string, resp *tui.IPCResponse, forSec int, untilOff bool) string {
	timedPrefix := "do-not-disturb on for " + agent + " until "
	end := "at turn end"
	if strings.HasPrefix(resp.Data, timedPrefix) {
		if t := strings.Fields(strings.TrimPrefix(resp.Data, timedPrefix)); len(t) > 0 && t[0] != "off:" {
			end = "at " + t[0]
		}
	}
	switch {
	case untilOff && !strings.HasPrefix(resp.Data, timedPrefix+"off:"):
		return "the running initech does not know --until-off; do-not-disturb ends " + end
	case forSec > 0 && !strings.HasPrefix(resp.Data, timedPrefix):
		return "the running initech does not know --for; do-not-disturb ends at turn end"
	case forSec > 0:
		for _, n := range resp.Notices {
			if strings.Contains(n, "capped") {
				return "the running initech caps --for; do-not-disturb ends " + end
			}
		}
	}
	return ""
}
