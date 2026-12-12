package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var sendCmd = &cobra.Command{
	Use:   "send [host:]<agent> [--after] <text> | --stdin | -f <file> | --withdraw <receipt>",
	Short: "Send text to an agent's terminal",
	Long: `Injects text into the specified agent's PTY. By default appends Enter
to execute the text as a command. Use --no-enter to send text without Enter.

WARNING: backticks in a double-quoted message are consumed by YOUR shell
(command substitution) before initech ever sees them — the backticked text is
silently deleted from the delivered message. For bodies containing backticks,
use the shell-safe input paths, or single quotes:

  printf 'use %s to disable the job' '` + "`if: false`" + `' | initech send eng1 --stdin
  initech send eng1 -f draft.txt        # read body from a file
  initech send eng1 -f -                # same as --stdin
  initech send eng1 'use ` + "`if: false`" + ` to disable'   # single quotes are safe

The body from --stdin or -f is delivered byte-for-byte; the shell never
re-evaluates it.

Delivered means the message was seen in the agent's input box and taken.
send waits for that (usually within two seconds, up to about three when Codex
needs a retry), prints one line and exits with:

  0  delivered to <agent>
  1  not delivered to <agent>: <reason>
     (one reason: a message to a Claude Code agent that begins with "/" and
     is longer than 800 characters, or more than 3 lines, would paste rather
     than run as a command, so it is refused before anything is typed)
  1  not submitted: too short to prove it is ours; your text is in <agent>'s box, peek <agent>
  2  submit withheld, awaiting composer repaint: not confirmed; peek <agent>; receipt <id>
  2  could not confirm delivery to <agent>: <reason>; peek the pane
  0  sent to <agent>, unconfirmed: no delivery check for this agent type
     (generic commands other than agy and Grok Build)
  0  steered into <agent>'s running task
  0  queued by <agent> behind its running task, N ahead (Codex)
  0  queued by <agent>: runs at the next step of its running task, N ahead (Codex or agy)
  0  held for <agent>: queued behind a running task, N ahead (receipt <id>)
     (--after waits for idle on Codex and agy. Grok Build always waits for idle.)
  0  held: <agent> is at a dialog (<name>), N ahead (receipt <id>)
  0  withdrawn: <id> (send <agent> --withdraw <id> before typing starts)
  0  deferred to <agent> (a dialog is open, or the pane is not reading its input;
     delivered when it closes or reads again)
  0  deferred to <agent> — the Mac is at its ceiling; will wake and deliver when
     it is under (a suspended agent, and the machine at its ceiling)
  0  held: <agent> is in do-not-disturb (<age>, <N> messages ahead)
     (delivered, in order, when it ends)
  1  not delivered to <agent>: do-not-disturb queue is full
  1  not delivered to <agent>: only super may break do-not-disturb

An agent in do-not-disturb (initech dnd) holds every send to it, from an
agent or from outside any pane (a terminal or a script): only the
operator's typing and the web companion go straight in.
super, or you from a terminal outside any pane, may break through with
--urgent, which delivers now and leaves a line in the TUI log and the
event log; --urgent from any other agent is refused, and to an agent not
in do-not-disturb it is an ordinary send. The sender
is whoever INITECH_AGENT names: do-not-disturb trusts that word, as a
courtesy between agents, not a security wall.

A refused send (no such agent, agent not running) exits 1 with the reason.

A bare agent name resolves to any agent connected to this TUI, whether
local or remote — no host prefix required:

  initech send eng1 "status?"
  initech send eng9 "rebase onto main"

Agents on a connected peer machine are addressed exactly like local ones, so
the second example reaches eng9 on its peer without naming the host.

Use the qualified host:agent form to name a machine explicitly:

  initech send laptop:super "Phase 2 complete"
  initech send workbench:shipper "Release v1.9"

The host name is the peer_name from the remote machine's initech.yaml.
Run 'initech status' to see all agents and their hosts.

Disambiguation: when the same agent name exists on more than one machine,
a bare name resolves to the first matching pane, which is not guaranteed to
be the one you meant. Use host:agent to target a specific machine's agent.

Requires a running initech TUI (connects via INITECH_SOCKET).`,
	Args: cobra.MinimumNArgs(1),
	RunE: runSend,
}

var (
	sendAfter    bool
	sendWithdraw string
	sendNoEnter  bool
	sendUrgent   bool
	sendStdin    bool
	sendFile     string
)

func init() {
	sendCmd.Flags().BoolVar(&sendAfter, "after", false, "Hold for a working agent until it is idle")
	sendCmd.Flags().StringVar(&sendWithdraw, "withdraw", "", "Withdraw a held message by its receipt before it is typed")
	sendCmd.Flags().BoolVar(&sendNoEnter, "no-enter", false, "Don't append Enter after the text")
	sendCmd.Flags().BoolVar(&sendUrgent, "urgent", false, "From super or outside a pane only: deliver now even if the agent is in do-not-disturb (logged)")
	sendCmd.Flags().BoolVar(&sendStdin, "stdin", false, "Read the message body from stdin (shell-safe: no command substitution)")
	sendCmd.Flags().StringVarP(&sendFile, "file", "f", "", "Read the message body from a file; \"-\" means stdin")
	rootCmd.AddCommand(sendCmd)
	rootCmd.PersistentFlags().BoolVar(&allowDevDelivery, "allow-dev-delivery", false,
		"Allow a dev build (any version that is not a plain release number) to run a delivery-effect command against a live session")
}

// allowDevDelivery bypasses the dev-build guard below when set explicitly.
// Deliberately a FLAG, not an environment variable: an env var would be a
// second copy of the exact "inherited, never consciously set" failure this
// guard exists to close (INITECH_SOCKET is injected into every agent pane,
// which is what let a dev build silently drive the live fleet in the first
// place). A flag must be typed by hand on every invocation.
var allowDevDelivery bool

// deliveryEffectActions are the IPC actions that mutate a LIVE session's
// state or inject an action into it (as opposed to read-only queries). Every
// command below shares this list via ipcCallSocket, the one chokepoint every
// IPC-backed command in this package funnels through (verified: only 2 direct
// tui.DialIPC callers exist anywhere in cmd/, both inside this file).
//
//   - send, clear (clear's own Action is "send" with Text: "/clear")
//   - restart, stop, quit (down's Action) — kill/respawn/shut down a pane or
//     the whole session
//   - interrupt — Ctrl+C equivalent into a live pane
//   - bead — sets bead ID/title metadata (assign and deliver route through
//     this action too)
//   - start, add — launch a new live agent pane/process
//   - remove — kill/remove a pane
//   - emit_event — assign's event emission
//
// status/peek/patrol/peers/whoami use "list"/"peek"/"peers_query"/etc., which
// deliberately are NOT in this set, so read-only commands keep their current
// behavior unchanged (ini-grg3 AC).
var deliveryEffectActions = map[string]bool{
	"withdraw":   true,
	"send_after": true,
	"send":       true,
	"restart":    true,
	"stop":       true,
	"quit":       true,
	"interrupt":  true,
	"keystroke":  true,
	"bead":       true,
	"start":      true,
	"add":        true,
	"remove":     true,
	"emit_event": true,
	"dnd":        true,
}

// isDevBuild reports whether this binary is anything but a released one
// (ini-grg3): any version that is not a plain release number
// (tui.IsReleaseVersion, the one meaning of dev build; a hand-set version or a
// prerelease reads dev too).
//
// That test on cmd.Version (ldflag-injected at release time by
// goreleaser; "dev" is the hardcoded default for any local `go
// build`/`make build`) is SUFFICIENT ON ITS OWN. Do not add a second gate
// that can override it to false: a prior version of this function also
// consulted runtime/debug's build info and required "(devel)" (or absent)
// before agreeing the binary was a dev build, treating any other value as
// evidence of a legitimate `go install pkg@version`. That was wrong on this
// toolchain (go1.26.4): a real `make build`/`go build .` run from a clean,
// tagged, NON-submodule checkout embeds a genuine computed pseudo-version
// (e.g. "v1.31.2-0.20260730144731-4f96ef884dbd"), not "(devel)" — verified
// empirically against a plain `git clone`, not assumed (the submodule-style
// checkout every agent workspace uses for src/ happens to suppress VCS
// stamping, which is why an earlier check from inside one produced "(devel)"
// and looked correct). So the build-info condition silently disabled the
// guard for exactly the common case it exists to catch. `go install` is
// separately confirmed to be blocked outright by this repo's go.mod replace
// directive (reverified, not just carried forward), so there is no live
// scenario the extra check was protecting anyway, and no unit test can
// express the distinction it was chasing: a go-test binary's own build info
// never matches what a sibling `go build`/`make build` produces, so a test
// asserting build-info behavior only ever proves go-test's shape, not a real
// build's. Verify manually instead: `make build`, then run the binary
// against a nonexistent socket path; the guard's refusal error is the
// expected result, a raw dial error means it did not fire.
func isDevBuild() bool {
	if isRunningUnderGoTest() {
		return false
	}
	return !tui.IsReleaseVersion(Version)
}

// isRunningUnderGoTest reports whether this binary was compiled and run by
// `go test`, in which case the dev-build guard never applies: every existing
// test in this package dials a throwaway fake socket it spun up itself, never
// a real live session, so it is not the scenario the guard exists to stop
// (ini-grg3). Wraps testing.Testing (Go 1.21+), the standard library's own
// sanctioned way to detect this from production code. Overridable so
// ini-grg3's own regression tests can force it off to exercise the real
// refusal/allow logic; every other test in this package needs no changes.
var isRunningUnderGoTest = testing.Testing

func runSend(cmd *cobra.Command, args []string) error {
	target := args[0]

	// Parse host:agent format for cross-machine routing.
	var host string
	if idx := strings.Index(target, ":"); idx >= 0 {
		host = target[:idx]
		target = target[idx+1:]
	}

	if cmd.Flags().Changed("withdraw") {
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		if len(args) != 1 || sendAfter || cmd.Flags().Changed("stdin") || cmd.Flags().Changed("file") || cmd.Flags().Changed("urgent") || cmd.Flags().Changed("no-enter") {
			return fmt.Errorf("--withdraw takes only the target and receipt")
		}
		if strings.TrimSpace(sendWithdraw) == "" {
			return fmt.Errorf("a withdrawal receipt is required")
		}
		resp, err := ipcCall(tui.IPCRequest{Action: "withdraw", Target: target, Host: host, Text: sendWithdraw})
		if err != nil {
			return err
		}
		if !resp.OK {
			return errors.New(resp.Error)
		}
		if resp.Data != "withdrawn: "+sendWithdraw {
			return errors.New("the peer did not confirm withdrawal")
		}
		fmt.Fprintln(cmd.ErrOrStderr(), resp.Data)
		return nil
	}
	text, err := resolveSendBody(cmd, args)
	if err != nil {
		return err
	}
	// From here a failure is the send's answer, printed once as its own
	// line: not a usage error, and not prefixed "Error:" (ini-69fy).
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	action := "send"
	if sendAfter {
		action = "send_after"
	}
	_, err = deliverRequestVia(cmd.ErrOrStderr(), ipcCall, tui.IPCRequest{Action: action, Target: target, Host: host, Text: text, Enter: !sendNoEnter, Urgent: sendUrgent})
	return err
}

// exitUnconfirmed is initech send's exit status when it could not confirm
// delivery either way (ini-69fy): distinct from delivered (0) and from not
// delivered or refused (1), so a script can tell them apart.
const exitUnconfirmed = 2

// olderTUIVerdictReason is why a send could not confirm when the TUI that
// answered is older than the CLI: it answers before its verdict.
const olderTUIVerdictReason = "older initech running; restart it for delivery verdicts"

// unconfirmedSendError is a send that could not confirm delivery: its line,
// and exit status 2.
type unconfirmedSendError struct{ line, reason string }

func (e *unconfirmedSendError) Error() string { return e.line }
func (e *unconfirmedSendError) ExitCode() int { return exitUnconfirmed }

func unconfirmedSend(name, reason string) error {
	return &unconfirmedSendError{line: fmt.Sprintf("could not confirm delivery to %s: %s; peek the pane", name, reason), reason: reason}
}

// deliverText is initech send's delivery: one send request to the TUI and
// the same report on w. assign's no-bead dispatch goes through it too, so
// that message is delivered and reported exactly as initech send would.
//
// The TUI answers after the submit verdict (ini-69fy): delivered (seen in the
// box and taken) prints "delivered to"; not delivered comes back as the
// TUI's error, "not delivered to <agent>: <reason>"; could not confirm is an
// unconfirmedSendError. An agent type with no composer check prints "sent to
// <agent>, unconfirmed", exit 0. A deferral reads as before.
func deliverText(w io.Writer, target, host, text string, enter, urgent bool) error {
	_, err := deliverTextVerdict(w, target, host, text, enter, urgent)
	return err
}

// deliverTextVerdict is deliverText that also returns the TUI's verdict word
// (tui.DeliveryDelivered and the rest; "" when the request failed before
// one), for a caller that acts on the outcome after the report: initech
// compact watches only after delivered (ini-sf5.1).
func deliverTextVerdict(w io.Writer, target, host, text string, enter, urgent bool) (string, error) {
	return deliverTextVia(w, ipcCall, target, host, text, enter, urgent, "")
}

// deliverTextVia is deliverTextVerdict over call, sent as from ("" lets the
// socket call stamp the sender from INITECH_AGENT, as the CLI does): the app
// service sends as the operator to one rig's socket through it, with the
// command's own lines.
func deliverTextVia(w io.Writer, call ipcCaller, target, host, text string, enter, urgent bool, from string) (string, error) {
	return deliverRequestVia(w, call, tui.IPCRequest{
		Action: "send",
		Target: target,
		Host:   host,
		Text:   text,
		Enter:  enter,
		Urgent: urgent,
		From:   from,
	})
}

func deliverRequestVia(w io.Writer, call ipcCaller, req tui.IPCRequest) (string, error) {
	resp, err := call(req)
	if err != nil {
		return "", err
	}
	// A message the send path cleaned says so on every line (ini-47vy).
	removed := tui.ControlsRemovedNote(resp.Removed)
	if !resp.OK {
		if strings.Contains(resp.Error, "only control characters") {
			removed = "" // the refusal names the count itself
		}
		return resp.Delivery, fmt.Errorf("%s%s", resp.Error, removed)
	}

	name := req.Target
	if req.Host != "" {
		name = req.Host + ":" + req.Target
	}
	switch {
	// Deferred first: a remote agent's deferral reads as a local one's
	// (ini-ei8l), never as delivered. An older TUI's deferral carries no
	// verdict and is still a deferral.
	case resp.Delivery == tui.DeliveryDeferred, resp.Delivery == "" && strings.Contains(resp.Data, "deferred"):
		// The words are matched without the receipt every hold ends with,
		// and the receipt is printed on every deferred line (ini-yjcy).
		words, receipt := tui.SplitReceipt(resp.Data)
		end := ""
		if receipt != "" {
			end = " (receipt " + receipt + ")"
		}
		if words == tui.StuckInputDeferral || words == tui.CeilingDeferral {
			fmt.Fprintf(w, "deferred to %s — %s%s%s\n", name, words, end, removed)
			break
		}
		fmt.Fprintf(w, "deferred to %s — target has a modal open; will deliver when it closes%s%s\n", name, end, removed)
	case resp.Delivery == tui.DeliverySteered:
		fmt.Fprintf(w, "steered into %s's running task%s\n", name, removed)
	case resp.Delivery == tui.DeliveryHeld || resp.Delivery == tui.DeliveryQueued:
		// The agent is in do-not-disturb (ini-x432): the line is the TUI's.
		line := resp.Data
		if line == "" {
			line = "held: " + name + " is in do-not-disturb"
		}
		fmt.Fprintln(w, line+removed)
	case resp.Delivery == tui.DeliveryDelivered && strings.HasPrefix(resp.Data, tui.LeftInBoxPrefix):
		// Delivered, and the box holds other text (ini-b5w): said, not hidden.
		fmt.Fprintf(w, "delivered to %s; %s%s\n", name, resp.Data, removed)
	case resp.Delivery == tui.DeliveryDelivered:
		fmt.Fprintf(w, "delivered to %s%s\n", name, removed)
	case resp.Delivery == tui.DeliveryUnchecked:
		fmt.Fprintf(w, "sent to %s, unconfirmed: %s%s\n", name, resp.Data, removed)
	case resp.Delivery == tui.DeliveryUnconfirmed:
		if words, id := tui.SplitReceipt(resp.Data); id != "" {
			return resp.Delivery, &unconfirmedSendError{
				line:   fmt.Sprintf("%s: not confirmed; peek %s; receipt %s%s", words, name, id, removed),
				reason: resp.Data,
			}
		}
		return resp.Delivery, unconfirmedSend(name, resp.Data+removed)
	case resp.Delivery == "":
		// An OK with no verdict is a TUI that answers before its verdict.
		return resp.Delivery, unconfirmedSend(name, olderTUIVerdictReason)
	default:
		return resp.Delivery, unconfirmedSend(name, "unknown delivery verdict "+strconv.Quote(resp.Delivery))
	}
	return resp.Delivery, nil
}

// resolveSendBody returns the message body for a send invocation. Positional
// args after the target are joined with spaces (existing behavior). With
// --stdin or -f the body is read verbatim from stdin or a file instead —
// byte-identical, no trimming — because the caller's shell performs command
// substitution on backticks in double-quoted arguments before initech sees
// argv (ini-da7f / GitHub #26), and content already mangled by the shell
// cannot be recovered here.
func resolveSendBody(cmd *cobra.Command, args []string) (string, error) {
	fromStdin := sendStdin || sendFile == "-"
	fromFile := sendFile != "" && sendFile != "-"

	if sendStdin && sendFile != "" {
		return "", fmt.Errorf("cannot use both --stdin and --file")
	}
	if !fromStdin && !fromFile {
		if len(args) < 2 {
			return "", fmt.Errorf("message text required (or read the body from --stdin / -f <file>)")
		}
		return strings.Join(args[1:], " "), nil
	}

	if len(args) > 1 {
		return "", fmt.Errorf("unexpected message arguments %q: the body comes from %s", strings.Join(args[1:], " "), bodySourceName(fromStdin))
	}

	var body []byte
	var err error
	if fromStdin {
		body, err = io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return "", fmt.Errorf("read stdin: %w", err)
		}
	} else {
		body, err = os.ReadFile(sendFile)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", sendFile, err)
		}
	}
	if len(body) == 0 {
		return "", fmt.Errorf("message body from %s is empty", bodySourceName(fromStdin))
	}
	return string(body), nil
}

// bodySourceName names the active body source for error messages.
func bodySourceName(fromStdin bool) string {
	if fromStdin {
		return "stdin"
	}
	return "file"
}

// ipcCall sends a request to the TUI's IPC socket and returns the response.
// Resolution order: (1) INITECH_SOCKET env var, (2) discoverSocket() fallback
// which locates the socket from the project's initech.yaml. Delegates to
// resolveSocket(), the single resolution path shared by every command
// (ini-raup).
func ipcCall(req tui.IPCRequest) (*tui.IPCResponse, error) {
	sockPath, _, err := resolveSocket()
	if err != nil {
		return nil, err
	}
	return ipcCallSocket(sockPath, req)
}

// resolveSocket determines which socket to dial, honoring INITECH_SOCKET as
// authoritative ahead of any config-based discovery (ini-raup). Before this,
// only ipcCall (used by send/peek/bead/etc.) checked the env var first;
// status/add/down/start/stop/restart/remove/peers/add-agent/delete-agent
// called discoverSocket() directly and silently ignored it, so a fixture
// that set INITECH_SOCKET to isolate a test could still have its dial (and
// discoverSocket's stale-socket deletion) escape to whatever real project
// cwd's upward walk found — which is exactly how a go test run once reached
// the operator's live fleet and deleted a real socket file.
//
// When INITECH_SOCKET is set, discoverSocket() (and therefore its internal
// config.Discover walk, dial probe, and stale-delete) is never invoked at
// all — the env var is returned as-is. The project return value is
// best-effort DISPLAY metadata only, resolved independently via
// discoverProjectBestEffort: it is nil whenever no initech.yaml is
// discoverable from cwd (expected for an isolated test fixture), and even
// when found, it is NEVER used to derive sockPath here — only
// discoverSocket()'s own resolution does that, and only when INITECH_SOCKET
// is unset. This deliberately decouples the two: the low-risk metadata walk
// (a display string) is not required to satisfy the AC that a test cannot
// reach real infrastructure, since it can never influence which socket gets
// dialed or deleted.
func resolveSocket() (sockPath string, proj *config.Project, err error) {
	if sockPath = os.Getenv("INITECH_SOCKET"); sockPath != "" {
		return sockPath, discoverProjectBestEffort(), nil
	}
	return discoverSocket()
}

// discoverProjectBestEffort looks up the project config from cwd purely for
// display metadata (project name, root), independent of socket resolution.
// Returns nil if none is found or it fails to load — callers must tolerate
// an absent project (ini-raup).
func discoverProjectBestEffort() *config.Project {
	wd, err := os.Getwd()
	if err != nil {
		return nil
	}
	cfgPath, err := config.Discover(wd)
	if err != nil {
		return nil
	}
	p, err := config.Load(cfgPath)
	if err != nil {
		return nil
	}
	return p
}

// ipcCallTimeout bounds how long ipcCallSocket waits on the connection
// (write + read-response) before giving up, so a stalled or SIGSTOPped TUI
// cannot hang the CLI forever (ini-ousx). The server's own read deadline
// (internal/tui/ipc.go, 5s) only bounds it reading the incoming request
// line, not producing the response, so this needs a bit more margin, not
// less. 10s matches the client-side round-trip timeout convention already
// established for a comparable persistent request/response channel
// (ControlMux.Request, internal/tui/control_mux.go). A package-level var,
// not a const, so tests can shrink it instead of waiting out the real value.
var ipcCallTimeout = 10 * time.Second

// sendActionTimeout is the deadline used specifically for the "send" action
// (ini-ousx qa7). handleIPCSend waits for a suspended target to start before
// it answers, and the client has no way to know in advance whether a given
// send will hit that path, so every send must budget for the worst case.
// Enumerated every other delivery-effect action's server-side handler
// (internal/tui/ipc.go, ipc_lifecycle.go): none has a comparable long
// synchronous wait, so this deadline applies ONLY to "send" (which "clear"
// also uses, since it sends literal "/clear" via the same action) -- every
// other action keeps the shorter ipcCallTimeout, preserving fast-stall
// detection where no legitimate long wait exists.
//
// Justified maximum, not a convention: the longest reply is a send that
// wakes a suspended agent, which waits up to resumeTimeout (internal/tui/
// resource.go) = 30s for the agent to start, plus ~3s margin for NewPane
// (fork/exec) and runOnMain pane replacement (safety margin, not a measured
// figure): 33s. The mail queued ahead is typed after the reply, on its own
// goroutine (ini-pt3j), so no term grows with the queue (up to 500 held
// messages, which at queueDrainInterval apart would take minutes). A send to
// a running agent is bounded by the startup gate or the typing hold (15s
// each by default) plus one typed message (~3s). Rounded up to 45s, and
// pinned by TestSendActionTimeout_StaysFortyFiveSeconds.
var sendActionTimeout = 45 * time.Second

// sendReadyActionTimeout is the deadline for "send_ready" (ini-i35w). Its
// handler waits up to tui.StartupSettleBound for a booting agent to settle,
// so the client must outwait that, or it times out first and the caller
// cannot tell "still starting" from "no answer" (qa2's FAIL: a 10s client
// against a 15s server). Margin covers runOnMain and the response write.
var sendReadyActionTimeout = tui.StartupSettleBound + 10*time.Second

// errIPCTimeout marks an IPC call whose response never arrived in time, so a
// caller can tell "the TUI did not answer" from "there is no TUI".
var errIPCTimeout = errors.New("timed out waiting for TUI response")

// sendDeadline is the send budget given the target project's typing-hold
// cap: a message held for the operator's typing waits up to the cap and is
// then delivered, so the sender must outwait both. The resume-aware 45 s was
// sized for a cap of config.TypingHoldBudgetBaseS, and the resume path never
// holds, so a cap above that extends the budget, by the difference.
func sendDeadline(holdMaxS int) time.Duration {
	extra := time.Duration(holdMaxS-config.TypingHoldBudgetBaseS) * time.Second
	return sendActionTimeout + max(0, extra)
}

// typingHoldMaxBestEffort reads typing_hold_max_s from the project found
// from cwd, or the default when there is none.
// A variable so a test can pin the cap.
var typingHoldMaxBestEffort = func() int {
	if p := discoverProjectBestEffort(); p != nil {
		_, m, _ := p.TypingHold()
		return m
	}
	return config.DefaultTypingHoldMaxS
}

// ipcDeadlineFor is how long a call waits for its response, by action.
func ipcDeadlineFor(action string) time.Duration {
	switch action {
	case "send", "send_after":
		return sendDeadline(typingHoldMaxBestEffort())
	case "send_ready":
		return sendReadyActionTimeout
	}
	return ipcCallTimeout
}

// ipcCallSocket sends a request to the TUI's IPC endpoint at the given path.
// Uses tui.DialIPC which handles Unix sockets on POSIX and TCP via .port file
// on Windows.
// sendFrom is who a send is from, stamped on every send this CLI makes
// (ini-x432): the agent named by INITECH_AGENT inside a pane, or "outside a
// pane" (tui.OutsideSender) in a plain shell, where a person at a terminal
// and a script look the same, so do-not-disturb holds it (ini-slqv). The
// companion stamps the operator itself. It is the sender's word, not a
// proof: do-not-disturb is a courtesy that trusts it.
func sendFrom() string {
	if a := os.Getenv("INITECH_AGENT"); a != "" {
		return a
	}
	return tui.OutsideSender
}

// stampSender names the sender on a send or a keystroke that does not
// already name one.
func stampSender(req tui.IPCRequest) tui.IPCRequest {
	if (req.Action == "send" || req.Action == "send_after" || req.Action == "withdraw" || req.Action == "keystroke") && req.From == "" {
		req.From = sendFrom()
		if req.Action == "keystroke" && req.From == tui.OperatorSender {
			req.From = tui.OutsideSender // An environment variable cannot make this the app.
		}
	}
	return req
}

func ipcCallSocket(sockPath string, req tui.IPCRequest) (*tui.IPCResponse, error) {
	// Refuse BEFORE dialing (ini-grg3): a dev build must never deliver
	// against a live session, even silently discovered via an inherited
	// INITECH_SOCKET. Checked ahead of the dial so a refusal never puts a
	// single byte on the wire.
	req = stampSender(req)
	if deliveryEffectActions[req.Action] && isDevBuild() && !allowDevDelivery {
		return nil, fmt.Errorf(
			"refusing %q: this is a dev build (version %q is not a plain release number), "+
				"and %q is a delivery-effect command against a live session at %s. "+
				"A dev build silently delivering into another agent's live pane is exactly "+
				"what caused ini-grg3. If you really mean to run this against that session, "+
				"pass --allow-dev-delivery.",
			req.Action, Version, req.Action, sockPath)
	}

	conn, err := tui.DialIPC(sockPath)
	if err != nil {
		return nil, fmt.Errorf("connect to TUI: %w", err)
	}
	defer conn.Close()

	// Bound both the write and the read-response wait: a stalled TUI could
	// block either side (a full socket recv buffer blocks Write; a wedged
	// event loop that never responds blocks Scan). Without this, a
	// SIGSTOPped or wedged TUI hangs the CLI forever (ini-ousx) — the
	// server already protects itself this way (ipc.go's 5s read deadline)
	// but the client never did.
	//
	// "send" gets the longer, resume-aware budget (ini-ousx qa7): the client
	// can't know in advance whether this send will hit a suspended pane and
	// block server-side on resumePane for up to resumeTimeout. Every other
	// action keeps the short ipcCallTimeout, since none has a comparable
	// legitimate long wait (enumerated on the bead) -- except send_ready,
	// which waits on a booting agent's settle by design (ini-i35w).
	deadline := ipcDeadlineFor(req.Action)
	conn.SetDeadline(time.Now().Add(deadline))

	data, _ := json.Marshal(req)
	conn.Write(data)
	conn.Write([]byte("\n"))

	scanner := tui.NewIPCScanner(conn)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return nil, fmt.Errorf("%w after %s — the session may be stalled or unresponsive", errIPCTimeout, deadline)
			}
			return nil, fmt.Errorf("read response: %w", err)
		}
		return nil, fmt.Errorf("no response from TUI")
	}

	var resp tui.IPCResponse
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		return nil, fmt.Errorf("invalid response: %w", err)
	}
	return &resp, nil
}

// discoverSocketDial is overridable for tests to supply controlled dial
// error values, since reproducing exotic OS-level conditions (a full accept
// backlog, a SIGSTOPped process) deterministically isn't practical (ini-0fvf).
var discoverSocketDial = tui.DialIPC

// discoverSocket finds the IPC socket path for the current project.
// Returns the socket path and project config, or an error.
func discoverSocket() (string, *config.Project, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", nil, fmt.Errorf("get working directory: %w", err)
	}
	cfgPath, err := config.Discover(wd)
	if err != nil {
		return "", nil, fmt.Errorf("no initech.yaml found. Run 'initech init' first")
	}
	p, err := config.Load(cfgPath)
	if err != nil {
		return "", nil, fmt.Errorf("load config: %w", err)
	}
	sockPath := tui.SocketPath(p.Root, p.Name)
	// Probe the endpoint with a dial instead of stat. A stale socket file
	// (from a crashed TUI) passes stat but fails to connect.
	conn, dialErr := discoverSocketDial(sockPath)
	if dialErr != nil {
		if !isStaleSocketError(dialErr) {
			// A live TUI with a momentarily full/busy accept queue also
			// fails to dial. Deleting the socket over that ambiguous signal
			// orphans a LIVE session until manual restart (ini-0fvf) — worse
			// than the stale-socket annoyance this cleanup was meant to fix.
			return "", nil, fmt.Errorf("session '%s' appears busy or unresponsive (%w); the socket was left in place in case it recovers", p.Name, dialErr)
		}
		// Clean up the stale socket/port file so the next 'initech' can
		// start without manual deletion (ini-db1).
		os.Remove(sockPath)
		return "", nil, fmt.Errorf("session '%s' is not running (stale socket removed). Use 'initech' to start", p.Name)
	}
	conn.Close()
	return sockPath, p, nil
}

// isStaleSocketError reports whether err indicates NO listener is present at
// all — the only case where deleting the socket file is safe (ini-0fvf).
// Checks Timeout() first: a definite timeout always means "maybe still
// busy," regardless of what it might also match underneath. ECONNREFUSED is
// the classic Linux dead-listener shape (also how Go's Windows syscall
// package reports WSAECONNREFUSED, via an aliased Errno meant for exactly
// this kind of portable errors.Is check — verified in syscall/
// zerrors_windows.go, not assumed). ENOENT is what this platform's own
// net.DialTimeout actually returns for a dead listener on Unix (verified
// empirically), and is also Windows' ERROR_FILE_NOT_FOUND — ini-fxeu found
// that Windows distinguishes a missing FINAL path component (ENOENT) from a
// missing INTERMEDIATE one: a socket path whose containing .initech
// directory doesn't exist at all fails with ERROR_PATH_NOT_FOUND ("The
// system cannot find the path specified" — the literal text from the CI
// failure that traced this), which Go aliases to ENOTDIR on Windows.
// EINVAL is what this platform returns for a unix socket path exceeding the
// sun_path length limit (~104 bytes on macOS) — a path that long could
// never have been bound by any listener in the first place, so it is just
// as unambiguously "no listener" as the others, not a "maybe busy" signal
// (also verified empirically). A missing directory is at least as strong
// evidence of "no session running" as a missing file, so ENOTDIR belongs
// with the same unambiguous group. Anything else defaults to "not stale" —
// leaving a genuinely dead socket around a little longer (the original
// ini-db1 annoyance) is a far smaller cost than orphaning a live-but-busy
// session.
func isStaleSocketError(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return false
	}
	return errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ENOENT) ||
		errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.ENOTDIR)
}
