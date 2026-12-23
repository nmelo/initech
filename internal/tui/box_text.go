package tui

import (
	"fmt"
	"regexp"
	"slices"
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
	// boxSilentWait is how long an agent may draw nothing after an Enter
	// before its sender is told that the text still stands there.
	boxSilentWait = time.Minute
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

	kept      bool // the send answered "held": its sender is owed the end
	told      bool // and has been given it
	typed     bool // the whole paste reached the pane
	split     bool // typed as several pastes: no one label can stand for it
	seen      bool // the box held exactly our text at some read
	enters    int
	lastEnter time.Time
	left      bool // given up while the text may stand in the box: only a key by hand from here

	oursReads  int       // reads in a row that showed exactly our text
	emptyReads int       // reads in a row that showed an empty box
	countedAt  time.Time // the last read that counted for either
	waitSince  time.Time
	dialogFrom time.Time
	stuck      bool // the pane was not reading at the last look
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
	if (f.codexScrolled || f.draftHidden > 0) &&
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

// count adds a read to n, one of the two counters above. A send, a drain and
// the tick can all look in the same instant: that is one read, not a row.
func (b *boxText) count(n *int, now time.Time) {
	if *n > 0 && now.Sub(b.countedAt) < boxTendGap {
		return
	}
	*n++
	b.countedAt = now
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
	if result == enterPressed || result == enterMaybe {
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
	b.kept = true
	p.boxText = b
	p.boxStands.Store(true)
	p.noteReceipt(b.msg, ReceiptHeld)
	return p.heldBoxVerdict(b)
}

// heldBoxVerdict is what a sender hears while initech goes on with his text.
func (p *Pane) heldBoxVerdict(b *boxText) SendVerdict {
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
	switch {
	case b.left && v.Outcome == DeliveryDelivered:
		p.correctBoxSender(b, v)
	case !b.left:
		if b.msg.Receipt != "" {
			p.settleReceipt(b.msg, v)
		}
		p.tellBoxSender(b, v)
	}
	LogInfo("inject", "text in the box ended", "pane", p.name, "receipt", b.msg.Receipt, "outcome", v.Outcome,
		"reason", v.Reason, "enters", b.enters, "seen", b.seen, "waited", time.Since(b.msg.Time).Round(time.Second))
	return v
}

// lineAboutAnEnd is initech's own line that tells a sender, or super for him,
// what became of a message (tellBoxSender, tellLateEnd).
var lineAboutAnEnd = regexp.MustCompile(`^\[from initech\] (for [^:]+: )?your message to `)

// tellBoxSender gives the sender the one line it was promised with "held".
// What a send answered itself is never said again here.
func (p *Pane) tellBoxSender(b *boxText, v SendVerdict) {
	if !b.kept || b.told {
		return
	}
	b.told = true
	what := v.Reason
	if v.Outcome == DeliveryDelivered {
		what = "went in at " + time.Now().Format("15:04")
	}
	p.noteTold(b.msg.From, b.msg.Receipt)
	line := fmt.Sprintf("your message to %s%s: %s", p.name, receiptLine(b.msg.Receipt), what)
	deliverReport(p.eventCh, p.eventQuit, p.reportSink.Load(), b.msg.lateEvent(p.name, line, v.Outcome == DeliveryDelivered))
}

// endClosedBoxText ends the record with its pane: a stop, a restart, a
// suspend, a clear. Nobody looks at that pane again. The caller holds sendMu.
func (p *Pane) endClosedBoxText() {
	if b := p.boxText; b != nil {
		p.endBoxText(b, boxClosedVerdict(p, b))
	}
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
	if p.InDND() {
		// No key of ours goes in, and the wait stands still.
		b.oursReads, b.emptyReads, b.waitSince = 0, 0, now
		if !b.dialogFrom.IsZero() {
			b.dialogFrom = now
		}
		return
	}
	f := p.readAgentFrame()
	if stuck := p.inputWedged(); stuck || b.stuck {
		b.stuck = stuck
		if b.enters > 0 {
			b.lastEnter = now // the agent reads a stuck Enter only when it wakes
		}
	}
	// A pane that does not read its input may still hold part of the paste or
	// an Enter in its queue. It waits like a dialog.
	if f.dialog || p.dialogLatched() || p.inputWedged() {
		b.oursReads, b.emptyReads = 0, 0
		if b.dialogFrom.IsZero() {
			b.dialogFrom = now
		}
		if !b.left && now.Sub(b.dialogFrom) >= heldMessageDeadline {
			p.giveUpBoxText(b)
		}
		return
	}
	if !b.dialogFrom.IsZero() { // the wait starts again when a dialog closes
		b.dialogFrom, b.waitSince = time.Time{}, now
	}
	r := p.agentReader()
	if f.busy && !(f.box && f.draft == "") {
		b.waitSince = now // a text in the box may only be waiting for the turn
	}
	// Before any Enter a turn with these words is an older one come into view.
	if b.enters > 0 && !b.turnBefore && (b.proof.userTurn(r, f.transcript) || b.proof.queueIndex(r, f.queued) != -1) {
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
		b.count(&b.oursReads, now)
		if b.oursReads < 2 {
			break
		}
		if b.enters > 0 && !p.drewSince(b.lastEnter) {
			// A frozen agent takes a key and reads it when it wakes. It must
			// not find a second one behind it, which could answer whatever
			// the first brought up.
			if now.Sub(b.lastEnter) >= boxSilentWait {
				p.leaveBoxText(b, fmt.Sprintf("not submitted so far: your text is still in %[1]s's box and %[1]s has drawn nothing since Enter was pressed. Do not send it again; press Enter: initech keystroke %[1]s enter", p.name))
			}
			return
		}
		if b.enters >= boxEnters {
			p.giveUpBoxText(b)
			return
		}
		p.enterBoxText(b, f)
	case f.box && f.draft == "":
		b.oursReads = 0
		b.count(&b.emptyReads, now)
		if b.emptyReads < 2 || !b.seen && !b.left {
			break // never seen: it may still be drawn, for the whole wait
		}
		p.endBoxText(b, p.boxGoneVerdict(b))
		return
	default:
		b.oursReads, b.emptyReads = 0, 0
	}
	if b.emptyReads == 1 {
		return // one empty look can be a repaint: never the last word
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
		return boxClosedVerdict(p, b)
	case b.enters == 0 && b.seen:
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text left %s's box without an Enter; send it again", p.name)}
	case b.enters > 0:
		return SendVerdict{Outcome: DeliveryDelivered}
	}
	return SendVerdict{Outcome: DeliveryUnconfirmed, Reason: withheldUnknownLine(p.name, b.msg.Time)}
}

// boxClosedVerdict is the end of a text whose pane ended with it.
func boxClosedVerdict(p *Pane, b *boxText) SendVerdict {
	if b.enters == 0 && b.seen {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: %s ended with your text in its box; send it again", p.name)}
	}
	return SendVerdict{Outcome: DeliveryUnconfirmed, Reason: withheldUnknownLine(p.name, b.msg.Time)}
}

// giveUpBoxText stops every automatic Enter and says where the text is. While
// it may still stand in the box as ours the record stays, so that its sender
// can press the key by hand. "Send it again" is said only of a box that was
// read empty: anything in it may be the text, and somebody may submit it.
func (p *Pane) giveUpBoxText(b *boxText) {
	leave := func(why string) { p.leaveBoxText(b, "not submitted: "+why) }
	f := p.readAgentFrame()
	blocked := f.dialog || p.dialogLatched() || p.inputWedged()
	switch {
	case !blocked && b.holdsExactly(p, f):
		leave(fmt.Sprintf("your text is in %s's box", p.name))
	case b.enters > 0:
		p.endBoxText(b, SendVerdict{Outcome: DeliveryUnconfirmed, Reason: withheldUnknownLine(p.name, b.msg.Time)})
	case p.inputWedged():
		leave(fmt.Sprintf("%s is not reading its input; your text may show in its box when it does; peek before you send it again", p.name))
	case blocked:
		leave(fmt.Sprintf("%s is at a dialog over your text; peek before you send it again", p.name))
	case f.box && f.draft == "":
		p.endBoxText(b, SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text never showed in %s's box; send it again", p.name)})
	default:
		p.endBoxText(b, SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: %s's box holds text initech cannot prove is yours; peek before you send it again", p.name)})
	}
}

// leaveBoxText ends every automatic Enter with the text in the box, and tells
// the sender. The record stays: he can press the key, and if an Enter is out,
// the agent may still take it. The receipt then says "not known", not "no".
func (p *Pane) leaveBoxText(b *boxText, why string) {
	v := SendVerdict{Outcome: DeliveryNotDelivered, Reason: why}
	if b.enters > 0 {
		v.Outcome = DeliveryUnconfirmed
	}
	p.settleReceipt(b.msg, v)
	p.tellBoxSender(b, v)
	b.left = true
	LogInfo("inject", "text left in the box", "pane", p.name, "receipt", b.msg.Receipt, "enters", b.enters, "reason", why)
}

// correctBoxSender follows a "not submitted" with the one line that takes it
// back: an Enter that was out, or the sender's own, went in after all. It goes
// where the first line went.
func (p *Pane) correctBoxSender(b *boxText, v SendVerdict) {
	p.settleReceipt(b.msg, v)
	p.mu.Lock()
	if m := p.lastSent[b.msg.From]; m != nil && m.receipt == b.msg.Receipt {
		m.told = false // the same words again are "already submitted" once
	}
	p.mu.Unlock()
	line := fmt.Sprintf("your message to %s%s did go in, at %s", p.name, receiptLine(b.msg.Receipt), time.Now().Format("15:04"))
	ev := b.msg.lateEvent(p.name, line, true)
	if ev.End == endGood {
		ev.End = endCorrected
	}
	if b.msg.From == initechSender && lineAboutAnEnd.MatchString(b.msg.Text) {
		return
	}
	deliverReport(p.eventCh, p.eventQuit, p.reportSink.Load(), ev)
}

// drewSince reports whether the agent has printed anything that was read
// after at. What it says does not matter: it is alive.
func (p *Pane) drewSince(at time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastOutputTime.After(at)
}

// interruptedLocked records an interrupt written to the pane: what the box and
// the agent hold is no longer what the send left. The caller holds sendMu.
func (p *Pane) interruptedLocked() {
	p.operatorKeys.Add(1)
	if b := p.boxText; b != nil {
		p.endBoxText(b, SendVerdict{Outcome: DeliveryUnconfirmed, Reason: fmt.Sprintf("%s was interrupted after your text was typed; initech will not submit it: peek before you send it again", p.name)})
	}
}

func senderName(from string) string {
	if from == "" {
		return "an unnamed sender"
	}
	return from
}

// mailBehindBox reports held mail that was sent behind a text in the box.
func (p *Pane) mailBehindBox() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.messageQueue, func(m QueuedMessage) bool { return m.behindBox })
}

// lateEvent is the event that tells m's late end in line. Every late end is
// made here, so that who hears of it is decided once: a watch's line is told
// by the watch itself, from its receipt, and a line that is itself about an
// end makes no other.
func (m QueuedMessage) lateEvent(pane, line string, good bool) AgentEvent {
	ev := AgentEvent{Type: EventMessageSent, Pane: pane, Detail: line, From: m.From, ToSender: line, Time: time.Now(), End: endFailed}
	switch {
	case len(m.WatchIDs) > 0:
		ev.ToSender, ev.End = "", notLate
	case good:
		ev.End = endGood
	case m.From == initechSender && lineAboutAnEnd.MatchString(m.Text):
		ev.End = endQuiet
	}
	return ev
}
