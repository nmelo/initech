package tui

import (
	"io"
	"strings"
	"testing"
	"time"
)

// A withheld message can be submitted by another key. Only report what
// initech did, including when the pane shows evidence of that other key.
// Deadlines are injected and the test reads keys up to a sentinel.

const e1Body = "how did the key reach the Mac kind, and by whose hand?"

var e1Rule = strings.Repeat("─", 31)

// The withhold: a named session's scrolled box holding the end of our body
// (the chief of staff's 49-column shape, here at 31 columns from north's capture).
var e1Before = []string{
	"✻ Baked for 1m 7s · done 10:26",
	"",
	"─── ↑ 1 more ──── Probe super ─",
	"  Mac kind, and by whose",
	"  hand?",
	e1Rule,
	"  ⎇ main │ Opus 5.5 │ Fifth …",
}

// After another key submitted it: our message in the transcript above an
// empty box.
var e1Delivered = []string{
	"✻ Baked for 1m 7s · done 10:26",
	"",
	"> how did the key reach the Mac",
	"  kind, and by whose hand?",
	"",
	"⏺ It came by the deploy key.",
	e1Rule,
	"❯ ",
	e1Rule,
	"  ⎇ main │ Opus 5.5 │ Fifth …",
}

// the chief of staff's case as the pane can show it: the box emptied, our message not
// (yet) drawn above it.
var e1Emptied = []string{
	"✻ Baked for 1m 7s · done 10:26",
	"",
	e1Rule,
	"❯ ",
	e1Rule,
	"  ⎇ main │ Opus 5.5 │ Fifth …",
}

type e1Rig struct {
	p       *Pane
	ps      *pendingSubmit
	events  <-chan AgentEvent
	submits <-chan []byte
}

func e1Withhold(t *testing.T, before []string) *e1Rig {
	t.Helper()
	xl9LogDir(t)
	p, submits, events := proofPaneSized(t, 31, 15)
	paintRows(t, p, before)
	p.setSendFrom("eng5")
	withholdSubmit(p, newPendingSubmit(e1Body, "bracketed", ""), "", "")
	p.setSendFrom("")
	nextSubmitReport(events) // the withhold's own event
	return &e1Rig{p: p, ps: xl9Pending(p), events: events, submits: submits}
}

func (r *e1Rig) show(t *testing.T, rows []string) { paintRows(t, r.p, rows) }

func (r *e1Rig) pastDeadline() { r.ps.deadline = time.Now().Add(-time.Second) }

// pending reports whether the message still waits (no verdict yet).
func (r *e1Rig) pending() bool { return xl9Pending(r.p) == r.ps }

// keys is every key the pane was sent, read up to a sentinel written through
// the same pipe after the verdict: the pipe keeps order.
func (r *e1Rig) keys(t *testing.T) string {
	t.Helper()
	w, ok := r.p.emu.InputPipe().(*io.PipeWriter)
	if !ok {
		t.Fatal("no input pipe")
	}
	go w.Write([]byte("<<end>>"))
	var all strings.Builder
	for !strings.Contains(all.String(), "<<end>>") {
		all.Write(<-r.submits)
	}
	return strings.TrimSuffix(all.String(), "<<end>>")
}

// AC1, the chief of staff's case: a box emptied by another key is never NOT DELIVERED.
// The sender learns that initech did not press Enter. No loss is inferred.
func TestWithheldE1lp_AnEmptiedBoxIsNeverNotDelivered(t *testing.T) {
	r := e1Withhold(t, e1Before)
	r.show(t, e1Emptied)
	r.p.judgeWithheld(r.ps, time.Now())
	if !r.pending() {
		t.Fatal("an emptied box ended the message before its deadline")
	}
	r.pastDeadline()
	r.p.judgeWithheld(r.ps, time.Now())
	ev := nextSubmitReport(r.events)
	if strings.HasPrefix(ev.Detail, undeliveredSubmitPrefix) {
		t.Fatalf("emptied box read as NOT DELIVERED: %q", ev.Detail)
	}
	if !strings.HasPrefix(ev.Detail, notSubmittedPrefix) || !strings.Contains(ev.Detail, withheldEmptiedWhy) {
		t.Fatalf("event %q, want not submitted by initech naming the emptied box", ev.Detail)
	}
	if ev.From != "eng5" || !strings.Contains(ev.ToSender, r.ps.receipt) || !strings.Contains(ev.ToSender, "not submitted by initech:") {
		t.Fatalf("sender line %+v", ev)
	}
	if k := r.keys(t); strings.ContainsAny(k, "\r\n") {
		t.Fatalf("a key was pressed after the box emptied: %q", k)
	}
}

// Rule 1: our message newly above the prompt and the box empty, in two equal
// samples in a row, ends the watch without another Enter; one sample is not enough.
func TestWithheldE1lp_TwoSamplesAboveThePromptReportAnExternalSubmit(t *testing.T) {
	r := e1Withhold(t, e1Before)
	r.show(t, e1Delivered)
	r.p.judgeWithheld(r.ps, time.Now())
	if !r.pending() {
		t.Fatal("one sample decided it")
	}
	r.p.judgeWithheld(r.ps, time.Now())
	ev := nextSubmitReport(r.events)
	if !strings.HasPrefix(ev.Detail, notSubmittedPrefix) || !strings.Contains(ev.Detail, withheldSeenAbove) {
		t.Fatalf("event %q, want the external submit naming the evidence", ev.Detail)
	}
	if k := r.keys(t); strings.ContainsAny(k, "\r\n") {
		t.Fatalf("a key was pressed for a message another key submitted: %q", k)
	}
}

// The proof is two-sided: our message already above the prompt before the
// withhold proves nothing, so the deadline still ends the watch.
func TestWithheldE1lp_ABodyAlreadyAboveBeforeIsNoProof(t *testing.T) {
	before := append([]string{"> how did the key reach the Mac", "  kind, and by whose hand?"}, e1Before...)
	r := e1Withhold(t, before)
	r.show(t, e1Delivered)
	r.p.judgeWithheld(r.ps, time.Now())
	r.p.judgeWithheld(r.ps, time.Now())
	if !r.pending() {
		t.Fatal("a body that was above before the withhold read as delivered")
	}
	r.pastDeadline()
	r.p.judgeWithheld(r.ps, time.Now())
	if ev := nextSubmitReport(r.events); !strings.HasPrefix(ev.Detail, notSubmittedPrefix) {
		t.Fatalf("event %q, want not submitted by initech", ev.Detail)
	}
}

// Rule 1: Claude's queued line (the captured 40-column mid-turn screen, our
// message queued above the box, the box reading the queued hint) is
// evidence of an external submit. Initech sent no key.
func TestWithheldE1lp_TheQueuedLineReportsAnExternalSubmit(t *testing.T) {
	xl9LogDir(t)
	after := xl9Capture(t, "haiku318_queued_midturn_w40.txt", "a queued line typed mid-turn", e1Body)
	rows := strings.Split(after, "\r\n")
	p, _, events := proofPaneSized(t, 40, len(rows)+2) // the queued line wraps once at 40
	paintRows(t, p, []string{strings.Repeat("─", 40), "❯ " + e1Body, strings.Repeat("─", 40)})
	withholdSubmit(p, newPendingSubmit(e1Body, "bracketed", ""), "", "")
	nextSubmitReport(events)
	ps := xl9Pending(p)
	paintRows(t, p, rows)
	p.judgeWithheld(ps, time.Now())
	if ev := nextSubmitReport(events); !strings.HasPrefix(ev.Detail, notSubmittedPrefix) || !strings.Contains(ev.Detail, withheldSeenQueued) {
		t.Fatalf("event %q, want the external submit by the queued line", ev.Detail)
	}
}

// Rule 2: the box holds other text and our message is nowhere above it:
// two matching complete frames end the watch with the sender line.
func TestWithheldE1lp_OtherTextEndsTheWatchWithoutEnter(t *testing.T) {
	r := e1Withhold(t, e1Before)
	draft := append([]string(nil), e1Emptied...)
	draft[3] = "❯ the operator types a draft"
	r.show(t, draft)
	r.p.judgeWithheld(r.ps, time.Now())
	if !r.pending() {
		t.Fatal("one sample of other text ended the watch")
	}
	r.p.judgeWithheld(r.ps, time.Now())
	ev := nextSubmitReport(r.events)
	if !strings.HasPrefix(ev.Detail, notSubmittedPrefix) || !strings.Contains(ev.Detail, withheldOtherText) {
		t.Fatalf("event %q, want not submitted naming the other text", ev.Detail)
	}
	if ev.From != "eng5" || !strings.Contains(ev.ToSender, "not submitted by initech: "+withheldOtherText) {
		t.Fatalf("sender line %+v", ev)
	}
}

// Rule 2 as amended (ini-w6kr): a pane that exited and was not replaced by
// the deadline ends the watch. On a restart the message moves
// to the replacement (TestShortPaneW6kr_ARestartCarriesTheMessageToTheNewPane).
func TestWithheldE1lp_AnExitedPaneNotReplacedEndsTheWatch(t *testing.T) {
	r := e1Withhold(t, e1Before)
	r.p.mu.Lock()
	r.p.alive = false
	r.p.mu.Unlock()
	r.pastDeadline()
	sweepWithheldSubmitsIn([]PaneView{r.p}, time.Now())
	if ev := nextSubmitReport(r.events); !strings.HasPrefix(ev.Detail, notSubmittedPrefix) || !strings.Contains(ev.Detail, "the pane exited and was not replaced") {
		t.Fatalf("exit: event %q", ev.Detail)
	}
}

// Feed it nothing: an empty screen, and no screen kept at the withhold,
// reports no submission at the deadline.
func TestWithheldE1lp_NothingToReadReportsNoSubmitAtTheBound(t *testing.T) {
	r := e1Withhold(t, nil)
	r.ps.screenAtWithhold = nil
	r.show(t, nil)
	r.p.judgeWithheld(r.ps, time.Now())
	r.p.judgeWithheld(r.ps, time.Now())
	if !r.pending() {
		t.Fatal("an empty screen decided it before the deadline")
	}
	r.pastDeadline()
	r.p.judgeWithheld(r.ps, time.Now())
	if ev := nextSubmitReport(r.events); !strings.HasPrefix(ev.Detail, notSubmittedPrefix) {
		t.Fatalf("event %q, want not submitted by initech", ev.Detail)
	}
}
