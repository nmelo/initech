// events.go defines the typed event system for agent activity detection.
// Detection modules (JSONL watchers, stall timers) emit AgentEvents through
// a buffered channel. The main TUI loop records them in the event log and
// queues the ones that should appear as notifications.

package tui

import (
	"regexp"
	"strings"
	"time"
)

// EventType classifies semantic events from agent activity detection.
type EventType int

const (
	EventBeadCompleted          EventType = iota // Agent finished a bead (DONE comment, ready_for_qa).
	EventBeadClaimed                             // Agent claimed a bead (in_progress).
	EventBeadFailed                              // QA failed a bead or agent reported failure.
	EventBeadAssigned                            // Agent received work via initech assign.
	EventBeadDelivered                           // Agent completed work via initech deliver (pass or fail).
	EventAgentStalled                            // No output for configurable threshold (warning).
	EventAgentStuck                              // Extended inactivity or error loop detected.
	EventAgentIdleWithBead                       // Agent went running->idle while holding a bead.
	EventAgentSuspended                          // Agent auto-suspended by resource pressure policy.
	EventAgentResumed                            // Agent resumed from suspension (by queued message, keystroke, or `initech resume` -- ini-zffi made the trigger plural).
	EventAgentWakeFailed                         // A wake attempt failed; the message queue is preserved (ini-zffi).
	EventMessageSent                             // Message delivered to an agent via IPC send.
	EventAgentStarted                            // Agent pane started via IPC.
	EventAgentStopped                            // Agent pane stopped via IPC.
	EventAgentRestarted                          // Agent pane restarted via IPC.
	EventAgentAdded                              // New agent pane added to session.
	EventAgentRemoved                            // Agent pane removed from session.
	EventPeerConnected                           // Remote daemon connected.
	EventPeerDisconnected                        // Remote daemon disconnected.
	EventLiveSwap                                // Live mode swapped an agent into/out of a slot.
	EventWindowFoldback                          // A secondary window went away; its agents now render in window 1 (ini-9ka.7).
	EventWindowRestored                          // A secondary window reattached; its agents went back to it.
	EventAssignmentWriteRefused                  // A window-assignment change could not be saved (ini-9ka.9).
	EventGroupMoved                              // A group was assigned to a different window (ini-xq4r).
	EventAgentStaysAwake                         // Why an idle agent past resource.idle_suspend was not put to sleep.
)

// String returns a human-readable label for the event type.
func (e EventType) String() string {
	switch e {
	case EventBeadCompleted:
		return "completed"
	case EventBeadClaimed:
		return "claimed"
	case EventBeadFailed:
		return "failed"
	case EventBeadAssigned:
		return "assigned"
	case EventBeadDelivered:
		return "delivered"
	case EventAgentStalled:
		return "stalled"
	case EventAgentStuck:
		return "stuck"
	case EventAgentIdleWithBead:
		return "idle-with-bead"
	case EventAgentSuspended:
		return "suspended"
	case EventAgentResumed:
		return "resumed"
	case EventMessageSent:
		return "message"
	case EventAgentStarted:
		return "started"
	case EventAgentStopped:
		return "stopped"
	case EventAgentRestarted:
		return "restarted"
	case EventAgentAdded:
		return "added"
	case EventAgentRemoved:
		return "removed"
	case EventPeerConnected:
		return "peer_connected"
	case EventPeerDisconnected:
		return "peer_disconnected"
	case EventWindowFoldback:
		return "window-foldback"
	case EventWindowRestored:
		return "window-restored"
	case EventGroupMoved:
		return "group_moved"
	case EventAssignmentWriteRefused:
		return "assignment-write-refused"
	case EventAgentWakeFailed:
		return "wake-failed"
	case EventLiveSwap:
		return "live_swap"
	case EventAgentStaysAwake:
		return "stays-awake"
	}
	return "unknown"
}

// AgentEvent represents a semantic event from an agent's activity.
// Emitted by JSONL watchers and consumed by the TUI main loop.
type AgentEvent struct {
	Type   EventType
	Pane   string    // Agent name (e.g., "eng1").
	BeadID string    // Relevant bead ID (empty if N/A).
	Detail string    // Human-readable description.
	Time   time.Time // When the event was detected.
	// From and ToSender identify the sender and the one outcome line
	// window 1 owes them when a withheld submit ends.
	From     string
	ToSender string
	// End marks a ToSender line as the late end of a message that was
	// answered "held": tellLateEnd says who hears of it.
	End lateEnd
	// Receipt is a receipt's change (ini-yjcy): onReceipt is told, and
	// nothing else (no toast, no event log line).
	Receipt *ReceiptState
}

// notification is a rendered event with an expiration time.
// The TUI displays active notifications and removes expired ones.
type notification struct {
	event   AgentEvent
	expires time.Time
}

// notificationTTL is how long a notification stays visible.
const notificationTTL = 10 * time.Second

// EmitEvent sends an event to the TUI's event channel without blocking.
// If the channel is full, the event is dropped (producers must not stall).
func EmitEvent(ch chan<- AgentEvent, ev AgentEvent) {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	LogDebug("event", "emit", "type", ev.Type.String(), "pane", ev.Pane, "detail", ev.Detail)
	select {
	case ch <- ev:
	default:
		LogWarn("event", "channel full, dropped", "type", ev.Type.String(), "pane", ev.Pane)
	}
}

// maxNotifications is the most toasts visible at once. Oldest are dropped.
const maxNotifications = 5

// maxEventLog is the maximum number of events retained in the history log.
const maxEventLog = 100

// eventLogRetention is how long events are kept in the history log.
const eventLogRetention = 60 * time.Minute

// Delivery reports share their event types with genuine stalls and urgent
// overrides of do-not-disturb. Remote reports carry the same type and detail.
func (ev AgentEvent) isDeliveryReport() bool {
	switch ev.Type {
	case EventMessageSent:
		return !strings.HasPrefix(ev.Detail, "urgent from ")
	case EventAgentStalled:
		return strings.HasPrefix(ev.Detail, notSubmittedPrefix) ||
			strings.HasPrefix(ev.Detail, undeliveredSubmitPrefix) ||
			strings.HasPrefix(ev.Detail, unconfirmedSubmitPrefix)
	}
	return false
}

// handleAgentEvent records activity and queues visible notifications.
func (t *TUI) handleAgentEvent(ev AgentEvent) {
	if ev.Receipt != nil {
		if onReceipt != nil {
			onReceipt(*ev.Receipt)
		}
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	if ev.Type == EventAgentStaysAwake {
		// For the log alone: a rig of idle agents must not push out a
		// notification, nor count as busy in Live for being left awake.
		t.logEvent(ev)
		return
	}
	// Tell the sending agent the outcome once on the main goroutine. Never
	// into the pane that failed: initech's own line to a stuck super tells
	// "initech", which tellSender routes to super, into the same stuck box,
	// and that line fails in turn (north, 10:27: three in five seconds).
	if ev.End != notLate {
		t.tellLateEnd(ev)
	} else if ev.From != "" && ev.ToSender != "" {
		// The operator reads the report in the log, including when the
		// recipient of this follow-up would be the failed pane itself.
		if to := t.tellSenderPane(ev.From); to == ev.Pane {
			LogInfo("inject", "not-delivered notice not sent: it would go to the pane that failed", "pane", ev.Pane, "from", ev.From)
		} else if to != "" {
			t.tellSender(ev.From, ev.ToSender)
		}
	}

	// Update lastEventTime on the source pane for conviction scoring.
	if ev.Pane != "" {
		if pv := t.findPaneByName(ev.Pane); pv != nil {
			if lp, ok := pv.(*Pane); ok {
				lp.mu.Lock()
				lp.lastEventTime = ev.Time
				lp.mu.Unlock()
			}
		}
	}

	// Log-only events must never displace a visible notification.
	t.logEvent(ev)
	if ev.Type == EventLiveSwap || ev.isDeliveryReport() {
		return
	}

	ttl := notificationTTL
	// Completion events persist longer since they're more actionable.
	if ev.Type == EventBeadCompleted {
		ttl = 12 * time.Second
	}
	t.notifications = append(t.notifications, notification{
		event:   ev,
		expires: time.Now().Add(ttl),
	})
	// Cap at maxNotifications. Drop oldest if over limit.
	if len(t.notifications) > maxNotifications {
		t.notifications = t.notifications[len(t.notifications)-maxNotifications:]
	}
}

// pruneEventLog removes events that are older than eventLogRetention or
// exceed the maxEventLog cap. Oldest events are dropped first.
func (t *TUI) pruneEventLog() {
	cutoff := time.Now().Add(-eventLogRetention)
	// Drop events beyond the cap first (from the front).
	if len(t.eventLog) > maxEventLog {
		t.eventLog = t.eventLog[len(t.eventLog)-maxEventLog:]
	}
	// Drop events older than the retention window.
	start := 0
	for start < len(t.eventLog) && t.eventLog[start].Time.Before(cutoff) {
		start++
	}
	if start > 0 {
		t.eventLog = t.eventLog[start:]
	}
}

// detectBeadClaim scans a batch of new JSONL entries for bd state transitions.
// Returns (beadID, false) when an agent claims a bead, or ("", true) when an
// agent marks a bead ready_for_qa (clear the display). Returns ("", false) when
// no relevant transition is found.
//
// Only tool_result entries carry a meaningful ExitCode; tool_use entries
// (inside assistant messages) always have ExitCode 0. Checking Type ensures
// ExitCode-based filtering actually works (ini-a1e.2).
//
// The full entry list is scanned rather than returning on the first match so
// that a claim appearing after a clear in the same batch is not dropped
// (ini-a1e.5). The last matching signal wins.
//
// Claim signals: Content contains "bd update" and "--claim" or
// "--status in_progress". The bead ID is the first argument after "bd update".
// Clear signals: Content contains "bd update" and "--status ready_for_qa".
// Either signal is ignored when ExitCode != 0 (failed bd command).
func detectBeadClaim(entries []JournalEntry) (beadID string, clear bool) {
	for _, e := range entries {
		if e.Type != "tool_result" {
			continue
		}
		if e.ExitCode != 0 {
			continue
		}
		if e.ToolName != "Bash" {
			continue
		}
		content := e.Content
		if !strings.Contains(content, "bd update") {
			continue
		}
		isClaim := strings.Contains(content, "--claim") ||
			strings.Contains(content, "--status in_progress") || strings.Contains(content, "--status=in_progress")
		isClear := strings.Contains(content, "--status ready_for_qa") || strings.Contains(content, "--status=ready_for_qa")

		if isClear {
			beadID, clear = "", true
		}
		if isClaim {
			id := extractBeadID(content)
			if id != "" {
				beadID, clear = id, false
			}
		}
	}
	return beadID, clear
}

// beadIDRe matches a complete bead ID token. The dot-separated sub-bead index
// is optional so that both root-level IDs ("ini-hli", "ini-csf") and sub-bead
// IDs ("ini-a1e.14", "ini-q7x.1") are accepted. Anchored so the whole token
// must match — "some-other-thing" is rejected because of the trailing suffix.
var beadIDRe = regexp.MustCompile(`^[a-z]+-[a-z0-9]+(?:\.[0-9]+)?$`)

// extractBeadID parses the bead ID from a bd update command string.
// Accepts both root-level IDs (e.g. "ini-hli") and sub-bead IDs (e.g. "ini-a1e.14").
func extractBeadID(cmd string) string {
	fields := strings.Fields(cmd)
	for i, f := range fields {
		if f == "update" && i+1 < len(fields) {
			candidate := fields[i+1]
			if beadIDRe.MatchString(candidate) {
				return candidate
			}
		}
	}
	return ""
}

// pruneConfirmation auto-cancels a pending destructive command confirmation
// once its expiry time has passed. Called on each render tick so that the
// confirmation disappears automatically if the operator walks away.
// This keeps expiry logic out of the key handler: pressing Enter at exactly
// the deadline still confirms because the key arrives before the tick fires.
func (t *TUI) pruneConfirmation() {
	if t.cmd.pendingConfirm != "" && time.Now().After(t.cmd.confirmExpiry) {
		t.cmd.pendingConfirm = ""
		t.cmd.confirmMsg = ""
		t.cmd.active = false
	}
}

// errorDisplayTTL is how long an error message stays in the status bar.
const errorDisplayTTL = 5 * time.Second

// pruneError auto-clears cmd.error after errorDisplayTTL. On the first tick
// where error is non-empty and errorExpiry is zero, the expiry is stamped.
// Subsequent ticks clear the error once the expiry passes.
func (t *TUI) pruneError() {
	if t.cmd.error == "" {
		t.cmd.errorExpiry = time.Time{}
		return
	}
	if t.cmd.errorExpiry.IsZero() {
		t.cmd.errorExpiry = time.Now().Add(errorDisplayTTL)
		return
	}
	if time.Now().After(t.cmd.errorExpiry) {
		t.cmd.error = ""
		t.cmd.errorExpiry = time.Time{}
	}
}

// logEvent appends an event to the persistent event log without creating a
// toast notification. Used for high-frequency IPC events (send, peek) that
// should appear in the log modal but not spam the notification area.
// Must be called from the main goroutine or via runOnMain.
func (t *TUI) logEvent(ev AgentEvent) {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	t.eventLog = append(t.eventLog, ev)
	t.pruneEventLog()
}

// pruneNotifications removes expired notifications.
func (t *TUI) pruneNotifications() {
	now := time.Now()
	alive := t.notifications[:0]
	for _, n := range t.notifications {
		if n.expires.After(now) {
			alive = append(alive, n)
		}
	}
	t.notifications = alive
}

// lateEnd is how a message ended whose sender was already answered "held". A
// good end has no event for its sender: no news is good news.
type lateEnd uint8

const (
	notLate      lateEnd = iota
	endFailed            // it did not go in, or that is not known
	endCorrected         // it was said to have failed, and went in after all
	endPassedOn          // a line about an end that did not reach its reader
)

// tellLateEnd tells one recipient of a failed or corrected end, once: the agent
// itself, or super for a sender with no pane here (the app, a terminal, an
// agent that is gone). Never into the pane that failed. When no pane is left,
// the operator's notice says it. Main goroutine.
func (t *TUI) tellLateEnd(ev AgentEvent) {
	who := ev.From
	switch {
	case ev.End == endPassedOn:
		who = ev.Pane // the one it was meant for
	case ev.From != ev.Pane && t.hasLocalPane(ev.From):
		t.sendInitechLineTo(ev.From, ev.ToSender)
		return
	case ev.From == operatorSender:
		who = "the operator"
	case ev.From == outsideSender:
		who = "a sender outside the rig"
	case ev.From == "":
		who = "an unnamed sender"
	}
	if ev.Pane != superPaneName && t.hasLocalPane(superPaneName) {
		t.sendInitechLine("for " + who + ": " + ev.ToSender)
		return
	}
	LogInfo("inject", "a failed end is told by notice only", "pane", ev.Pane, "from", ev.From)
	t.notifications = append(t.notifications, notification{
		event:   AgentEvent{Type: EventAgentStalled, Pane: ev.Pane, Detail: ev.ToSender, Time: time.Now()},
		expires: time.Now().Add(notificationTTL),
	})
}
