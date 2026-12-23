package tui

// DELIBERATELY UNTAGGED, and NOT because another platform runs these: as of
// ini-ibsm macOS is the only tested platform, so a !windows tag would cost no
// CI run today. It is untagged because os.Pipe and the emulator are portable
// and no cell here touches a tty -- a build constraint that nothing requires
// is a false statement about where the code works, and it hides the file from
// the cross-platform census that would otherwise notice the asymmetry. If a
// platform leg ever returns, these run unchanged.

// What a repainted composer PROVES (ini-vpwg repair, eng1 on eng2's design).
//
// Every cell here is a defect that was reproduced against the landed code
// before it was fixed. The design's shape -- arm on withhold, resolve on
// output, three branches, submit-only-never-body -- is eng2's and unchanged;
// these are repairs to the PROOF.

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
)

// proofPane builds a pane whose composer and submit channel a test can watch.
// The submit channel carries a POSITIVE CONTROL requirement: a cell asserting
// "no submit happened" is worthless unless the same instrument is shown to see
// a submit when one does happen (eng2's double-delivery test survived its
// mutant for want of exactly this, on a canonical-mode tty).
func proofPane(t *testing.T) (*Pane, <-chan []byte, <-chan AgentEvent) {
	t.Helper()
	shortSubmitDelays(t)
	return proofPaneSized(t, 120, 40)
}

// proofPaneSized is proofPane at a given screen size, for a fixture that
// must sit at the pane's real bottom edge (ini-jpal). The emulator is set
// before the drain starts, so nothing replaces it under the drain's reads.
func proofPaneSized(t *testing.T, cols, rows int) (*Pane, <-chan []byte, <-chan AgentEvent) {
	t.Helper()
	p, _ := paneWithPipe(t)
	p.name = "eng2"
	p.alive = true
	p.emu = vt.NewSafeEmulator(cols, rows)
	events := make(chan AgentEvent, 8)
	p.eventCh = events
	p.claudeVersion = measuredOnlyVersionProbe()

	submits := make(chan []byte, 8)
	drainDone := make(chan struct{})
	t.Cleanup(func() {
		close(drainDone)
		// The drain may be parked in emu.Read: end that read too, so the
		// drain never outlives the test (a synctest bubble fails a test that
		// leaves one behind, ini-8yrl).
		if w, ok := p.emu.InputPipe().(*io.PipeWriter); ok {
			w.CloseWithError(io.EOF)
		}
	})
	go func() {
		buf := make([]byte, 4096)
		for {
			select {
			case <-drainDone:
				return
			default:
			}
			// awaitEncodedInput writes nil after Enter. As in responseLoop,
			// the next pipe read blocks until another write or cleanup.
			n, err := p.emu.Read(buf)
			if n > 0 {
				select {
				case submits <- append([]byte(nil), buf[:n]...):
				case <-drainDone:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return p, submits, events
}

func longBody(lines int) string {
	var b []string
	for i := 0; i < lines; i++ {
		b = append(b, "line number "+strings.Repeat("x", 40))
	}
	return strings.Join(b, "\n")
}

// TestProof_CollapsedPasteIsOurs is finding 1. Claude COLLAPSES a large paste,
// so our text is nowhere on the tail row; the landed proof read that as
// "somebody else's" and surfaced EVERY long message.
//
// The count is the measured convention: a 60-line body renders "+59 lines".
func TestProof_CollapsedPasteIsOurs(t *testing.T) {
	p, submits, _ := proofPane(t)
	body := longBody(60)
	armWithheld(p, body)

	p.emu.Write([]byte(proofScreen("❯ [Pasted text #1 +59 lines]")))
	lookAtBox(p, 2)

	if keys := (&e1Rig{p: p, submits: submits}).keys(t); keys != "\r" {
		t.Fatal("our own paste, collapsed by Claude, was not recognised as ours.\n\n" +
			"Every message past the collapse threshold takes the surface path and is " +
			"never delivered -- which is most of what this fleet sends.")
	}
}

// TestProof_CollapsedPasteOfAnotherSizeIsNotOurs keeps the corroboration
// honest: the placeholder proves A paste landed, the count proves it was OURS.
func TestProof_CollapsedPasteOfAnotherSizeIsNotOurs(t *testing.T) {
	p, submits, events := proofPane(t)
	armWithheld(p, longBody(60))

	// Somebody else's much larger paste is sitting in the composer.
	p.emu.Write([]byte(proofScreen("❯ [Pasted text #2 +400 lines]")))
	lookAtBox(p, 2)

	if b := (&e1Rig{p: p, submits: submits}).keys(t); b != "" {
		t.Fatalf("submitted (%q) into a composer holding a paste of a different size", b)
	}
	assertSurfaced(t, p, events)
}

// TestProof_ShortFinalLineDoesNotForgeASubmit is finding 2, in the shape eng2
// narrowed it to: the trigger is a short FINAL LINE, not a short message, and
// fleet messages routinely end with a short sign-off on its own line.
func TestProof_ShortFinalLineDoesNotForgeASubmit(t *testing.T) {
	p, submits, events := proofPane(t)
	armWithheld(p, "here is the long body of the message\nthanks")

	// The operator is typing their own line, which happens to contain "thanks".
	p.emu.Write([]byte(proofScreen("❯ no thanks, I will do it myself")))
	lookAtBox(p, 2)

	if b := (&e1Rig{p: p, submits: submits}).keys(t); b != "" {
		t.Fatalf("FORGED SUBMIT (%q): the operator's half-written line was sent because "+
			"it contained our short final line. That is the harm the belt exists to "+
			"prevent, produced by the fix for a dropped message.", b)
	}
	assertSurfaced(t, p, events)
}

// TestProof_ShortFinalLineAloneIsNotProof REPLACES a cell that asserted the
// opposite, and the replacement is the finding (eng2, against 1529dca).
//
// That cell required the composer to hold our short final line and NOTHING
// else, and called the result delivery. But our own paste of "thanks" and the
// operator typing "thanks" are byte-identical on that row -- strictness is not
// disambiguation. The old cell was passing on an assumption, so it had to be
// replaced rather than softened: with only six runes of our body visible there
// is no proof available, and the honest act is to surface.
func TestProof_ShortFinalLineAloneIsNotProof(t *testing.T) {
	p, submits, events := proofPane(t)
	armWithheld(p, "here is the long body of the message\nthanks")

	p.emu.Write([]byte(proofScreen("❯ thanks"))) // could be ours; could be the operator's

	lookAtBox(p, 2)
	if b := (&e1Rig{p: p, submits: submits}).keys(t); b != "" {
		t.Fatalf("FORGED SUBMIT (%q). The belt withheld because it suspected a DIALOG "+
			"swallowed our paste, so this is the belt answering a picker on the "+
			"operator's behalf with whatever short word was on the row.", b)
	}
	assertSurfaced(t, p, events)
}

// TestProof_TheWholeBodyOnScreenIsProof is the other half, and the reason the
// fix is multi-row corroboration rather than refusing short final lines: when
// the composer shows enough of our body, a coincidence stops being a plausible
// explanation and the message is delivered.
func TestProof_TheWholeBodyOnScreenIsProof(t *testing.T) {
	p, submits, _ := proofPane(t)
	armWithheld(p, "here is the long body of the message\nthanks")

	// Claude puts the first line on the prompt row and the rest beneath it.
	p.emu.Write([]byte(proofScreen("❯ here is the long body of the message\r\nthanks")))

	lookAtBox(p, 2)
	if keys := (&e1Rig{p: p, submits: submits}).keys(t); keys != "\r" {
		t.Fatal("a composer visibly holding our entire body was not accepted as proof; " +
			"corroborating more than one row is what makes short sign-offs deliverable " +
			"at all, and without it every such message surfaces")
	}
}

// TestProof_ABodyTooShortToProveSurfaces is super's fallback: where there is
// no evidence to corroborate WITH -- a body that is just "ok" -- multi-row
// proof degrades silently back into the assumption. That case surfaces, at
// once, and no automatic Enter ever follows.
func TestProof_ABodyTooShortToProveSurfaces(t *testing.T) {
	p, submits, events := proofPane(t)
	p.emu.Write([]byte(proofScreen("❯ ok")))
	armWithheld(p, "ok")
	toldFailed(t, events, "not submitted: too short to prove it is ours")
	ageBox(p, time.Minute)
	drew(p)
	lookAtBox(p, 3)
	if b := (&e1Rig{p: p, submits: submits}).keys(t); b != "" {
		t.Fatalf("submitted (%q) on a two-rune body: there is nothing on that screen "+
			"that our paste can produce and the operator cannot", b)
	}
}

// TestProof_RequiresTheTransition pins that a placeholder already present when
// we withheld is not evidence of our paste.
func TestProof_RequiresTheTransition(t *testing.T) {
	p, submits, _ := proofPane(t)
	// The placeholder was ALREADY there when we withheld.
	keepText(p, newPendingSubmit(longBody(60), "bracketed", "[Pasted text #1 +59 lines]"))

	p.emu.Write([]byte(proofScreen("❯ [Pasted text #1 +59 lines]")))
	lookAtBox(p, 2)

	if b := (&e1Rig{p: p, submits: submits}).keys(t); b != "" {
		t.Fatalf("submitted (%q) on a composer that never changed; a leftover placeholder "+
			"is not evidence that OUR paste landed", b)
	}
}

// TestProof_HeldSendLockDefersRatherThanStalling is finding 3's decision: the
// retry takes sendMu across check AND write, and uses TryLock so a busy sender
// defers the retry instead of stalling the readLoop.
func TestProof_HeldSendLockDefersRatherThanStalling(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, submits, _ := proofPane(t)
		body := longBody(60)
		armWithheld(p, body)
		p.emu.Write([]byte(proofScreen("❯ [Pasted text #1 +59 lines]")))

		p.sendMu.Lock() // a concurrent sender is mid-paste
		done := make(chan struct{})
		go func() { p.tendBoxText(); close(done) }()

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			p.sendMu.Unlock()
			t.Fatal("the retry BLOCKED on sendMu from the readLoop path; that stalls the " +
				"emulator feed and freezes the pane's rendering for as long as a sender holds " +
				"the lock")
		}
		select {
		case b := <-submits:
			p.sendMu.Unlock()
			t.Fatalf("submitted (%q) while another sender held sendMu -- the submit can land "+
				"inside somebody else's half-written body", string(b))
		case <-time.After(300 * time.Millisecond):
		}

		// POSITIVE CONTROL: the same instrument must see a submit once the lock is
		// free, or "no submit" above proves nothing about the code.
		p.sendMu.Unlock()
		lookAtBox(p, 2)
		select {
		case <-submits:
		case <-time.After(2 * time.Second):
			t.Fatal("instrument check failed: no submit was seen even with the lock free, so " +
				"the absence assertions above measured nothing")
		}
	})
}

// assertSurfaced: initech keeps looking for the whole wait, and then tells the
// sender that the text was not submitted.
func assertSurfaced(t *testing.T, p *Pane, events <-chan AgentEvent) {
	t.Helper()
	if standing(p) == nil {
		t.Fatal("the text was given up before its wait was over")
	}
	ageBox(p, emptyBoxHoldBound)
	lookAtBox(p, 1)
	toldFailed(t, events, "not submitted")
}

// TestProof_QuietPaneStillResolves is finding 4 (eng2, against their own
// code): the hole is only visible when the pane says nothing at all.
//
// It drives t.modalMaintenance, not a look directly. The claim is "a quiet
// pane resolves", which is false unless the look is actually WIRED to a tick
// that runs without output.
func TestProof_QuietPaneStillResolves(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, submits, events := proofPane(t)
		tui := &TUI{panes: []PaneView{p}, quitCh: make(chan struct{})}
		armWithheld(p, longBody(60))
		tick := func() {
			tui.modalMaintenance(time.Now())
			time.Sleep(2 * boxTendGap) // the bubble's clock: the look runs beside the tick
		}
		// The pane produces NO output from here on. Not one byte.
		tick()
		time.Sleep(emptyBoxHoldBound - time.Second)
		tick()
		if standing(p) == nil || len(repaintReports(events)) != 0 {
			t.Fatal("resolved before its bound")
		}
		time.Sleep(time.Second)
		tick()
		toldFailed(t, events, "not submitted")
		if keys := (&e1Rig{p: p, submits: submits}).keys(t); strings.ContainsAny(keys, "\r\n") {
			t.Fatalf("submitted into a quiet pane: %q", keys)
		}
	})
}

// TestProof_OneMessageIsResolvedOnce: the tick and the pane's output both look
// at one text. It gets one Enter, and no report that it failed.
func TestProof_OneMessageIsResolvedOnce(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, submits, events := proofPane(t)
		tui := &TUI{panes: []PaneView{p}, quitCh: make(chan struct{})}
		armWithheld(p, longBody(60))
		p.emu.Write([]byte(proofScreen("❯ [Pasted text #1 +59 lines]")))
		for range 5 {
			tui.modalMaintenance(time.Now())
			p.startBoxTend()
			time.Sleep(time.Second)
		}
		if keys := (&e1Rig{p: p, submits: submits}).keys(t); keys != "\r" {
			t.Fatalf("keys %q, want one Enter", keys)
		}
		if got := repaintReports(events); len(got) != 0 {
			t.Fatalf("reported %+v", got)
		}
	})
}

// TestProof_EvidenceBelowThePromptRowCounts is what makes the multi-row read
// load-bearing rather than decorative.
//
// Claude puts the first line of a body on the prompt row and the rest beneath
// it, so a body that opens with a short line -- a greeting, a name, a bead id
// -- has almost none of its evidence on that row. Reading one row would
// surface it; reading the block proves it. Every other delivery cell here
// would pass with the block reader gutted, because their first line is long
// enough on its own.
func TestProof_EvidenceBelowThePromptRowCounts(t *testing.T) {
	p, submits, _ := proofPane(t)
	armWithheld(p, "hi\nhere is the long body of the message")

	p.emu.Write([]byte(proofScreen("❯ hi\r\nhere is the long body of the message")))

	lookAtBox(p, 2)
	if keys := (&e1Rig{p: p, submits: submits}).keys(t); keys != "\r" {
		t.Fatal("a body whose evidence sits BELOW the prompt row was not proven; any " +
			"message opening with a short line is undeliverable when only one row is read")
	}
}

// TestProof_AWrappedLineIsStillOurLine pins why the rows are joined with no
// separator: wrapping splits a line across rows without inserting anything, so
// concatenating rebuilds it. Joining with a newline would break every message
// containing a line longer than the pane is wide -- paths, URLs, commands.
func TestProof_AWrappedLineIsStillOurLine(t *testing.T) {
	p, submits, _ := proofPane(t)
	long := "/Users/nmelo/Desktop/Projects/initech/" + strings.Repeat("deep-path-segment/", 12)
	armWithheld(p, long)

	p.emu.Write([]byte(proofScreen("❯ " + long))) // 120-column pane: this wraps

	lookAtBox(p, 2)
	if keys := (&e1Rig{p: p, submits: submits}).keys(t); keys != "\r" {
		t.Fatal("a line that WRAPPED was not recognised as ours; the composer is showing " +
			"our text and the proof cannot see it because the rows were rejoined wrong")
	}
}

// TestProof_ALineThatWrapsOnASpaceIsStillOurLine is eng2's finding against
// bc92fdb, and it is the one wrap that the no-separator join does NOT survive.
//
// Wrapping splits a line without inserting anything -- true -- but composerBlock
// must TrimSpace every row, because RowText pads to the pane width. When the
// split lands exactly on a space, the trim then DELETES a character the wrap
// left in place, and concatenation no longer rebuilds the line. Mid-word wraps
// are unaffected, which is why every other cell here passes.
//
// It fails safe, and it still had to be fixed: provenRunes is all-or-nothing
// per line, so a SINGLE-LINE body that wraps this way proves zero runes and
// surfaces -- telling the operator a message was not delivered while it sits
// plainly on their screen. They re-send, and the agent now has it twice. One
// long line, far under the collapse threshold, is most of what this fleet
// sends; the messages in this review are that shape.
func TestProof_ALineThatWrapsOnASpaceIsStillOurLine(t *testing.T) {
	// The pane is 120 columns and the prompt takes two, so the 119th rune of
	// the body lands at the wrap boundary. Put the space there.
	body := strings.Repeat("a", 118) + " tail-words-after-the-wrap"
	for _, pad := range []int{0, 1} { // straddle any off-by-one in the wrap
		p, submits, _ := proofPane(t)
		b := strings.Repeat("a", 118+pad) + " tail-words-after-the-wrap"
		if pad == 0 {
			b = body
		}
		armWithheld(p, b)
		p.emu.Write([]byte(proofScreen("❯ " + b)))

		lookAtBox(p, 2)
		if keys := (&e1Rig{p: p, submits: submits}).keys(t); keys != "\r" {
			t.Fatalf("a single-line body that wrapped ON A SPACE (pad %d) proved nothing, "+
				"so the operator is told a message failed while it is visibly in the "+
				"composer -- and a re-send delivers it twice", pad)
		}
	}
}
