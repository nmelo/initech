package cmd

import (
	"errors"
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/tui"
)

// ── ini-rwci: assign reports its message's fate as initech send does ──
//
// Measured (one product rig, 3.3.0): assign to an agy seat printed "assigned
// 1 bead(s)" and exited 0 while its message sat typed in the box. assign read
// only resp.OK, and an unconfirmed verdict travels as OK.

const rwciUnconfirmed = "the message to eng3 sent at 11:50 may or may not have arrived; peek the pane"

func rwciRig(t *testing.T, send tui.IPCResponse) *q3xRig {
	t.Helper()
	listData := q3xList(t, tui.PaneInfo{Name: "eng3", Beads: []string{}})
	rig := q3xSetup(t, map[string]q3xBead{"ini-x": {"Fix it", "", "open"}}, listData)
	rig.answer("send", send)
	return rig
}

// Red first: an unconfirmed message fails the command, after the claim, the
// ribbon and the event (the message may well have arrived), with initech
// send's own line.
func TestAssign_AnUnconfirmedMessageFailsAfterTheClaim(t *testing.T) {
	rig := rwciRig(t, tui.IPCResponse{OK: true, Delivery: tui.DeliveryUnconfirmed, Data: rwciUnconfirmed})
	stderr, err := q3xRun(t, "eng3", "ini-x", "-m", "go")
	want := "assigned ini-x to eng3; the message was not confirmed submitted: " + rwciUnconfirmed + "; peek eng3 before resending"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q; stderr %q", err, want, stderr)
	}
	var unconfirmed *unconfirmedSendError
	if !errors.As(err, &unconfirmed) || unconfirmed.ExitCode() == 0 {
		t.Errorf("err %T does not exit non-zero", err)
	}
	if !strings.Contains(stderr, "assigned 1 bead(s) to eng3: ini-x") {
		t.Errorf("stderr = %q, want the claim reported", stderr)
	}
	if w := rig.writes(); len(w) == 0 {
		t.Error("the bead was not claimed")
	}
	if ev := rig.of("emit_event", "eng3"); len(ev) != 1 {
		t.Errorf("events = %+v, want the assignment's event", ev)
	}
}

// The twins: a delivered, held, deferred or unchecked message passes with
// the line initech send prints for it.
func TestAssign_ReportsTheMessageLikeSend(t *testing.T) {
	for _, tc := range []struct {
		name string
		resp tui.IPCResponse
		line string
	}{
		{"delivered", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDelivered}, "delivered to eng3"},
		{"held", tui.IPCResponse{OK: true, Delivery: tui.DeliveryHeld, Data: "held: eng3 is in do-not-disturb"}, "held: eng3 is in do-not-disturb"},
		{"deferred", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDeferred, Data: "deferred"}, "deferred to eng3"},
		{"unchecked", tui.IPCResponse{OK: true, Delivery: tui.DeliveryUnchecked, Data: "no delivery check for this agent type"}, "sent to eng3, unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rwciRig(t, tc.resp)
			stderr, err := q3xRun(t, "eng3", "ini-x", "-m", "go")
			if err != nil {
				t.Fatalf("err = %v; stderr %q", err, stderr)
			}
			if !strings.Contains(stderr, tc.line) {
				t.Errorf("stderr = %q, want %q", stderr, tc.line)
			}
		})
	}
}
