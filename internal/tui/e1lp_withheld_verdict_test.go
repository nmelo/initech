package tui

import (
	"io"
	"strings"
	"testing"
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
	events  <-chan AgentEvent
	submits <-chan []byte
}

func e1Withhold(t *testing.T, before []string) *e1Rig {
	t.Helper()
	xl9LogDir(t)
	p, submits, events := proofPaneSized(t, 31, 15)
	paintRows(t, p, before)
	ps := newPendingSubmit(e1Body, "bracketed", "")
	ps.screenBefore = emuRowsBlocking(p.emu)
	p.setSendFrom("eng5")
	withholdSubmit(p, ps, "", "")
	p.setSendFrom("")
	nextSubmitReport(events) // the withhold's own event
	return &e1Rig{p: p, events: events, submits: submits}
}

func (r *e1Rig) show(t *testing.T, rows []string) { paintRows(t, r.p, rows) }

func (r *e1Rig) pastDeadline() { ageBox(r.p, emptyBoxHoldBound) }

// pending reports whether the message still waits (no verdict yet).
func (r *e1Rig) pending() bool { return standing(r.p) != nil }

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

// AC1, the chief of staff's case: a box emptied by another key before our text
// was ever proven in it. Nothing is concluded from the empty box alone, no key
// follows, and the sender is told at the end of the wait.
func TestWithheldE1lp_AnEmptiedBoxDecidesNothingEarly(t *testing.T) {
	r := e1Withhold(t, e1Before)
	r.show(t, e1Emptied)
	lookAtBox(r.p, 3)
	if !r.pending() {
		t.Fatal("an emptied box ended the message before its deadline")
	}
	r.pastDeadline()
	lookAtBox(r.p, 1)
	if ev := toldFailed(t, r.events, "not submitted: your text never showed in eng2's box"); ev.From != "eng5" {
		t.Fatalf("sender line %+v", ev)
	}
	if k := r.keys(t); strings.ContainsAny(k, "\r\n") {
		t.Fatalf("a key was pressed after the box emptied: %q", k)
	}
}

// Its twin: once our text was seen in the box, two looks at an empty one end
// the record, and no Enter of ours means it was not submitted by us.
func TestWithheldE1lp_ASeenTextThatIsGoneIsReportedAtOnce(t *testing.T) {
	r := e1Withhold(t, e1Before)
	lookAtBox(r.p, 1) // the box holds the end of our text: seen, one look presses nothing
	r.show(t, e1Emptied)
	lookAtBox(r.p, 2)
	toldFailed(t, r.events, "your text left eng2's box without an Enter; send it again")
	if k := r.keys(t); strings.ContainsAny(k, "\r\n") {
		t.Fatalf("a key was pressed after the box emptied: %q", k)
	}
}

// Rule 1: our message newly above the prompt and the box empty, in two looks
// in a row, ends the record without an Enter; one look is not enough. It is in
// the conversation, so nobody is told to send it again.
func TestWithheldE1lp_TwoLooksAboveThePromptReportAnExternalSubmit(t *testing.T) {
	r := e1Withhold(t, e1Before)
	lookAtBox(r.p, 1) // seen
	r.show(t, e1Delivered)
	lookAtBox(r.p, 1)
	if !r.pending() {
		t.Fatal("one look decided it")
	}
	lookAtBox(r.p, 1)
	if ev := toldFailed(t, r.events, "may or may not have arrived"); strings.Contains(ev.ToSender, "send it again") {
		t.Fatalf("asks for a second copy: %q", ev.ToSender)
	}
	if k := r.keys(t); strings.ContainsAny(k, "\r\n") {
		t.Fatalf("a key was pressed for a message another key submitted: %q", k)
	}
}

// The proof is two-sided: our message already above the prompt before the
// paste proves nothing, so the deadline still ends the record.
func TestWithheldE1lp_ABodyAlreadyAboveBeforeIsNoProof(t *testing.T) {
	before := append([]string{"> how did the key reach the Mac", "  kind, and by whose hand?"}, e1Before...)
	r := e1Withhold(t, before)
	r.show(t, e1Delivered)
	lookAtBox(r.p, 3)
	if !r.pending() {
		t.Fatal("a body that was above before the paste read as submitted")
	}
	r.pastDeadline()
	lookAtBox(r.p, 1)
	toldFailed(t, r.events, "not submitted")
}

// Rule 1: Claude's queued line (the captured 40-column mid-turn screen, our
// message queued above the box, the box reading the queued hint) is
// evidence of an external submit. Initech sent no key.
func TestWithheldE1lp_TheQueuedLineReportsAnExternalSubmit(t *testing.T) {
	xl9LogDir(t)
	after := xl9Capture(t, "haiku318_queued_midturn_w40.txt", "a queued line typed mid-turn", e1Body)
	rows := strings.Split(after, "\r\n")
	p, submits, events := proofPaneSized(t, 40, len(rows)+2) // the queued line wraps once at 40
	paintRows(t, p, []string{strings.Repeat("─", 40), "❯ " + e1Body, strings.Repeat("─", 40)})
	withholdSubmit(p, newPendingSubmit(e1Body, "bracketed", ""), "", "")
	nextSubmitReport(events)
	lookAtBox(p, 1) // seen
	paintRows(t, p, rows)
	lookAtBox(p, 2)
	toldFailed(t, events, "may or may not have arrived")
	if k := (&e1Rig{p: p, submits: submits}).keys(t); strings.ContainsAny(k, "\r\n") {
		t.Fatalf("pressed %q", k)
	}
}

// Rule 2: the box held our text and now holds another: two looks end the
// record, and the sender is told to look first, never to send again.
func TestWithheldE1lp_OtherTextEndsTheRecordWithoutEnter(t *testing.T) {
	r := e1Withhold(t, e1Before)
	lookAtBox(r.p, 1) // seen
	draft := append([]string(nil), e1Emptied...)
	draft[3] = "❯ the operator types a draft"
	r.show(t, draft)
	lookAtBox(r.p, 1)
	if !r.pending() {
		t.Fatal("one look at other text ended the record")
	}
	lookAtBox(r.p, 1)
	ev := toldFailed(t, r.events, "eng2's box holds other text now; peek before you send it again")
	if ev.From != "eng5" {
		t.Fatalf("sender line %+v", ev)
	}
	if k := r.keys(t); strings.ContainsAny(k, "\r\n") {
		t.Fatalf("a key was pressed on other text: %q", k)
	}
}

// Rule 2 as amended (ini-w6kr): a pane that exited and was not replaced by
// the deadline ends the record. On a restart the message moves
// to the replacement (TestShortPaneW6kr_ARestartCarriesTheMessageToTheNewPane).
func TestWithheldE1lp_AnExitedPaneNotReplacedEndsTheRecord(t *testing.T) {
	r := e1Withhold(t, e1Before)
	r.p.mu.Lock()
	r.p.alive = false
	r.p.mu.Unlock()
	lookAtBox(r.p, 2)
	if !r.pending() {
		t.Fatal("a dead pane was ended before its deadline: a replacement may still come")
	}
	r.pastDeadline()
	lookAtBox(r.p, 1)
	toldFailed(t, r.events, "may or may not have arrived")
}

// Feed it nothing: an empty screen, and no screen kept before the paste,
// reports a failed end at the deadline.
func TestWithheldE1lp_NothingToReadReportsNoSubmitAtTheBound(t *testing.T) {
	r := e1Withhold(t, nil)
	r.p.boxText.claude.screenBefore = nil
	r.show(t, nil)
	lookAtBox(r.p, 3)
	if !r.pending() {
		t.Fatal("an empty screen decided it before the deadline")
	}
	r.pastDeadline()
	lookAtBox(r.p, 1)
	toldFailed(t, r.events, "not submitted")
}

// The words above an empty box can be an older message. While ours was never
// seen that ends nothing, and at the end nobody is asked for a second copy.
func TestWithheldE1lp_ATurnWithTheSameWordsEndsNothingUnseen(t *testing.T) {
	r := e1Withhold(t, e1Before)
	r.show(t, e1Delivered)
	lookAtBox(r.p, 3)
	if !r.pending() {
		t.Fatal("a turn with these words ended a text that was never seen")
	}
	r.pastDeadline()
	lookAtBox(r.p, 1)
	toldFailed(t, r.events, "may or may not have arrived")
}
