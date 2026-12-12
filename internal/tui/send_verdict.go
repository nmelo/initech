package tui

import (
	"fmt"
	"strings"
)

// SendVerdict is what a send learned about its own delivery (ini-69fy): the
// outcome the sender is told, and the reason in the words the toast already
// uses. The send path decides it as it delivers, so a sender waiting on the
// reply hears the verdict instead of "handed to the pane".
type SendVerdict struct {
	Outcome string
	Reason  string
	// Removed counts what cleanMessage took out of the body before it was
	// typed (ini-47vy); 0 for a clean message.
	Removed int
	// Receipt names a hold before typing or a pending Enter after typing.
	Receipt string
}

// withReceipt ends a held or deferred line with its receipt, once.
func withReceipt(words, id string) string {
	end := receiptLine(id)
	if end == "" || strings.HasSuffix(words, end) {
		return words
	}
	return words + end
}

// Send outcomes, as they travel in IPCResponse.Delivery and
// ControlResp.Delivery. A reply with none comes from an initech that answers
// before its verdict.
const (
	// DeliveryDelivered: our text was seen in the box and the box cleared.
	// Also a --no-enter send, which submits nothing and so has nothing to
	// confirm, and a message queued for a suspended agent that a wake
	// delivers.
	DeliveryDelivered = "delivered"
	DeliverySteered   = "steered"
	DeliveryQueued    = "queued" // Already typed into the agent’s native queue.
	// DeliveryNotDelivered: our text is still in the box after the one
	// resend, or was never written. Travels as an error.
	DeliveryNotDelivered = "not_delivered"
	// DeliveryUnconfirmed: the send could not tell either way.
	DeliveryUnconfirmed = "unconfirmed"
	// DeliveryUnchecked is a generic command without a screen reader.
	DeliveryUnchecked = "unchecked"
	// DeliveryDeferred: held behind an open dialog, delivered when it closes, or
	// behind a pane that is not reading its input, delivered when it does.
	DeliveryDeferred = "deferred"
	// DeliveryHeld: the agent is in do-not-disturb; the message waits on its
	// queue and is delivered, in order, when it ends (ini-x432).
	DeliveryHeld = "held"
)

// Reasons the send path gives that are not the watcher's own.
const (
	afterUnsupportedReason = "--after requires a Codex, agy or Grok Build pane"
	withheldVerdictReason  = "submit withheld, awaiting composer repaint"
	uncheckedVerdictReason = "no delivery check for this agent type"
	// openCodeUncheckedReason is an OpenCode send's verdict until initech
	// reads an OpenCode box (ini-rwci): unconfirmed, so the sender never
	// reads a message that may sit unsent as delivered.
	// The CLI adds "; peek the pane" to every could-not-confirm line, so the
	// reason never says it (qa2, ini-rwci: it was printed twice).
	openCodeUncheckedReason = "initech cannot read an OpenCode input box yet: the message may still be in it, unsent"
	noPTYVerdictReason      = "pane has no PTY"
	// StuckInputDeferral is the deferral of a message held behind a pane that
	// is not reading: the CLI prints it in place of the dialog's words.
	StuckInputDeferral     = "the pane is not reading its input; will deliver when it does"
	retryMissVerdictReason = "Enter not taken twice; the text is still in the composer"
	olderPeerVerdictFormat = "older initech on %s"
	relayedVerdictReason   = "relayed on to another machine, which does not answer a relay"
)

// sendFailureLine distinguishes a refusal to type from a withheld Enter
// that cannot safely be retried. Local and relayed sends use the same line.
func sendFailureLine(name, reason string) string {
	if strings.HasPrefix(reason, "not submitted: ") {
		return reason
	}
	return fmt.Sprintf("not delivered to %s: %s", name, reason)
}

// verdictIPCResponse is the reply to a send whose verdict is v, for the agent
// named name. Not delivered is an error, so every caller of the send action
// treats it as the refusal it already handles; the rest are OK with the
// outcome beside them, and an older CLI reads those as delivered. deferred is
// the deferral text a held send answers with.
func verdictIPCResponse(name string, v SendVerdict, deferred string) IPCResponse {
	switch v.Outcome {
	case DeliveryNotDelivered:
		return IPCResponse{Error: sendFailureLine(name, v.Reason), Delivery: v.Outcome, Data: v.Reason, Removed: v.Removed}
	case DeliveryDeferred:
		if v.Reason != "" {
			deferred = v.Reason
		}
		return IPCResponse{OK: true, Delivery: v.Outcome, Data: withReceipt(deferred, v.Receipt), Removed: v.Removed}
	case DeliveryHeld, DeliveryUnconfirmed:
		return IPCResponse{OK: true, Delivery: v.Outcome, Data: withReceipt(v.Reason, v.Receipt), Removed: v.Removed}
	}
	return IPCResponse{OK: true, Delivery: v.Outcome, Data: v.Reason, Removed: v.Removed}
}

// verdictControlResp is verdictIPCResponse for the control stream, where the
// connected initech names the agent itself: not delivered carries the bare
// reason as its error.
func verdictControlResp(v SendVerdict, deferred string) ControlResp {
	switch v.Outcome {
	case DeliveryNotDelivered:
		return ControlResp{Error: v.Reason, Delivery: v.Outcome, Removed: v.Removed}
	case DeliveryDeferred:
		if v.Reason != "" {
			deferred = v.Reason
		}
		return ControlResp{OK: true, Delivery: v.Outcome, Data: withReceipt(deferred, v.Receipt), Removed: v.Removed}
	case DeliveryHeld, DeliveryUnconfirmed:
		return ControlResp{OK: true, Delivery: v.Outcome, Data: withReceipt(v.Reason, v.Receipt), Removed: v.Removed}
	}
	return ControlResp{OK: true, Delivery: v.Outcome, Data: v.Reason, Removed: v.Removed}
}
