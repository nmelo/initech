package tui

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// The text in the box: a message initech typed into a Codex, Grok or agy pane
// and has not yet seen leave the input box. A send watches its text for about
// a second. An agent can draw it later than that, ignore the Enter, or show
// only a label for it, and then the message stood there unsent with nobody
// left who knew whose it was. The record keeps that knowledge until the text
// is seen to leave the box, and it is the one owner of every later Enter.

const (
	// boxEnters is the most Enters one text gets, the send's own included.
	boxEnters = 3
	// boxEnterGap is the least time between an Enter and the next one after
	// the send's own second is over. The first can have brought up a dialog
	// that is not drawn yet.
	boxEnterGap = 10 * time.Second
	// boxTendGap spaces the looks at a pane that prints all the time, and
	// with that the two reads in a row that every decision needs.
	boxTendGap = 100 * time.Millisecond
)

// boxText is the record. Guarded by the pane's sendMu.
type boxText struct {
	msg        QueuedMessage // exact text, sender, receipt and time
	want       string        // the text as a box shows it whole
	proof      messageProof
	keys       uint64     // the count of people's keys before the paste
	before     agentFrame // the box before the paste
	turnBefore bool       // the same text was already up as a turn or queue entry

	typed     bool // the whole paste reached the pane
	split     bool // typed as several pastes: no one label can stand for it
	seen      bool // the box held exactly our text at some read
	enters    int
	lastEnter time.Time
	left      bool // given up with the text in the box: only a key by hand from here

	oursReads  int // reads in a row that showed exactly our text
	emptyReads int // reads in a row that showed an empty box
	waitSince  time.Time
	dialogFrom time.Time
}

// codexFoldedDraft is the label Codex 0.177.3 shows for a paste above 1,000
// characters. MEASURED: it counts code points, line breaks included.
var codexFoldedDraft = regexp.MustCompile(`^\[Pasted Content (\d+) chars\]$`)

// foldLabel is the label the agent shows for this text, and whether the draft
// is a label at all. The label does not say whose text it stands for: it is
// ours only alone, with exactly our count, in a box that was empty before.
func (r agentReader) foldLabel(draft, text string) (ours, folded bool) {
	switch r {
	case codexReader:
		return draft == fmt.Sprintf("[Pasted Content %d chars]", utf8.RuneCountInString(text)), codexFoldedDraft.MatchString(draft)
	case grokReader:
		// Grok counts a final newline as a terminator. A second one still
		// represents an empty line in the paste.
		lines := 1 + strings.Count(strings.TrimSuffix(text, "\n"), "\n")
		return draft == fmt.Sprintf("[Pasted: %d lines]", lines), strings.HasPrefix(draft, "[Pasted: ")
	case agyReader:
		label, found := agyFoldedDraft.FindString(draft), agyFoldedDraft.MatchString(draft)
		if !found || label != draft {
			return false, found
		}
		return strings.HasSuffix(draft, fmt.Sprintf(" +%d lines]", strings.Count(text, "\n")+1)) ||
			strings.HasSuffix(draft, fmt.Sprintf(" %d chars]", utf8.RuneCountInString(text))), true
	}
	return false, false
}

// holds reports whether f's box holds exactly our text and nothing else.
func (b *boxText) holds(p *Pane, f agentFrame) bool {
	r, text := p.agentReader(), b.msg.Text
	if !f.box || f.draft == "" || p.operatorKeys.Load() != b.keys {
		return false
	}
	emptyBefore := b.before.box && b.before.draft == ""
	if ours, folded := r.foldLabel(f.draft, text); folded {
		return ours && emptyBefore && !b.split && f.draftHidden == 0 && len(f.visibleRows) == 1
	}
	// A scrolled box shows only the end of a text.
	if (f.codexScrolled || r == grokReader && f.draftHidden > 0) &&
		(!emptyBefore || utf8.RuneCountInString(strings.Join(f.draftRows, "")) < 12) {
		return false
	}
	if r.usesMessageRows() && hasWideGlyph(b.want) {
		if f.codexScrolled || f.draftHidden > 0 {
			return matchesRowTail(f.paddedRows, b.want, r.matchesUntakenDraft)
		}
		// A literal Grok draft shows the final blank row. The
		// exact wide-cell matcher needs its matching line break.
		if r == grokReader && strings.HasSuffix(text, "\n") {
			return r.matchesUntakenDraft(f.paddedRows, text)
		}
		return r.matchesUntakenDraft(f.paddedRows, b.want)
	}
	if f.codexScrolled {
		return matchesDisplayTail(f.draftRows, b.want)
	}
	return f.matchesDraft(b.want)
}

// holdsExactly is holds for every Enter after the send's own second, and for
// one by hand: by then a person may have changed a space or a line in a text
// shown whole, which the send's own look right behind its paste forgives.
func (b *boxText) holdsExactly(p *Pane, f agentFrame) bool {
	r := p.agentReader()
	if !b.holds(p, f) {
		return false
	}
	if _, folded := r.foldLabel(f.draft, b.msg.Text); folded || f.codexScrolled || f.draftHidden > 0 {
		return true
	}
	return r.matchesUntakenDraft(f.paddedRows, b.msg.Text) || r.matchesUntakenDraft(f.paddedRows, b.want)
}

// newBoxText starts the record for the text a send is about to type.
// The caller holds sendMu.
func (p *Pane) newBoxText(text string, before agentFrame, keys uint64) *boxText {
	r := p.agentReader()
	want := strings.TrimSpace(text)
	b := &boxText{want: want, proof: newMessageProof(want), keys: keys, before: before}
	b.turnBefore = b.proof.queueIndex(r, before.queued) != -1 || b.proof.userTurn(r, before.transcript)
	p.mu.Lock()
	b.msg = QueuedMessage{Enter: true, From: p.sendFrom, Receipt: p.sendReceipt, Time: time.Now()}
	if p.heldTyping != nil {
		b.msg = *p.heldTyping // a drain is typing it
	}
	p.mu.Unlock()
	b.msg.Text = text
	return b
}

// enterBoxText presses one Enter for the record, on the frame it was proven in.
func (p *Pane) enterBoxText(b *boxText, f agentFrame) enterResult {
	result := p.pressEnterOn(f, b.keys)
	if result == enterPressed {
		b.enters++
		b.lastEnter = time.Now()
		b.oursReads, b.emptyReads = 0, 0
	}
	return result
}

// keepBoxText is the end of a send that could not confirm its text: initech
// still means to submit it and says so. It never says "not submitted" while it
// may yet press Enter, because the sender would then send it again.
func (p *Pane) keepBoxText(b *boxText) SendVerdict {
	if p.operatorKeys.Load() != b.keys {
		return p.endBoxText(b, p.typedAfterVerdict())
	}
	mintReceipt(&b.msg)
	b.waitSince = time.Now()
	p.boxText = b
	p.boxStands.Store(true)
	p.noteReceipt(b.msg, ReceiptHeld)
	if b.seen {
		return SendVerdict{Outcome: DeliveryHeld, Receipt: b.msg.Receipt, Reason: fmt.Sprintf("held: your text is in %s's box, not submitted yet; initech submits it and tells you; do not send it again (receipt %s)", p.name, b.msg.Receipt)}
	}
	return SendVerdict{Outcome: DeliveryHeld, Receipt: b.msg.Receipt, Reason: fmt.Sprintf("held: typed to %s, not seen yet; initech keeps looking and tells you; do not send it again (receipt %s)", p.name, b.msg.Receipt)}
}

func (p *Pane) typedAfterVerdict() SendVerdict {
	return SendVerdict{Outcome: DeliveryUnconfirmed, Reason: fmt.Sprintf("someone typed in %s's box after your text; initech will not submit it, and it may have gone in with theirs: peek before you send it again", p.name)}
}

// endBoxText ends the record with what became of the text.
func (p *Pane) endBoxText(b *boxText, v SendVerdict) SendVerdict {
	if p.boxText == b {
		p.boxText = nil
		p.boxStands.Store(false)
	}
	if b.msg.Receipt != "" && !b.left {
		p.settleReceipt(b.msg, v)
	}
	LogInfo("inject", "text in the box ended", "pane", p.name, "receipt", b.msg.Receipt, "outcome", v.Outcome,
		"reason", v.Reason, "enters", b.enters, "seen", b.seen, "waited", time.Since(b.msg.Time).Round(time.Second))
	return v
}

// startBoxTend looks at the text in the box on its own goroutine, one at a
// time. Called on the pane's output and on the maintenance tick; it is one
// atomic load on a pane with no such text.
func (p *Pane) startBoxTend() {
	if !p.boxStands.Load() || !p.boxTending.CompareAndSwap(false, true) {
		return
	}
	run := func() {
		defer p.boxTending.Store(false)
		time.Sleep(boxTendGap) // output comes in bursts: one look for all of it
		p.tendBoxText()
	}
	if p.safeGo != nil {
		p.safeGo(run)
	} else {
		go run()
	}
}

// tendBoxText takes one look, and lets waiting mail in when the text is gone.
// A send in progress looks for itself, so it is never waited for.
func (p *Pane) tendBoxText() {
	if !p.sendMu.TryLock() {
		return
	}
	p.tendBoxTextLocked()
	gone := p.boxText == nil
	p.sendMu.Unlock()
	if gone && p.QueueLen() > 0 {
		p.startModalDrain()
	}
}

// tendBoxTextLocked judges the record on one fresh read of the screen. It
// presses at most one Enter and never waits for its effect.
func (p *Pane) tendBoxTextLocked() {
	b := p.boxText
	if b == nil {
		return
	}
	now := time.Now()
	if p.isClosing() || !p.IsAlive() {
		p.endBoxText(b, p.boxGoneVerdict(b))
		return
	}
	if p.operatorKeys.Load() != b.keys {
		p.endBoxText(b, p.typedAfterVerdict())
		return
	}
	f := p.readAgentFrame()
	if f.dialog || p.dialogLatched() {
		b.oursReads, b.emptyReads = 0, 0
		if b.dialogFrom.IsZero() {
			b.dialogFrom = now
		}
		if now.Sub(b.dialogFrom) >= heldMessageDeadline {
			p.giveUpBoxText(b)
		}
		return
	}
	if !b.dialogFrom.IsZero() { // the wait starts again when a dialog closes
		b.dialogFrom, b.waitSince = time.Time{}, now
	}
	r := p.agentReader()
	if !b.turnBefore && (b.proof.userTurn(r, f.transcript) || b.proof.queueIndex(r, f.queued) != -1) {
		p.endBoxText(b, SendVerdict{Outcome: DeliveryDelivered})
		return
	}
	switch {
	case b.holdsExactly(p, f):
		b.seen = true
		b.emptyReads = 0
		if b.left || now.Sub(b.lastEnter) < boxEnterGap || r == grokReader && f.busy {
			b.oursReads = 0
			break
		}
		b.oursReads++
		if b.oursReads < 2 {
			break
		}
		if b.enters >= boxEnters {
			p.giveUpBoxText(b)
			return
		}
		p.enterBoxText(b, f)
	case f.box && f.draft == "":
		b.oursReads = 0
		b.emptyReads++
		if b.emptyReads < 2 || !b.seen {
			break // never seen: it may still be drawn, for the whole wait
		}
		p.endBoxText(b, p.boxGoneVerdict(b))
		return
	default:
		b.oursReads, b.emptyReads = 0, 0
	}
	if !b.left && now.Sub(b.waitSince) >= emptyBoxHoldBound {
		p.giveUpBoxText(b)
	}
}

// boxGoneVerdict is the end of a text that is no longer in the box. Every
// Enter was pressed only on a frame that held exactly our text.
func (p *Pane) boxGoneVerdict(b *boxText) SendVerdict {
	switch {
	case p.isClosing() || !p.IsAlive():
		if b.enters == 0 && b.seen {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: %s ended with your text in its box", p.name)}
		}
	case b.enters > 0:
		return SendVerdict{Outcome: DeliveryDelivered}
	}
	return SendVerdict{Outcome: DeliveryUnconfirmed, Reason: withheldUnknownLine(p.name, b.msg.Time)}
}

// giveUpBoxText stops every automatic Enter. A text still proven in the box
// keeps its record, so that its sender may press the key by hand.
func (p *Pane) giveUpBoxText(b *boxText) {
	switch {
	case b.holdsExactly(p, p.readAgentFrame()):
		if !b.left {
			p.settleReceipt(b.msg, SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text is in %s's box", p.name)})
			LogInfo("inject", "text left in the box", "pane", p.name, "receipt", b.msg.Receipt, "enters", b.enters)
			b.left = true
			p.boxStands.Store(true)
		}
	case b.enters == 0 && !b.seen:
		p.endBoxText(b, SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text never showed in %s's box; send it again", p.name)})
	default:
		p.endBoxText(b, SendVerdict{Outcome: DeliveryUnconfirmed, Reason: withheldUnknownLine(p.name, b.msg.Time)})
	}
}

func senderName(from string) string {
	if from == "" {
		return "an unnamed sender"
	}
	return from
}
