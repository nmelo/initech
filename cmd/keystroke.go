package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var keystrokeCmd = &cobra.Command{
	Use:   "keystroke [host:]<agent> <key> [<key>...]",
	Short: "Press keys (Enter, Esc, arrows, digits...) in an agent's pane",
	Long: `Writes keys into the agent's terminal, up to eight in one call: enter,
esc, ctrl-c, y, n, up, down, left, right, tab, space, backspace and 0-9,
each name exactly as written. Nothing else is typed: no bracketed paste and
no Enter after it. A call with any other name, or more than eight keys, is
refused whole before its first key.

From a terminal or script with no agent identity, you can press any of
these keys, including at a dialog. At Claude Code's folder trust prompt
only y and n go through. Neither answers it. Open the pane to decide.
The app keeps its five single keys (enter, esc, ctrl-c, y and n).

An agent of another rig using INITECH_SOCKET can press keys in a plain
box, including Enter on a draft. It cannot answer dialogs or trust prompts.

Inside this rig, the sending pane identifies the agent even if its name
is unset. Each key is checked against the current screen:
  - Claude Code's account dialog ("This session belongs to another
    account"): only the rig's super, and only up, down, and enter when the
    selected option reads "Copy to <login> and continue". Matched by its
    words, never by its place: initech keystroke eng1 down down enter.
  - a plain input box: only enter, and only on a message initech typed
    that was not submitted.
  - anything else is refused: other dialogs, menus and pickers, folder
    trust, a screen initech cannot read, a pane the operator is typing in,
    and over 20 keys into one pane in 10 seconds (then a minute's pause).
The first key refused stops the call.

Prints "key <key> delivered to <agent>" (or "keys <k1>, <k2> delivered to
<agent>"), exit 0, once every key reached the agent's terminal. Otherwise it
prints "not delivered to <agent>: <reason>", exit 1, saying how many keys
went in. A key never wakes a suspended agent. During a send, outside keys
and app keys wait their turn. A local agent's key fails. Do-not-disturb
lets the operator's keys through and either rig's super with --urgent.

For an agent on another machine use host:agent; that machine's initech
judges the keys on its own screen and answers.`,
	SilenceUsage:  true,
	SilenceErrors: true,
	Args:          cobra.RangeArgs(2, 1+tui.KeystrokeMaxKeys),
	RunE:          runKeystroke,
}

var keystrokeUrgent bool

func init() {
	keystrokeCmd.Flags().BoolVar(&keystrokeUrgent, "urgent", false, "From super only: deliver now even if the agent is in do-not-disturb (logged); the same screen checks still apply")
	keystrokeCmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return fmt.Errorf("invalid keystroke flag (%q)", err.Error())
	})
	rootCmd.AddCommand(keystrokeCmd)
}

func runKeystroke(cmd *cobra.Command, args []string) error {
	target := args[0]
	var host string
	if idx := strings.Index(target, ":"); idx >= 0 {
		host, target = target[:idx], target[idx+1:]
		if host == "" {
			return fmt.Errorf("invalid keystroke host")
		}
	}
	return keystrokeAgent(cmd.ErrOrStderr(), target, host, args[1:], keystrokeUrgent)
}

// ipcCaller is one IPC round trip: ipcCall for the CLI (the socket it
// resolves), or a fixed rig's socket for the app service.
type ipcCaller func(tui.IPCRequest) (*tui.IPCResponse, error)

// keystrokeAgent is initech keystroke after argument parsing. A key name
// outside the table is refused here, before anything reaches the TUI.
func keystrokeAgent(w io.Writer, target, host string, keys []string, urgent bool) error {
	return keystrokeVia(w, ipcCall, target, host, keys, urgent, "")
}

// keystrokeVia is keystrokeAgent over call, sent as from ("" lets the socket
// call stamp the sender from INITECH_AGENT, as the CLI does). It writes the
// delivered line to w and returns the refusal as its error: the words the
// command prints either way.
func keystrokeVia(w io.Writer, call ipcCaller, target, host string, keys []string, urgent bool, from string) error {
	if reason := tui.KeystrokeTarget(host, target); reason != "" {
		return fmt.Errorf("not delivered: %s", reason)
	}
	name := target
	if host != "" {
		name = host + ":" + target
	}
	req := tui.IPCRequest{Action: "keystroke", Target: target, Host: host, Keys: keys, Urgent: urgent, From: from}
	if from == tui.OperatorSender {
		if len(keys) != 1 {
			return fmt.Errorf("the app sends one key at a time")
		}
		if !tui.OperatorKeystroke(keys) {
			return fmt.Errorf("not delivered to %s: unknown key %q; keys are enter, esc, ctrl-c, y, n", name, keys[0])
		}
		req.FromApp = true
	} else {
		if reason := tui.KeystrokeCheck(keys); reason != "" {
			return fmt.Errorf("not delivered to %s: %s", name, reason)
		}
		req = withPaneKey(req)
	}
	// Older windows read only Text and the operator stamp. Keep their
	// exact single-key format. Never give one a prefix of a list.
	if tui.OperatorKeystroke(keys) {
		req = stampSender(req)
		req.Text, req.Keys = keys[0], nil
		if req.From == tui.OutsideSender && req.PaneKey == "" {
			req.From = tui.OperatorSender
		}
	}
	clean := func(reason string) string {
		if req.PaneKey != "" {
			reason = strings.ReplaceAll(reason, req.PaneKey, "[redacted]")
		}
		return strings.Join(strings.Fields(reason), " ")
	}
	resp, err := call(req)
	if err != nil {
		return fmt.Errorf("%s", clean(err.Error()))
	}
	if !resp.OK {
		switch {
		case strings.HasPrefix(resp.Error, "unknown action"):
			return fmt.Errorf("not delivered to %s: older initech running; restart it for keystroke", name)
		case strings.HasPrefix(resp.Error, `unknown key ""`):
			return fmt.Errorf("not delivered to %s: older initech running; restart it for these keys", name)
		}
		return fmt.Errorf("not delivered to %s: %s", name, clean(resp.Error))
	}
	if resp.Delivery != tui.DeliveryDelivered {
		return fmt.Errorf("not delivered to %s: unexpected verdict %q", name, clean(resp.Delivery))
	}
	if len(keys) == 1 {
		fmt.Fprintf(w, "key %s delivered to %s\n", keys[0], name)
	} else {
		fmt.Fprintf(w, "keys %s delivered to %s\n", strings.Join(keys, ", "), name)
	}
	return nil
}
