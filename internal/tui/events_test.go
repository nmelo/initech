package tui

import (
	"fmt"
	"testing"
	"time"
)

func TestEventTypeString(t *testing.T) {
	tests := []struct {
		et   EventType
		want string
	}{
		{EventBeadCompleted, "completed"},
		{EventBeadClaimed, "claimed"},
		{EventBeadFailed, "failed"},
		{EventAgentStalled, "stalled"},
		{EventAgentStuck, "stuck"},
		{EventBeadAssigned, "assigned"},
		{EventBeadDelivered, "delivered"},
		{EventPeerConnected, "peer_connected"},
		{EventPeerDisconnected, "peer_disconnected"},
		{EventLiveSwap, "live_swap"},
		{EventType(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.et.String(); got != tt.want {
			t.Errorf("EventType(%d).String() = %q, want %q", tt.et, got, tt.want)
		}
	}
}

func TestEmitEventNonBlocking(t *testing.T) {
	ch := make(chan AgentEvent, 2)

	// Fill the channel.
	EmitEvent(ch, AgentEvent{Type: EventBeadClaimed, Pane: "eng1"})
	EmitEvent(ch, AgentEvent{Type: EventBeadCompleted, Pane: "eng1"})

	// Third emit should not block (dropped).
	EmitEvent(ch, AgentEvent{Type: EventAgentStarted, Pane: "eng1"})

	if len(ch) != 2 {
		t.Errorf("channel length = %d, want 2 (third should be dropped)", len(ch))
	}
}

func TestEmitEventSetsTime(t *testing.T) {
	ch := make(chan AgentEvent, 1)
	EmitEvent(ch, AgentEvent{Type: EventBeadClaimed, Pane: "eng1"})
	ev := <-ch
	if ev.Time.IsZero() {
		t.Error("EmitEvent should set Time when zero")
	}
}

func TestHandleAgentEventAppendsNotification(t *testing.T) {
	tui := &TUI{
		agentEvents: make(chan AgentEvent, 64),
	}

	ev := AgentEvent{
		Type:   EventBeadCompleted,
		Pane:   "eng1",
		BeadID: "ini-test.1",
		Detail: "eng1 completed ini-test.1",
		Time:   time.Now(),
	}
	tui.handleAgentEvent(ev)

	if len(tui.notifications) != 1 {
		t.Fatalf("notifications = %d, want 1", len(tui.notifications))
	}
	n := tui.notifications[0]
	if n.event.Pane != "eng1" || n.event.BeadID != "ini-test.1" {
		t.Errorf("notification event = %+v, want eng1/ini-test.1", n.event)
	}
	if n.expires.Before(time.Now()) {
		t.Error("notification should not already be expired")
	}
}

func TestDeliveryReportsKeepTheDoNotDisturbWarningInPlace(t *testing.T) {
	p := testPane("eng1")
	events := make(chan AgentEvent, 1)
	p.eventCh = events
	p.startDND()
	p.dndOrigin(sendOrigin{From: outsideSender, Urgent: true}, new(bool))
	u := newTestTUI(p)
	select {
	case ev := <-events:
		u.handleAgentEvent(ev)
	default:
		t.Fatal("no warning for an urgent override of do-not-disturb")
	}
	for _, detail := range []string{"deferred (modal open): hello", "held mail released: pane returned to prompt", deliveredLateSubmitPrefix + "1s held): hello"} {
		u.handleAgentEvent(AgentEvent{Type: EventMessageSent, Pane: "eng1", Detail: detail})
	}
	if len(u.eventLog) != 4 || len(u.notifications) != 1 || u.notifications[0].event != u.eventLog[0] {
		t.Errorf("got %d log entries and %d notifications, want all four entries and only the do-not-disturb warning", len(u.eventLog), len(u.notifications))
	}
}

func TestHandleAgentEventCapsAt5(t *testing.T) {
	tui := &TUI{}
	for i := 0; i < 8; i++ {
		tui.handleAgentEvent(AgentEvent{
			Type:   EventBeadClaimed,
			Pane:   "eng1",
			Detail: fmt.Sprintf("event %d", i),
		})
	}
	if len(tui.notifications) != maxNotifications {
		t.Errorf("notifications = %d, want %d", len(tui.notifications), maxNotifications)
	}
	// Oldest should have been dropped; newest should be event 7.
	last := tui.notifications[len(tui.notifications)-1]
	if last.event.Detail != "event 7" {
		t.Errorf("last notification = %q, want 'event 7'", last.event.Detail)
	}
	first := tui.notifications[0]
	if first.event.Detail != "event 3" {
		t.Errorf("first notification = %q, want 'event 3'", first.event.Detail)
	}
}

func TestHandleAgentEventCompletionLongerTTL(t *testing.T) {
	tui := &TUI{}
	tui.handleAgentEvent(AgentEvent{Type: EventBeadCompleted, Pane: "eng1"})
	tui.handleAgentEvent(AgentEvent{Type: EventBeadClaimed, Pane: "eng2"})

	completionTTL := time.Until(tui.notifications[0].expires)
	claimedTTL := time.Until(tui.notifications[1].expires)
	if completionTTL <= claimedTTL {
		t.Errorf("completion TTL (%v) should be longer than claimed TTL (%v)", completionTTL, claimedTTL)
	}
}

func TestPruneNotifications(t *testing.T) {
	tui := &TUI{}
	tui.notifications = []notification{
		{event: AgentEvent{Pane: "a"}, expires: time.Now().Add(-1 * time.Second)}, // expired
		{event: AgentEvent{Pane: "b"}, expires: time.Now().Add(10 * time.Second)}, // alive
		{event: AgentEvent{Pane: "c"}, expires: time.Now().Add(-5 * time.Second)}, // expired
	}
	tui.pruneNotifications()
	if len(tui.notifications) != 1 {
		t.Fatalf("after prune: %d notifications, want 1", len(tui.notifications))
	}
	if tui.notifications[0].event.Pane != "b" {
		t.Errorf("surviving notification = %q, want b", tui.notifications[0].event.Pane)
	}
}

// TestHandleAgentEvent_IdleWithBead_ProducesToast verifies the operator
// toast still appears for EventAgentIdleWithBead — this notification is
// unconditional (KEPT); only the super-pane nudge (removed) was gated on
// the config opt-in.
func TestHandleAgentEvent_IdleWithBead_ProducesToast(t *testing.T) {
	tui := &TUI{}

	ev := AgentEvent{
		Type:   EventAgentIdleWithBead,
		Pane:   "eng1",
		BeadID: "ini-test",
		Detail: "eng1 idle with bead",
		Time:   time.Now(),
	}
	tui.handleAgentEvent(ev)

	if len(tui.notifications) != 1 {
		t.Errorf("notifications = %d, want 1", len(tui.notifications))
	}
	if len(tui.eventLog) != 1 {
		t.Errorf("eventLog = %d, want 1", len(tui.eventLog))
	}
}
