package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/lifecycle"
	"github.com/nmelo/initech/internal/roles"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var deliverCmd = &cobra.Command{
	Use:   "deliver <bead-id>",
	Short: "Advance a bead, update its ribbon and report the hand-off",
	Long: `Atomic completion: combines bd update, bd comment, initech bead --clear,
and initech send in one command. Counterpart to initech assign.

  initech deliver ini-abc                              # eng: mark ready_for_qa, report to the lead or super
  initech deliver ini-abc -m "DONE: <body>"            # eng: success + DONE comment on bead
  initech deliver ini-abc --fail --reason "tests fail"  # eng: walk back a step, report failure
  initech deliver ini-abc --verdict PASS                # qa: report PASS verdict
  initech deliver ini-abc --verdict FAIL --reason X     # qa: report FAIL verdict
  initech deliver ini-abc --to qa1                      # always report only to qa1
  initech deliver ini-abc --as qa2 --verdict PASS       # override INITECH_AGENT (rare)

Without --to, a hand-off or PASS goes to the calling pane's direct lead
(leads in initech.yaml). A failure goes to super. With no verified pane or
no lead, the recipient is super. If the lead is unavailable, super gets one
report explaining why. A held report stays with the lead. An unconfirmed
lead send exits 2 without a second copy. If super or an explicit recipient
cannot be reached, deliver exits 1 and prints the manual send command.
The bead stays moved in each case.

The notification template is selected from the caller's role family:
  eng*       -> "ready for QA" / "FAILED" (current behavior)
  qa*        -> "PASS:" / "FAIL:" — --verdict PASS|FAIL is required
  others     -> "delivered:" / "delivery failed:"
Unknown roles error rather than silently using the engineer template.

--message / -m semantics:
  - On the SUCCESS path, the body is written verbatim as a bd comment AND
    appended to the chat report. Empty -m skips the comment-add. The body
    is user-controlled, so verdict/role prefixes (e.g. "PASS: ", "DONE: ")
    are the caller's responsibility.
  - On the --fail path, the body is appended to the chat report only; the
    bead's audit-trail comment is "FAILED: <reason>" from --reason, not
    -m. This avoids a double comment on a single failure event.
  - If a caller already ran bd comments add manually before deliver, an
    -m on the same call will produce a duplicate comment; engineers are
    expected to pick one path.

The status and the assignee are ONE write, chosen by the lifecycle
transition table (internal/lifecycle), never by this command:
  implementer handoff      -> ready_for_qa, assignee CLEARED
  --verdict PASS (qa)      -> qa_passed, assignee kept
  --verdict FAIL (qa)      -> in_progress, assignee set to the bead's implementer
  anything else            -> one step along the lifecycle chain, assignee kept

The chain is open, in_progress, then bd's status.custom up to and including
qa_passed; it ends there, and deliver never closes a bead (super does, with
bd close). A bead in a side state is refused before any write, with no
report, exit 1: blocked, deferred, waiting_on_nelson, or any status.custom
entry after qa_passed. Move it back to open or in_progress with bd update
first.

Fail-fast ordering: input validation first (rejects bad flag combos before
any side effects), bd operations second (durable state), ribbon update
third (cosmetic), report last (notifications). A partial failure
leaves the bead in the correct status even if notifications fail.

The status write is compare-and-set: if the bead's status changed between
when this call read it and when it writes (e.g. a concurrent deliver on the
same bead), the write is refused with a clear error rather than silently
advancing from whatever the other call left behind. Re-run deliver to act
on the bead's current state.

Requires bd and a running initech TUI.`,
	Args: cobra.ExactArgs(1),
	RunE: runDeliver,
}

var (
	deliverFail    bool
	deliverPass    bool
	deliverReason  string
	deliverTo      string
	deliverMessage string
	deliverVerdict string
	deliverAs      string
	deliverReport  bool
)

func init() {
	deliverCmd.Flags().BoolVar(&deliverPass, "pass", false, "Mark ready_for_qa (default behavior)")
	deliverCmd.Flags().BoolVar(&deliverFail, "fail", false, "Report failure: walk the bead back one lifecycle step (a QA FAIL returns it to its implementer)")
	deliverCmd.Flags().StringVar(&deliverReason, "reason", "", "Failure reason (used with --fail or --verdict FAIL)")
	deliverCmd.Flags().StringVar(&deliverTo, "to", "", "Always report only to this agent. Otherwise report to the calling pane's lead, or super for failures or when no lead is available")
	deliverCmd.Flags().StringVarP(&deliverMessage, "message", "m", "", "Custom note appended to the chat report; on success, also written as a bd comment on the bead")
	deliverCmd.Flags().BoolVar(&deliverReport, "report", false, "Report this step even when the same agent acts next (by default only hand-offs, verdicts and failures report)")
	deliverCmd.Flags().StringVar(&deliverVerdict, "verdict", "", "QA verdict: PASS or FAIL (required for qa* roles)")
	deliverCmd.Flags().StringVar(&deliverAs, "as", "", "Override caller role (default: INITECH_AGENT env var)")
	rootCmd.AddCommand(deliverCmd)
}

func runDeliver(cmd *cobra.Command, args []string) error {
	beadID := args[0]

	// Pre-validate flags before any side effects (bd writes, IPC, network).
	// All caller errors must surface here so downstream paths can trust the inputs.
	agent, family, verdict, isFail, err := validateDeliverFlags()
	if err != nil {
		return err
	}

	// Parse host:agent for the --to recipient.
	explicit := cmd.Flags().Changed("to")
	destination := "super"
	if explicit {
		destination = deliverTo
	}
	recipient := destination
	var recipientHost string
	if idx := strings.Index(recipient, ":"); idx >= 0 {
		recipientHost = recipient[:idx]
		recipient = recipient[idx+1:]
	}
	if strings.TrimSpace(recipient) == "" {
		return fmt.Errorf("--to %q names no agent", deliverTo)
	}

	// Step 1: Read bead info (fail fast if bead not found).
	title, assignee, status, err := bdShowBeadFn(beadID)
	if err != nil {
		return err
	}

	// Step 1b: Verify caller is assignee. A mismatch fails loudly rather
	// than warning and continuing (ini-j2lb): a bead delivered by whoever
	// never claimed it is exactly the false-success shape that bug closed
	// — the call must not reach a status write, and therefore must never
	// reach the success line below, on a mismatch. Chose fail-loudly over
	// silently reassigning to the caller: the fix is an action the caller
	// takes (claim it), not something deliver should paper over, and
	// auto-reassigning would blur who actually did the work.
	// Step 1a: a bead in a side state is not a step and is never walked
	// (ini-q2k): blocked, deferred, or a status after qa_passed such as
	// waiting_on_nelson. Refused before any write, any report and the
	// caller check, whose "claim it" would be the wrong advice here.
	lc, err := lifecycle.LoadLifecycle()
	if err != nil {
		return fmt.Errorf("cannot determine bead lifecycle: %w (configure bd's status.custom or check that bd is reachable)", err)
	}
	if lc.IsSide(status) {
		return sideStateRefusal(beadID, status)
	}
	if lc.NoQAPassed {
		fmt.Fprintln(cmd.ErrOrStderr(), "deliver: bd status.custom has no qa_passed; the chain runs to closed as configured")
	}

	if agent != "" && assignee != "" && agent != assignee {
		return fmt.Errorf("bead %s is assigned to %s, you are %s — claim it first with 'bd update %s --assignee %s', then re-run deliver", beadID, assignee, agent, beadID, agent)
	}

	// Step 2: Lifecycle walk (ini-6e54). bd's status.custom drives the chain
	// middle; deliver advances one step on success, walks back one step on
	// failure. Role/family does NOT gate the status write — anyone delivering
	// on a bead moves it. (Role/family still drives the notification template
	// selection downstream — that's eng2's ini-dgt.2 work and stays intact.)
	//
	// Terminal-state semantics:
	//   - At terminal (last in chain), success no-ops with a warning and
	//     returns. No report fires; the bead is already done.
	//   - At initial (first in chain), --fail no-ops with a warning and
	//     returns. The bead can't regress further.
	//
	// On --fail (non-initial state): the FAILED audit comment AND the
	// walk-back state write are both performed (ini-6e54 Q2). The comment
	// is the reason; the walk-back is the action.
	chain := lc.Chain

	// THE TABLE DECIDES, not this function (ini-1fb9). What to write for
	// (family, current state, verdict) — including what happens to the
	// assignee — comes from lifecycle.Deliver; nothing here picks a status.
	// The previous code did the opposite: it walked the chain and ignored
	// family entirely, which is why a QA FAIL wrote the implementer's
	// handoff state (GitHub #33) and why nothing ever cleared the assignee
	// (#32).
	verdictFor := lifecycle.VerdictNone
	switch {
	case isFail:
		verdictFor = lifecycle.VerdictFail
	case verdict == "PASS":
		verdictFor = lifecycle.VerdictPass
	}
	tr, canMove := lifecycle.Deliver(family, status, verdictFor, chain)
	if !canMove {
		if isFail {
			fmt.Fprintf(cmd.ErrOrStderr(), "deliver --fail no-op for %s: nothing to write from state %q for role %s\n", beadID, status, agentOrUnknown(agent))
		} else {
			fmt.Fprintf(cmd.ErrOrStderr(), "deliver no-op for %s: nothing to write from state %q for role %s\n", beadID, status, agentOrUnknown(agent))
		}
		return nil
	}
	// target is the resulting status once the write below succeeds; it's
	// named in the final success line (ini-j2lb AC: report the actual
	// transition, not a generic "delivered").
	target := tr.Status

	write := beadWrite{Status: target}
	switch tr.Assignee {
	case lifecycle.AssigneeClear:
		write.SetAssignee = true
		write.Assignee = ""
	case lifecycle.AssigneeImplementer:
		// Hand the bead back to whoever built it. With no recorded
		// implementer the assignee is CLEARED and the caller told why —
		// never silently left with the reviewer, which is the half of #33
		// that blocked the implementer's re-claim.
		impl, err := bdBeadImplementerFn(beadID)
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not read %s's implementer (%s); leaving it unassigned\n", beadID, err)
		}
		write.SetAssignee = true
		write.Assignee = impl
		if impl == "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "note: %s records no implementer, so it goes back unassigned — dispatch it with 'initech assign <agent> %s'\n", beadID, beadID)
		}
	}
	if tr.RecordImplementer && agent != "" {
		write.Implementer = agent
	}

	if isFail {
		// Record the reason before the state write, so the audit captures
		// the intent even if the write fails afterwards.
		reason := deliverReason
		if reason == "" {
			reason = "no reason provided"
		}
		if err := bdCommentAddFn(beadID, agent, "FAILED: "+reason); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: bd comment failed: %s\n", err)
		}
	}
	if err := compareAndSetBeadWrite(beadID, status, write); err != nil {
		return err
	}

	// Step 2.5: On the success path, if -m was provided, write the body as
	// a bd comment so the bead's audit trail records what was delivered
	// (ini-lwd: deliver previously only put the body in the chat report,
	// leaving 'ready_for_qa' beads with no DONE comment unless the engineer
	// ran 'bd comments add' manually beforehand). Body is user-controlled —
	// callers add their own "DONE: " / "PASS: " prefixes. Empty -m skips
	// the call. Failure-path comment ("FAILED: <reason>") is unchanged
	// above; -m on --fail stays chat-only to avoid a double comment.
	if !isFail && deliverMessage != "" {
		if err := bdCommentAddFn(beadID, agent, deliverMessage); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: bd comment failed: %s\n", err)
		}
	}

	// Step 3: Move the ribbons with the bd write (cosmetic, warn on failure;
	// the outcome is named on the summary line, ini-jvrs).
	ribbonOutcome := deliverRibbons(cmd.ErrOrStderr(), agent, beadID, title, assignee, write)

	// Step 3.5: Pick the per-family notification template. Both downstream
	// paths (report, IPC) read from this single struct so they cannot drift
	// out of sync.
	displayTitle := truncateTitle(title, 80)
	tpl := selectTemplate(family, isFail, verdict, deliverReason, displayTitle, agent)

	// Step 4: Only an explicit --to forces a recipient. A configured
	// lead changes the destination of a due report, never when it is due.
	send := deliverReportFor(tr, isFail, verdict, deliverReport || explicit)
	report := fmt.Sprintf("[from %s] %s: %s", agentOrUnknown(agent), beadID, tpl.ReportText)
	if deliverMessage != "" {
		report += ". " + deliverMessage
	}

	event := tpl.IPCSummary
	reportedTo := "(no report: same agent continues; --to or --report sends one)"
	var reportErr error
	if send {
		req := tui.IPCRequest{Action: "send", Target: recipient, Host: recipientHost, Text: report, Enter: true}
		resp, fallback, err := sendDeliveryReport(ipcCall, &req, !explicit && !isFail)
		switch {
		case err != nil:
			reportedTo = "report NOT sent to " + destination + ": " + err.Error()
			event += " (hand-off report NOT delivered to " + destination + ")"
			reportErr = fmt.Errorf("bead moved to %s, but the hand-off to %s was not delivered: %s\nRun: initech send %s %s to notify manually",
				target, destination, err, destination, shellSingleQuote(req.Text))
		case req.LeadReport && resp.Delivery == tui.DeliveryUnconfirmed:
			reportedTo = "report to " + req.Target + " unconfirmed"
			event += " (" + reportedTo + ")"
			reportErr = unconfirmedSend(req.Target, resp.Data)
		default:
			reportedTo = destination
			if fallback != "" {
				reportedTo = "reported to super: " + fallback
			} else if req.LeadReport {
				reportedTo = "reported to " + req.Target
			}
			if resp.Delivery == tui.DeliveryHeld || resp.Delivery == tui.DeliveryDeferred || resp.Delivery == tui.DeliveryQueued {
				fmt.Fprintln(cmd.ErrOrStderr(), resp.Data)
			}
		}
	}

	// Step 5: The bead moved exactly once, even when its report failed.
	emitIPCEvent(agentOrUnknown(agent), beadID, "bead_delivered", event)
	fmt.Fprintf(cmd.ErrOrStderr(), "delivered %s: %s -> %s [%s, assignee %s] (%s) -> %s; %s\n",
		beadID, status, target, tr.Why, tr.Assignee, tpl.SummarySuffix, reportedTo, ribbonOutcome)
	return reportErr
}

// sendDeliveryReport leaves req naming the final attempt, including the
// explanation needed for manual recovery. The read-only query lets an old
// window answer "unknown action" before anything has been sent.
func sendDeliveryReport(call ipcCaller, req *tui.IPCRequest, useLead bool) (*tui.IPCResponse, string, error) {
	send := func() (*tui.IPCResponse, error) {
		resp, err := call(*req)
		if err == nil && !resp.OK {
			if resp.Error == "" {
				return nil, errors.New("report refused")
			}
			return nil, errors.New(resp.Error)
		}
		return resp, err
	}

	var fallback string
	if useLead {
		lookup, err := call(withPaneKey(tui.IPCRequest{Action: "deliver_lead"}))
		switch {
		case err != nil:
			fallback = "lead lookup failed: " + err.Error()
		case !lookup.OK && !strings.HasPrefix(lookup.Error, "unknown action"):
			fallback = "lead lookup failed: " + lookup.Error
		case lookup.OK && lookup.Data != "" && lookup.Data != "super":
			req.Target, req.LeadReport = lookup.Data, true
			resp, err := send()
			if err == nil {
				// This includes held and unconfirmed sends. The lead can
				// still receive them, so a second copy would be unsafe.
				return resp, "", nil
			}
			fallback = strings.TrimPrefix(err.Error(), "not delivered to "+req.Target+": ")
			if !strings.HasPrefix(fallback, req.Target+" is ") {
				fallback = req.Target + ": " + fallback
			}
			req.Target, req.LeadReport = "super", false
		}
	}
	if fallback != "" {
		fallback = strings.Join(strings.Fields(fallback), " ")
		// Keep spaces in the caller's note, even inside a command or quote.
		oneLine := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")
		req.Text = oneLine.Replace(req.Text) + " (" + fallback + ")"
	}
	resp, err := send()
	return resp, fallback, err
}

// shellSingleQuote quotes s for a POSIX shell, so a printed command can be
// pasted as it is: the whole text in single quotes, each embedded quote as '\”.
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// deliverReportFor decides whether a delivered step reports (ini-r5ne): when
// someone else acts next, a hand-off (the table moves the assignee), a QA
// verdict or any --fail. A same-agent lifecycle walk step (assignee kept) is
// silent unless forced (--report, or an explicit --to). Deliver never closes
// a bead, so there is no closing report (ini-q2k): super closes with bd close.
func deliverReportFor(tr lifecycle.Transition, isFail bool, verdict string, forced bool) bool {
	return forced || isFail || verdict != "" || tr.Assignee != lifecycle.AssigneeKeep
}

// sideStateRefusal is deliver's answer for a bead in a side state: its state,
// the first line of its newest comment (what it waits on), and what to do.
func sideStateRefusal(beadID, status string) error {
	why := ""
	if line, err := bdLatestCommentFn(beadID); err == nil && line != "" {
		why = " (" + line + ")"
	}
	if status == "waiting_on_nelson" {
		return fmt.Errorf("not delivered: %s waits on Nelson%s; super moves it when he answers", beadID, why)
	}
	return fmt.Errorf("not delivered: %s is %s%s; move it back to open or in_progress first", beadID, status, why)
}

// bdShowBeadFn is the default implementation of bdShowBead. Tests override this.
var bdShowBeadFn = bdShowBeadImpl

// bdShowBead reads bead info and returns title, assignee, and current status.
// Status is needed by the outer no-op guard in runDeliver; missing status
// (empty string) is treated as "not terminal" and proceeds normally.
func bdShowBeadImpl(beadID string) (title, assignee, status string, err error) {
	out, err := exec.Command("bd", "show", beadID, "--json").CombinedOutput()
	if err != nil {
		return "", "", "", fmt.Errorf("bead %s not found: %s", beadID, strings.TrimSpace(string(out)))
	}
	var beads []struct {
		Title    string `json:"title"`
		Assignee string `json:"assignee"`
		Status   string `json:"status"`
	}
	if err := json.Unmarshal(out, &beads); err != nil {
		return "", "", "", fmt.Errorf("parse bd output: %w", err)
	}
	if len(beads) == 0 {
		return beadID, "", "", nil
	}
	t := beads[0].Title
	if t == "" {
		t = beadID
	}
	return t, beads[0].Assignee, beads[0].Status, nil
}

// beadWrite is ONE bd update: the status the transition asked for, plus the
// assignee and implementer fields it asked to change. They travel together
// because they are one decision (ini-1fb9): GitHub #32 shipped because the
// status write and the assignee write lived in different places and one of
// them lived nowhere. Applied inside the deliver lock so a concurrent
// delivery cannot interleave between the two fields.
type beadWrite struct {
	Status string
	// SetAssignee writes Assignee; an empty Assignee clears it.
	SetAssignee bool
	Assignee    string
	// Implementer, when non-empty, records who built the bead so a later QA
	// FAIL can hand it back to them.
	Implementer string
}

// bdUpdateBeadFn is the default implementation. Tests override this.
var bdUpdateBeadFn = bdUpdateBeadImpl

// bdUpdateBeadImpl runs one bd update carrying every field the transition
// asked for.
func bdUpdateBeadImpl(beadID string, w beadWrite) error {
	args := []string{"update", beadID, "--status", w.Status}
	if w.SetAssignee {
		args = append(args, "--assignee", w.Assignee)
	}
	if w.Implementer != "" {
		args = append(args, "--set-metadata", implementerKey+"="+w.Implementer)
	}
	out, err := exec.Command("bd", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("bd update failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// implementerKey is the bd metadata key recording which agent built a bead.
// Written at the two moments that know it — the implementer dispatch and the
// implementer handoff — and read back when a QA FAIL has to hand the bead
// back (ini-1fb9). bd metadata round-trips through `bd show --json` and
// survives later status and assignee writes (measured, bd 1.0.5).
const implementerKey = "initech_implementer"

// bdBeadImplementerFn is the default implementation. Tests override this.
var bdBeadImplementerFn = bdBeadImplementerImpl

// bdBeadImplementerImpl reads the recorded implementer, or "" when the bead
// has none — a bead whose handoff predates this recording, which the caller
// must report rather than paper over.
func bdBeadImplementerImpl(beadID string) (string, error) {
	out, err := exec.Command("bd", "show", beadID, "--json").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("bead %s not found: %s", beadID, strings.TrimSpace(string(out)))
	}
	var beads []struct {
		Metadata map[string]string `json:"metadata"`
	}
	if err := json.Unmarshal(out, &beads); err != nil {
		return "", fmt.Errorf("parse bd output: %w", err)
	}
	if len(beads) == 0 {
		return "", nil
	}
	return beads[0].Metadata[implementerKey], nil
}

// bdLatestCommentFn is the default implementation. Tests override this.
var bdLatestCommentFn = bdLatestCommentImpl

// bdLatestCommentImpl is the first line of the bead's newest comment, "" when
// it has none. Read only for a bead in a side state, to say what it waits on.
func bdLatestCommentImpl(beadID string) (string, error) {
	out, err := exec.Command("bd", "comments", beadID, "--json").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("bd comments failed: %s", strings.TrimSpace(string(out)))
	}
	var comments []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(out, &comments); err != nil {
		return "", fmt.Errorf("parse bd comments: %w", err)
	}
	if len(comments) == 0 {
		return "", nil
	}
	first, _, _ := strings.Cut(strings.TrimSpace(comments[len(comments)-1].Text), "\n")
	return strings.TrimSpace(first), nil
}

// bdCommentAddFn is the default implementation. Tests override this.
var bdCommentAddFn = bdCommentAddImpl

// bdCommentAddImpl runs bd comments add on a bead.
func bdCommentAddImpl(beadID, author, comment string) error {
	args := []string{"comments", "add", beadID}
	if author != "" {
		args = append(args, "--author", author)
	}
	args = append(args, comment)
	out, err := exec.Command("bd", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("bd comments add failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func agentOrUnknown(agent string) string {
	if agent == "" {
		return "unknown"
	}
	return agent
}

// deliverTemplate is the per-family notification bundle used by every downstream
// path in runDeliver. Selecting the template once and threading it through
// keeps the report and IPC notification surfaces byte-for-byte consistent
// for any (family, verdict, isFail) tuple.
type deliverTemplate struct {
	Kind          string // event kind, e.g. agent.completed | agent.failed
	ReportText    string // suffix for the [from X] <id>: ... line sent to recipient
	IPCSummary    string // summary string for the bead_delivered TUI event
	SummarySuffix string // parenthetical for the operator-facing stderr summary
}

// resolveDeliverAgent returns the effective agent name, preferring the --as
// flag override over the INITECH_AGENT env var. Returns the empty string if
// neither is set; callers must reject that case via validateDeliverFlags.
func resolveDeliverAgent() string {
	if deliverAs != "" {
		return deliverAs
	}
	return os.Getenv("INITECH_AGENT")
}

// loadProjectRoster reads the project's initech.yaml from the current
// working directory and returns its roles list. Errors are returned to the
// caller so validation logic can produce a precise message rather than a
// silent fallback. ini-98n: the roster is the third-tier source of truth for
// role classification, behind the built-in prefix and catalog tiers.
var loadProjectRoster = func() ([]string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("get working directory: %w", err)
	}
	cfgPath, err := config.Discover(wd)
	if err != nil {
		return nil, fmt.Errorf("no initech.yaml found in %s or parents: %w", wd, err)
	}
	p, err := config.Load(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", cfgPath, err)
	}
	return p.Roles, nil
}

// validateDeliverFlags resolves the caller, normalizes the verdict, and
// applies all per-family flag rules in one place so downstream code can trust
// the inputs without re-checking. Reads initech.yaml to discover the project
// roster for custom-role classification (ini-98n); no bd writes, no IPC, no
// network.
//
// Returns (agent, family, verdict, isFail, error). On error, none of the other
// values are meaningful.
func validateDeliverFlags() (agent string, family roles.RoleFamily, verdict string, isFail bool, err error) {
	if deliverFail && deliverPass {
		return "", "", "", false, fmt.Errorf("cannot specify both --pass and --fail")
	}

	agent = resolveDeliverAgent()

	// Roster load is best-effort: a missing/malformed initech.yaml only
	// matters if classification falls through to FamilyUnknown for a
	// non-empty agent that isn't prefix- or catalog-classified. Prefix and
	// catalog roles (eng1, qa1, pm, shipper, etc.) don't need the roster.
	roster, rosterErr := loadProjectRoster()
	family = roles.RoleFamilyOfWithRoster(agent, roster)

	verdict = strings.ToUpper(strings.TrimSpace(deliverVerdict))

	switch verdict {
	case "", "PASS", "FAIL":
		// ok
	default:
		return "", "", "", false, fmt.Errorf("--verdict must be PASS or FAIL, got %q", deliverVerdict)
	}

	// --verdict and --fail must agree if both supplied.
	if verdict == "PASS" && deliverFail {
		return "", "", "", false, fmt.Errorf("--verdict PASS conflicts with --fail")
	}

	// Effective failure state: explicit --fail OR --verdict FAIL.
	isFail = deliverFail || verdict == "FAIL"

	switch family {
	case roles.FamilyUnknown:
		if agent == "" {
			return "", "", "", false, fmt.Errorf("cannot detect role: INITECH_AGENT not set and --as not provided")
		}
		if rosterErr != nil {
			return "", "", "", false, fmt.Errorf("cannot validate role %q: %w", agent, rosterErr)
		}
		return "", "", "", false, fmt.Errorf("role %q not in initech.yaml roster (known: %s); add it to the roster or check the spelling", agent, strings.Join(roster, ", "))
	case roles.FamilyEng:
		if verdict != "" {
			return "", "", "", false, fmt.Errorf("--verdict is only valid for qa* roles, got role %s", agent)
		}
	case roles.FamilyQA:
		if verdict == "" && !deliverFail {
			return "", "", "", false, fmt.Errorf("qa role %s requires --verdict PASS|FAIL (or --fail --reason ...)", agent)
		}
	case roles.FamilyOther:
		if verdict != "" {
			return "", "", "", false, fmt.Errorf("--verdict is only valid for qa* roles, got role %s", agent)
		}
	}

	return agent, family, verdict, isFail, nil
}

// selectTemplate picks the notification template for the (family, isFail,
// verdict) tuple. Inputs must already be validated by validateDeliverFlags;
// this function panics on contradictory states (e.g. QA family with empty
// verdict and isFail=false) because that is an internal contract violation,
// not user input.
func selectTemplate(family roles.RoleFamily, isFail bool, verdict, reason, title, agent string) deliverTemplate {
	a := agentOrUnknown(agent)
	r := reason
	if isFail && r == "" {
		r = "no reason provided"
	}

	switch family {
	case roles.FamilyEng:
		if isFail {
			return deliverTemplate{
				Kind:          "agent.failed",
				ReportText:    fmt.Sprintf("%s FAILED: %s", title, r),
				IPCSummary:    fmt.Sprintf("%s failed: %s", a, r),
				SummarySuffix: fmt.Sprintf("FAILED: %s", r),
			}
		}
		return deliverTemplate{
			Kind:          "agent.completed",
			ReportText:    fmt.Sprintf("%s ready for QA", title),
			IPCSummary:    fmt.Sprintf("%s delivered: %s (ready for QA)", a, title),
			SummarySuffix: "ready for QA",
		}

	case roles.FamilyQA:
		if isFail {
			// --verdict FAIL or --fail. Lead with FAIL so notifications read
			// the verdict first, matching QA's verdict-first reporting rule.
			return deliverTemplate{
				Kind:          "agent.failed",
				ReportText:    fmt.Sprintf("FAIL: %s — %s", title, r),
				IPCSummary:    fmt.Sprintf("%s FAIL: %s", a, title),
				SummarySuffix: fmt.Sprintf("FAIL: %s", r),
			}
		}
		// verdict == PASS (validation guarantees this branch is only reached
		// for QA when isFail=false and verdict was supplied).
		return deliverTemplate{
			Kind:          "agent.completed",
			ReportText:    fmt.Sprintf("PASS: %s", title),
			IPCSummary:    fmt.Sprintf("%s PASS: %s", a, title),
			SummarySuffix: "PASS",
		}

	case roles.FamilyOther:
		if isFail {
			return deliverTemplate{
				Kind:          "agent.failed",
				ReportText:    fmt.Sprintf("%s delivery failed: %s", title, r),
				IPCSummary:    fmt.Sprintf("%s delivery failed: %s", a, r),
				SummarySuffix: fmt.Sprintf("delivery failed: %s", r),
			}
		}
		return deliverTemplate{
			Kind:          "agent.completed",
			ReportText:    fmt.Sprintf("delivered: %s", title),
			IPCSummary:    fmt.Sprintf("%s delivered: %s", a, title),
			SummarySuffix: "delivered",
		}
	}

	// FamilyUnknown reaches here only if validateDeliverFlags is bypassed,
	// which is an internal contract violation. Return a defensive fallback so
	// production code never crashes; tests should fail if this branch fires.
	return deliverTemplate{
		Kind:          "agent.completed",
		ReportText:    fmt.Sprintf("delivered: %s", title),
		IPCSummary:    fmt.Sprintf("%s delivered: %s", a, title),
		SummarySuffix: "delivered",
	}
}
