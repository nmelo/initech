package cmd

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/tui"
)

// ini-69fy: initech send prints the TUI's verdict, each line exactly, with
// its exit status: delivered 0, not delivered 1, could not confirm 2, an
// agent type with no delivery check 0, deferred 0.

func v69RunSend(t *testing.T, resp tui.IPCResponse, target string) (stderr string, err error) {
	t.Helper()
	skipWindows(t)
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", startFakeIPC(t, resp))
	var out, errOut bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs([]string{"send", target, "hello"})
	defer rootCmd.SetArgs(nil)
	err = rootCmd.Execute()
	return errOut.String(), err
}

// v69Exit is the status Execute would exit with for err.
func v69Exit(err error) int {
	if err == nil {
		return 0
	}
	var ec exitCoder
	if errors.As(err, &ec) {
		return ec.ExitCode()
	}
	return 1
}

func TestSendVerdict_EachVerdictPrintsItsLineAndExitStatus(t *testing.T) {
	cases := []struct {
		name   string
		target string
		resp   tui.IPCResponse
		line   string // the one line printed, by deliverText or by Execute
		exit   int
	}{
		{"steered", "work:eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliverySteered}, "steered into work:eng1's running task", 0},
		{"short Codex pane", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliverySteered, Data: "taken by eng1's running task; its pane is too short to show the message"}, "taken by eng1's running task; its pane is too short to show the message", 0},
		{"remote short Codex pane", "work:eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliverySteered, Data: "taken by eng1's running task; its pane is too short to show the message"}, "taken by work:eng1's running task; its pane is too short to show the message", 0},
		{"native queue", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryQueued, Data: "queued by eng1 behind its running task, 1 ahead"}, "queued by eng1 behind its running task, 1 ahead", 0},
		{"next-tool queue", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryQueued, Data: "queued by eng1: runs at the next step of its running task, 2 ahead"}, "queued by eng1: runs at the next step of its running task, 2 ahead", 0},
		{"named dialog", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryHeld, Data: "held: eng1 is at a dialog (update picker), 0 ahead (receipt abc)"}, "held: eng1 is at a dialog (update picker), 0 ahead (receipt abc)", 0},
		{"delivered", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDelivered},
			"delivered to eng1", 0},
		{"not delivered", "eng1", tui.IPCResponse{Error: "not delivered to eng1: Enter not taken twice; the text is still in the composer", Delivery: tui.DeliveryNotDelivered, Data: "Enter not taken twice; the text is still in the composer"},
			"not delivered to eng1: Enter not taken twice; the text is still in the composer", 1},
		{"withheld receipt", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryUnconfirmed, Data: "submit withheld, awaiting composer repaint (receipt R7)"},
			"submit withheld, awaiting composer repaint: not confirmed; peek eng1; receipt R7", 2},
		{"joined emoji retained", "eng1", tui.IPCResponse{Error: "not submitted: your text is in eng1's box", Delivery: tui.DeliveryNotDelivered},
			"not submitted: your text is in eng1's box", 1},
		{"short withheld", "eng1", tui.IPCResponse{Error: "not submitted: too short to prove it is ours; your text is in eng1's box, peek eng1", Delivery: tui.DeliveryNotDelivered},
			"not submitted: too short to prove it is ours; your text is in eng1's box, peek eng1", 1},
		{"Grok command", "eng1", tui.IPCResponse{Error: "not delivered: the message starts with /, which Grok reads as a command; put a word before it", Delivery: tui.DeliveryNotDelivered},
			"not delivered: the message starts with /, which Grok reads as a command; put a word before it", 1},
		{"could not confirm", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryUnconfirmed, Data: "no composer visible"},
			"could not confirm delivery to eng1: no composer visible; peek the pane", 2},
		{"no delivery check", "eng3", tui.IPCResponse{OK: true, Delivery: tui.DeliveryUnchecked, Data: "no delivery check for this agent type"},
			"sent to eng3, unconfirmed: no delivery check for this agent type", 0},
		{"deferred behind a pane that is not reading", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDeferred, Data: tui.StuckInputDeferral},
			"deferred to eng1 — the pane is not reading its input; will deliver when it does", 0},
		{"held at the machine ceiling", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDeferred, Data: tui.CeilingDeferral},
			"deferred to eng1 — the Mac is at its ceiling; will wake and deliver when it is under", 0},
		{"partly written to a pane that stopped reading", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryUnconfirmed, Data: "the pane stopped reading its input while this message was being written; it will not be sent again, because a resend could duplicate it if the agent resumes"},
			"could not confirm delivery to eng1: the pane stopped reading its input while this message was being written; it will not be sent again, because a resend could duplicate it if the agent resumes; peek the pane", 2},
		{"deferred", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDeferred, Data: "deferred to eng1 — modal open, 1 queued"},
			"deferred to eng1 — target has a modal open; will deliver when it closes", 0},
		{"queued and resumed", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDelivered, Data: `"resumed and delivered"`},
			"delivered to eng1", 0},
		// ini-pt3j: a send that wakes an agent answers once it is up, held.
		{"queued and woken", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryHeld, Data: "queued for eng1, woken: delivered in order now that it is up (499 ahead)"},
			"queued for eng1, woken: delivered in order now that it is up (499 ahead)", 0},
		// ini-pt3j: the cap's refusal, exit 1, the TUI's line.
		{"refused at the cap", "eng1", tui.IPCResponse{Delivery: tui.DeliveryNotDelivered, Error: "not delivered to eng1: eng1 is holding 500 messages (its limit); do not retry in a loop: send again after it resumes"},
			"not delivered to eng1: eng1 is holding 500 messages (its limit); do not retry in a loop: send again after it resumes", 1},
		{"remote could not confirm", "workbench:eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryUnconfirmed, Data: "older initech on workbench"},
			"could not confirm delivery to workbench:eng1: older initech on workbench; peek the pane", 2},
		// ini-yjcy: every held or deferred reply ends with its receipt; the
		// words are matched without it and the receipt is printed.
		{"not reading, with its receipt", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDeferred, Data: tui.StuckInputDeferral + " (receipt R1)"},
			"deferred to eng1 — the pane is not reading its input; will deliver when it does (receipt R1)", 0},
		{"ceiling, with its receipt", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDeferred, Data: tui.CeilingDeferral + " (receipt R2)"},
			"deferred to eng1 — the Mac is at its ceiling; will wake and deliver when it is under (receipt R2)", 0},
		{"dialog, with its receipt", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDeferred, Data: "deferred to eng1 — modal open, 1 queued (receipt R3)"},
			"deferred to eng1 — target has a modal open; will deliver when it closes (receipt R3)", 0},
		{"woken, with its receipt", "eng1", tui.IPCResponse{OK: true, Delivery: tui.DeliveryHeld, Data: "queued for eng1, woken: delivered in order now that it is up (0 ahead) (receipt R4)"},
			"queued for eng1, woken: delivered in order now that it is up (0 ahead) (receipt R4)", 0},
		// G5: a TUI older than the CLI answers OK with no verdict.
		{"older TUI", "eng1", tui.IPCResponse{OK: true},
			"could not confirm delivery to eng1: older initech running; restart it for delivery verdicts; peek the pane", 2},
		// An older TUI's deferral is still a deferral.
		{"older TUI deferred", "eng1", tui.IPCResponse{OK: true, Data: "deferred to eng1 — modal open, 1 queued"},
			"deferred to eng1 — target has a modal open; will deliver when it closes", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stderr, err := v69RunSend(t, c.resp, c.target)
			if got := v69Exit(err); got != c.exit {
				t.Errorf("exit %d (err %v), want %d", got, err, c.exit)
			}
			var printed string
			if err != nil {
				// Execute prints the error once; cobra adds nothing.
				if stderr != "" {
					t.Errorf("cobra printed %q beside the error: want the line alone", stderr)
				}
				printed = err.Error()
			} else {
				printed = strings.TrimSuffix(stderr, "\n")
			}
			if printed != c.line {
				t.Errorf("printed %q, want %q", printed, c.line)
			}
		})
	}
}

// assign's no-bead dispatch prints the send line and exits as send does;
// a could-not-confirm still marks the ribbon, since the message may well
// have arrived.
func TestSendVerdict_AssignNoBeadCouldNotConfirmStillMarksAndExitsTwo(t *testing.T) {
	skipWindows(t)
	sock, actions := downFake(t, map[string]tui.IPCResponse{
		"send":    {OK: true, Delivery: tui.DeliveryUnconfirmed, Data: "no composer visible"},
		"no_bead": {OK: true},
	})
	t.Setenv("INITECH_SOCKET", sock)
	var w bytes.Buffer
	err := assignNoBead(&w, "eng1", "", "look at the flaky test")
	if v69Exit(err) != 2 || err.Error() != "could not confirm delivery to eng1: no composer visible; peek the pane" {
		t.Fatalf("err %v (exit %d), want the could-not-confirm line and exit 2", err, v69Exit(err))
	}
	if got := strings.Join(actions(), ","); !strings.HasPrefix(got, "send,no_bead") {
		t.Fatalf("actions %s, want send then the no_bead marker", got)
	}
}

// assign's no-bead dispatch on not delivered sets no marker: nothing landed.
func TestSendVerdict_AssignNoBeadNotDeliveredSetsNoMarker(t *testing.T) {
	skipWindows(t)
	sock, actions := downFake(t, map[string]tui.IPCResponse{
		"send":    {Error: "not delivered to eng1: r", Delivery: tui.DeliveryNotDelivered, Data: "r"},
		"no_bead": {OK: true},
	})
	t.Setenv("INITECH_SOCKET", sock)
	err := assignNoBead(&bytes.Buffer{}, "eng1", "", "look at the flaky test")
	if err == nil || err.Error() != "not delivered to eng1: r" || v69Exit(err) != 1 {
		t.Fatalf("err %v, want not delivered, exit 1", err)
	}
	if got := strings.Join(actions(), ","); got != "send" {
		t.Fatalf("actions %s, want the send alone", got)
	}
}

// ini-pt3j AC11: a send refused at the cap is asked once; nothing retries it.
func TestSendVerdict_ARefusalAtTheCapIsNotRetried(t *testing.T) {
	skipWindows(t)
	line := "not delivered to eng1: eng1 is holding 500 messages (its limit); do not retry in a loop: send again after it resumes"
	sock, actions := downFake(t, map[string]tui.IPCResponse{
		"send": {Error: line, Delivery: tui.DeliveryNotDelivered},
	})
	t.Setenv("INITECH_SOCKET", sock)
	err := deliverText(&bytes.Buffer{}, "eng1", "", "hello", true, false)
	if err == nil || err.Error() != line || v69Exit(err) != 1 {
		t.Fatalf("err %v, want the refusal, exit 1", err)
	}
	if got := strings.Join(actions(), ","); got != "send" {
		t.Fatalf("actions %s, want one send", got)
	}
}
