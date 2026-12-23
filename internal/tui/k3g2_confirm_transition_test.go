package tui

import (
	"strings"
	"testing"
	"time"
)

// ini-k3g2: "delivered" is a transition. The send path confirms a submit only
// after it has SEEN our body in the agent's box and then seen it leave. A box
// it cannot recognise as ours is UNKNOWN and is reported, never counted.
//
// Measured on a 52-agent fleet before this: 253 of 1,613 sends confirmed at
// 0 ms, because the confirmation fired the first time it could not prove our
// text was in the box -- including when it never had.

// Feed it nothing: an empty box from the very first sample never showed our
// text, so nothing was seen leaving it.
func TestK3g2_AnEmptyBoxFromTheStartIsUnknownNotTaken(t *testing.T) {
	nma5Window(t, 200*time.Millisecond)
	p, _, _ := proofPane(t)
	nma5Paint(p, "❯ ")
	if got := confirmSubmit(p, newPendingSubmit(nma5Body, "bracketed", ""), time.Now()); got != submitUnknown {
		t.Fatalf("an empty box that never held our text: outcome %d, want unknown", got)
	}
}

// Someone else's text the whole time is not ours leaving.
func TestK3g2_ABoxThatNeverShowedOurTextIsUnknown(t *testing.T) {
	nma5Window(t, 200*time.Millisecond)
	p, _, _ := proofPane(t)
	nma5Paint(p, "❯ half-typed note from the operator about lunch")
	if got := confirmSubmit(p, newPendingSubmit(nma5Body, "bracketed", ""), time.Now()); got != submitUnknown {
		t.Fatalf("a box holding only someone else's text: outcome %d, want unknown", got)
	}
}

// A collapsed placeholder whose line count is not ours is not our paste, so
// it is not evidence of ours, either there or gone.
func TestK3g2_APlaceholderWithAMismatchedCountIsUnknown(t *testing.T) {
	nma5Window(t, 200*time.Millisecond)
	p, _, _ := proofPane(t)
	body := longBody(40) // ours would read +39 lines
	nma5Paint(p, "❯ [Pasted text #1 +12 lines]")
	if got := confirmSubmit(p, newPendingSubmit(body, "bracketed", ""), time.Now()); got != submitUnknown {
		t.Fatalf("a placeholder with someone else's line count: outcome %d, want unknown", got)
	}
}

// The positive twin of the three above: seen, then gone, is taken.
func TestK3g2_SeenThenGoneIsTaken(t *testing.T) {
	nma5Window(t, time.Second)
	p, _, _ := proofPane(t)
	body := longBody(40)
	nma5Paint(p, "❯ [Pasted text #1 +39 lines]")
	go func() { time.Sleep(150 * time.Millisecond); nma5Paint(p, "❯ ") }()
	if got := confirmSubmit(p, newPendingSubmit(body, "bracketed", ""), time.Now()); got != submitTaken {
		t.Fatalf("our placeholder, then an empty box: outcome %d, want taken", got)
	}
}

// AC4: Claude cannot take an Enter and repaint in under 50 ms, so a
// confirmation that fast observed nothing. Even when the box clears at the
// very next sample after the sighting, the confirmation waits for a sample
// at or past the floor.
//
// The clear is tied to sample order, not a timer. A 5 ms timer raced the
// first sample, and on a loaded race runner it cleared the box mid-sample,
// before the sighting: outcome unknown. The first sample is slowed here to
// be that runner every time.
func TestK3g2_NoConfirmationBeforeTheFiftyMillisecondFloor(t *testing.T) {
	nma5Window(t, time.Second)
	p, _, _ := proofPane(t)
	nma5Paint(p, "❯ "+nma5Body)
	samples := 0
	setSampleMidpoint(t, p, func() {
		switch samples++; samples {
		case 1:
			time.Sleep(10 * time.Millisecond)
		case 2:
			nma5Paint(p, "❯ ")
		}
	})
	start := time.Now()
	if got := confirmSubmit(p, newPendingSubmit(nma5Body, "bracketed", ""), start); got != submitTaken {
		t.Fatalf("seen, then cleared: outcome %d, want taken", got)
	}
	if el := time.Since(start); el < 50*time.Millisecond {
		t.Fatalf("confirmed %s after the Enter; nothing real is faster than %s", el, 50*time.Millisecond)
	}
}

// keptAfter runs the send's own second on a pane that shows screen, and returns
// the record it leaves. onEnter is what the agent does at each Enter, the
// send's first one included.
func keptAfter(t *testing.T, body, screen string, window time.Duration, onEnter func(p *Pane, n int)) (*Pane, *boxText, func() int) {
	t.Helper()
	nma5Window(t, window)
	p, submits, events := proofPane(t)
	nma5Paint(p, screen)
	n := nma5Enters(t, submits, func(k int) { onEnter(p, k) })
	sendSubmitKey(p.emu, p.submitKey)
	v := confirmAndRetrySubmit(p, newPendingSubmit(body, "bracketed", ""))
	time.Sleep(100 * time.Millisecond)
	if got := repaintReports(events); len(got) != 0 {
		t.Fatalf("reported %+v while initech still goes on with it", got)
	}
	want := inTheBox
	if b := standing(p); b != nil && !b.seen {
		want = notSeenYet
	}
	return p, checkHeld(t, p, v, want), func() int { return int(n.Load()) }
}

func nothing(*Pane, int) {}

// AC2: an UNKNOWN outcome is held and presses nothing.
func TestK3g2_UnknownIsHeldAndPressesNothing(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		_, b, enters := keptAfter(t, nma5Body, "❯ ", 200*time.Millisecond, nothing)
		if b.seen || enters() != 1 {
			t.Fatalf("record %+v, %d Enters for an unknown outcome, want only the original 1", b, enters())
		}
	})
}

// The reason names what was not recognised, so a Claude that counts lines
// differently shows up in the event log rather than as a delivery.
func TestK3g2_AMismatchedPlaceholderIsNamedInTheReport(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		_, b, _ := keptAfter(t, longBody(40), "❯ [Pasted text #1 +12 lines]", 200*time.Millisecond, nothing)
		if !strings.Contains(b.claude.unsure, "line count") {
			t.Fatalf("kept %q, want the reason to name the line count", b.claude.unsure)
		}
	})
}

func TestK3g2_TheCouldNotConfirmReportKeepsTheVersionPairInTheLog(t *testing.T) {
	checkVersionsInEventLog(t, AgentEvent{
		Type: EventAgentStalled, Pane: "eng2",
		Detail: unconfirmedSubmitPrefix + "running 2.1.233, measured 2.1.240) after 1s (our text was never seen in the box), re-send it if the agent did not get it: hello",
	}, "2.1.240", "2.1.233")
}

// Seen, then the composer vanished (a redraw, a dialog, a crash screen): our
// text is not provably still there, so this is not "not taken" and gets no
// blind resend; it is not "taken" either, because no composer showed it gone.
func TestK3g2_SeenThenNoComposerIsUnknownAndPressesNothing(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		_, b, enters := keptAfter(t, nma5Body, "❯ "+nma5Body, 300*time.Millisecond, func(p *Pane, _ int) { nma5Repaint(p, "Loading conversation...") })
		if b.enters != 1 || enters() != 1 {
			t.Fatalf("sent %d Enters, counted %d, want only the original 1", enters(), b.enters)
		}
	})
}

// The resend's own watch counts too: held through the first window, the
// resend makes the composer vanish, and the record knows of both Enters.
func TestK3g2_AnUnknownAfterTheResendIsHeld(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		_, b, enters := keptAfter(t, nma5Body, "❯ "+nma5Body, 300*time.Millisecond, func(p *Pane, k int) {
			if k >= 2 {
				nma5Repaint(p, "Loading conversation...")
			}
		})
		if !b.seen || b.enters != 2 || enters() != 2 {
			t.Fatalf("sent %d Enters, record %+v, want 2 (the Enter and one resend)", enters(), b)
		}
	})
}

// A sample is one frame. Here a repaint lands inside the second sample,
// after its ❯ row was read and before the box is: the sample is stitched from
// our body's frame and a frame with no composer at all. Neither frame shows a
// composer without our text, so this must never read as taken. Measured
// before the stable-sample check, with the repaint left to timing: about 1
// run in 5 confirmed "taken". The hook makes the tear land every time.
//
// The window is the product's 1 s (ini-jyh3). An unknown outcome is decided
// only at the deadline, so this cell is bounded by a clock however it is
// written; at 300 ms a loaded host fitted fewer than the three samples (the
// sighting, the torn one, a whole one after it) the assertion needs.
func TestK3g2_ATornSampleDuringARepaintIsNotCountedAsTaken(t *testing.T) {
	nma5Window(t, time.Second)
	p, _, _ := proofPane(t)
	nma5Paint(p, "❯ "+nma5Body)
	samples := 0
	setSampleMidpoint(t, p, func() {
		if samples++; samples == 2 {
			nma5Paint(p, "Loading conversation...")
		}
	})
	if got := confirmSubmit(p, newPendingSubmit(nma5Body, "bracketed", ""), time.Now()); got != submitUnknown {
		t.Fatalf("a sample torn across a repaint: outcome %d, want unknown (never taken)", got)
	}
	if samples < 3 {
		t.Fatalf("only %d samples ran; the torn one must be followed by a whole one", samples)
	}
}

// The sighting reads the same places the belt does: when Claude's ❯ row has
// scrolled off a short pane under a long wrapped body, our text above the
// composer's bottom rule is still a sighting, and the box clearing after the
// Enter confirms it.
func TestK3g2_OurBodyAboveTheRuleWithThePromptScrolledOffIsASighting(t *testing.T) {
	nma5Window(t, time.Second)
	p, _, _ := proofPane(t)
	p.emu.Write([]byte(cg8yScrolledOffScreen(true)))
	if _, found := composerTail(p); found {
		t.Fatal("fixture invalid: a prompt glyph is on screen")
	}
	go func() { time.Sleep(150 * time.Millisecond); nma5Paint(p, "❯ ") }()
	if got := confirmSubmit(p, newPendingSubmit(cg8yBody, "bracketed", ""), time.Now()); got != submitTaken {
		t.Fatalf("our wrapped body above the rule, then a cleared box: outcome %d, want taken", got)
	}
}

// MEASURED on Claude 2.1.302 (eng2, this bead): the placeholder's +M is the
// number of newline characters in the paste. A 40-line body ending in a
// newline read "+40 lines", the same body without it "+39", and with two
// "+41". A message sent from a file usually ends in a newline, and "lines
// minus one" called every such placeholder someone else's.
func TestK3g2_APlaceholderForABodyEndingInANewlineIsOurs(t *testing.T) {
	nma5Window(t, time.Second)
	p, _, _ := proofPane(t)
	body := longBody(40) + "\n"
	nma5Paint(p, "❯ [Pasted text #1 +40 lines]")
	go func() { time.Sleep(150 * time.Millisecond); nma5Paint(p, "❯ ") }()
	if got := confirmSubmit(p, newPendingSubmit(body, "bracketed", ""), time.Now()); got != submitTaken {
		t.Fatalf("our placeholder (+40 for 40 newlines), then cleared: outcome %d, want taken", got)
	}
}

// The reason comes from what was seen during the window, not only the last
// sample: a mismatched placeholder that was submitted and cleared is still
// the explanation the operator needs.
func TestK3g2_AMismatchSeenEarlierIsTheReasonEvenAfterTheBoxClears(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		_, b, _ := keptAfter(t, longBody(40), "❯ [Pasted text #1 +12 lines]", 300*time.Millisecond, func(p *Pane, _ int) { nma5Repaint(p, "❯ ") })
		if why := b.claude.unsure; !strings.Contains(why, "+12") || !strings.Contains(why, "+39") {
			t.Fatalf("kept %q, want the reason naming +12 shown and +39 expected", why)
		}
	})
}

// Exact, not near: a placeholder one off ours either way is someone else's
// paste. A tolerance of one would also have hidden the trailing-newline
// miscount, which is exactly one off.
func TestK3g2_APlaceholderOneOffOurCountIsNotOurs(t *testing.T) {
	nma5Window(t, 200*time.Millisecond)
	body := longBody(40) // 39 newlines
	for _, shown := range []string{"+38", "+40"} {
		p, _, _ := proofPane(t)
		nma5Paint(p, "❯ [Pasted text #1 "+shown+" lines]")
		if got := confirmSubmit(p, newPendingSubmit(body, "bracketed", ""), time.Now()); got != submitUnknown {
			t.Fatalf("placeholder %s for a body with 39 newlines: outcome %d, want unknown", shown, got)
		}
	}
}
