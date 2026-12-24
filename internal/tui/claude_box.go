package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nmelo/initech/internal/config"
)

// Claude's text in the box. The record is the one the other agents have
// (boxText): it owns every Enter after the send's own second, and every end.
// pendingSubmit is the send's own first second and, for the record, the proof
// that a Claude box holds our text (provesSubmit, stuckBodyProven).

// frame reads the pane the way this record's proof needs it.
func (b *boxText) frame(p *Pane) agentFrame {
	if b.claude == nil {
		return p.readAgentFrame()
	}
	f := agentFrame{writes: p.writes.Load()} // before the read: a later write makes it stale
	rows, ok := tryScreenRows(p)
	if !ok || len(rows) == 0 {
		return f
	}
	f.screen, f.dialog = rows, screenShowsModal(rows)
	if shape, _ := submitFrameRows(rows); f.dialog || shape != wholeBox {
		return f
	}
	f.box = true
	if cols, _ := p.emuSize(); submitHasDraft(rows, cols) {
		f.draft, _ = submitBox(rows)
	}
	return f
}

// claudeHolds reports whether f's box holds our text and nothing else. The
// second proof is for a tile that shows only a part of the text: it counts only
// once an Enter of ours went out, because the send had proven the whole then.
func (b *boxText) claudeHolds(p *Pane, f agentFrame) bool {
	if f.screen == nil || f.dialog || p.dialogLatched() || p.operatorKeys.Load() != b.keys {
		return false
	}
	// A label does not say whose text it stands for: it is ours only in a box
	// that was read empty before the paste.
	if collapsedPaste.MatchString(f.draft) && !b.before.free() && !b.ownLabel(f.draft) {
		return false
	}
	return b.claude.provesSubmit(p, f.screen, false) || b.enters > 0 && stuckBodyProven(p, b.claude)
}

// ownLabel is the one other way for a label to be ours: we typed before Claude had
// drawn its box, no person ever pressed a key in this pane, and the label came into
// a box that had been read empty since. One that stands in the first box we read
// can be an older draft that a resumed Claude brought back, with the same count
// when it is a note of our own. A label without a number tells nothing.
func (b *boxText) ownLabel(draft string) bool {
	m := collapsedPaste.FindStringSubmatch(draft)
	return m != nil && m[1] != "" && b.undrawn && b.emptied && b.keys == 0
}

// writtenPrefix bounds the text compared with an entry of the conversation file,
// which is kept only up to maxContentLen.
const writtenPrefix = 2000

// writtenBy reports that Claude's conversation file has our text as a turn of a
// person, written after we began to type it. A resumed history keeps its times, so
// an older message with the same words is none. An entry that has left the ring, a
// text taken in the middle of a turn and a command are not found: no proof.
func (ps *pendingSubmit) writtenBy(p *Pane) bool {
	want := ps.bodyFlat
	if len(want) > writtenPrefix {
		want = want[:writtenPrefix] // bytes: half a letter at its end is found as well
	}
	if want == "" {
		return false
	}
	for _, e := range p.RecentEntries() {
		if e.Type != "user" || e.Sidechain || e.CompactSummary || !e.Timestamp.After(ps.madeAt) {
			continue
		}
		have := stripSpace(e.Content)
		// A few letters stand in many messages: they have to be all of it.
		if have == want || utf8.RuneCountInString(want) >= minProvenRunes && strings.Contains(have, want) {
			return true
		}
	}
	return false
}

// wordsOn reports our whole text anywhere on a screen, without spaces.
func (ps *pendingSubmit) wordsOn(rows []string) bool {
	return ps.bodyFlat != "" && strings.Contains(stripSpace(strings.Join(rows, "")), ps.bodyFlat)
}

// noBoxOn reports a screen that was read and shows neither a box, nor a part of
// one, nor a dialog.
func noBoxOn(rows []string) bool {
	_, _, prompt := composerTailFromRows(rows)
	_, scrolled := scrolledBoxFirstRow(rows)
	return len(rows) > 0 && !prompt && !scrolled && !screenShowsModal(rows)
}

// holdsByHand is holdsExactly for an Enter that somebody asks for. On Claude a
// text shown whole must then be ours to the last space and line break, however
// short it is: the proof of the automatic Enter forgives those. Of a folded or
// a scrolled one there is no more to compare than that proof does.
func (b *boxText) holdsByHand(p *Pane, f agentFrame) bool {
	if b.claude == nil {
		return b.holdsExactly(p, f)
	}
	if f.screen == nil || f.dialog || p.dialogLatched() || p.operatorKeys.Load() != b.keys {
		return false
	}
	if _, scrolled := submitBox(f.screen); scrolled || f.draft != "" && collapsedPaste.FindString(f.draft) == f.draft {
		return b.claudeHolds(p, f)
	}
	top, bottom, ok := lowestComposerFrame(f.screen)
	if !ok {
		return false
	}
	lines, ok := claudeBoxLines(f.screen, top, bottom)
	return ok && (noAgentReader.matchesUntakenDraft(lines, b.text) ||
		noAgentReader.matchesUntakenDraft(lines, strings.TrimSpace(b.text)))
}

// turnShown reports our text as a turn of the conversation or in the agent's
// own queue.
func (b *boxText) turnShown(p *Pane, f agentFrame) bool {
	if b.claude != nil {
		return f.box && bodyShownAbove(f.screen, b.claude)
	}
	r := p.agentReader()
	return b.proof.userTurn(r, f.transcript) || b.proof.queueIndex(r, f.queued) != -1
}

// noteBlind lets later mail pass a Claude text whose Enter is out while no box
// can be read. Such a message mostly went in, and a Claude Code that draws its
// box in a way initech does not know would otherwise take one message in five
// minutes. The record stays: its sender still hears of it, and a box that shows
// up again stops the mail behind it. With no Enter out the text does stand in
// the box, and the mail waits. It also waits in the first minute of a pane: a
// waking Claude ignores the Enter and draws the text only later, and a second
// message in the record's place would leave the first one there for good.
func (p *Pane) noteBlind(b *boxText, f agentFrame, now time.Time) {
	if b.claude == nil || b.left || f.screen == nil {
		return // a look that failed says nothing about the box
	}
	p.mu.Lock()
	started := p.startedAt
	p.mu.Unlock()
	if f.box || f.dialog || p.dialogLatched() || p.inputWedged() {
		b.boxAt, b.blind = now, false
	} else if b.enters > 0 && now.Sub(later(b.lastEnter, b.boxAt)) >= boxEnterGap && now.Sub(started) >= startupGateWindow {
		b.blind = true
	}
	p.boxWaits.Store(!b.blind)
}

// replaced reports a Claude box that held our text and now holds another one:
// Claude puts a stashed draft back, or offers a next message. Only a box that
// shows no part of ours counts.
func (b *boxText) replaced(p *Pane, f agentFrame) bool {
	if b.claude == nil || !b.seen && !b.moved || !f.box || f.draft == "" {
		return false
	}
	if strings.Contains(stripSpace(f.draft), b.claude.bodyFlat) {
		return false // whole in the box, also when it is too short for the proofs below
	}
	tail, _, _ := composerTailFromRows(f.screen)
	return !boxRunIsOurs(p, b.claude) && !composerHoldsOurBody(p, tail, b.claude)
}

// pressClaudeEnter presses the pane's submit key for the draft read in f, and
// only while f is still what the screen shows.
func (p *Pane) pressClaudeEnter(f agentFrame, keys uint64) enterResult {
	// Never into a dialog: checked at the moment of pressing.
	if paneHasModal(p) {
		return enterFailed
	}
	// An operator paste or stream key must not slip between the last edit
	// check and responseLoop queueing the encoded Enter.
	defer p.holdOperatorInput()()
	if p.operatorKeys.Load() != keys || p.isClosing() {
		return enterFailed
	}
	if p.outputPending.Load() || p.writes.Load() != f.writes {
		return enterStale
	}
	sendSubmitKey(p.emu, p.submitKey)
	p.awaitEncodedInput()
	return enterPressed
}

// newClaudeBoxText is the record for the text a Claude send has typed.
func (p *Pane) newClaudeBoxText(ps *pendingSubmit) *boxText {
	b := &boxText{
		msg: waitingFrom(p.beingSent(ps.text, true), time.Now()), text: ps.text, claude: ps,
		keys: ps.keysBeforePaste.Load(), typed: true,
		seen: ps.echoed && !ps.boxOnly || ps.seenInBox, enters: ps.enters, lastEnter: ps.enteredAt, unread: true,
	}
	if rows := ps.screenBefore; rows != nil {
		b.turnBefore = bodyShownAbove(rows, ps)
		p.mu.Lock()
		b.undrawn = noBoxOn(rows) && time.Since(p.startedAt) < startupGateWindow
		p.mu.Unlock()
		shape, _ := submitFrameRows(rows)
		b.before.box = shape == wholeBox
		b.unread = !b.before.box
		if cols, _ := p.emuSize(); submitHasDraft(rows, cols) {
			b.before.draft, _ = submitBox(rows)
		}
	}
	return b
}

// keepClaudeText is the end of a Claude send that could not confirm its text.
// initech goes on with it, except where it could never prove it: under
// minProvenRunes the words may be a person's own, or Claude's suggestion.
func (p *Pane) keepClaudeText(ps *pendingSubmit) SendVerdict {
	b := p.newClaudeBoxText(ps)
	if utf8.RuneCountInString(ps.bodyFlat) >= minProvenRunes {
		return p.keepBoxText(b)
	}
	p.mu.Lock()
	b.kept = !p.sendWaited // nobody hears the answer of held mail
	p.mu.Unlock()
	f := b.frame(p)
	switch {
	case b.keys != p.operatorKeys.Load():
		return p.endBoxText(b, p.typedAfterVerdict())
	case b.enters > 0 && !b.holdsByHand(p, f):
		return p.endBoxText(b, SendVerdict{Outcome: DeliveryUnconfirmed, Reason: withheldUnknownLine(p.name, b.msg.Arrived)})
	}
	v := SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: too short to prove it is ours; your text is in %s's box, peek %s", p.name, p.name)}
	p.setBoxText(b)
	p.leaveBoxText(b, v.Reason)
	return v
}

// reportClaudeEnd reports a failed end with what the event log needs when a
// new Claude Code draws its box in another way: what was not recognised, and
// the version it was measured against. The sender's line stays as it is.
func (p *Pane) reportClaudeEnd(ps *pendingSubmit, ev AgentEvent) {
	why := ps.unsure
	if rows, ok := tryScreenRows(p); ok && len(rows) > 0 && p.IsAlive() {
		tail, _, _ := composerTailFromRows(rows)
		if m := placeholderMismatch(tail, ps); m != "" {
			why = m
		}
	}
	if why != "" {
		why = "; " + why
	}
	probe := p.claudeVersion
	if probe == nil {
		probe = sessionClaudeVersion
	}
	// The lookup may not hold up the send lock or the maintenance tick.
	events, quit, sink := p.eventCh, p.eventQuit, p.reportSink.Load()
	probe.report(func(versions string) {
		// First in the line: the event log cuts it at the window's edge.
		ev.Detail = "(" + versions + why + ") " + ev.Detail
		deliverReport(events, quit, sink, ev)
	})
}

// holdBehindBox keeps a message for a Claude pane while the box still holds a
// text initech goes on with, while a wake still types the mail that caused it,
// or while mail waits that was sent behind either.
func (p *Pane) holdBehindBox(text string, enter bool) (SendVerdict, bool) {
	if p.byHand {
		return SendVerdict{}, false // a person's paste is typing: it never waits
	}
	b := p.boxText
	blocked := b != nil && p.boxWaits.Load()
	p.mu.Lock()
	draining := p.redelivering != nil && p.redelivering.Message == p.sending
	woke := p.heldTyping != nil && p.sending != nil && p.heldTyping.Message == p.sending // the wake types it now
	waking := !woke && (len(p.heldInHand) > 0 || p.heldTyping != nil)
	p.mu.Unlock()
	if !blocked && !waking && (draining || woke || !p.mailBehindBox()) {
		return SendVerdict{}, false
	}
	if m, ok := p.takeRedelivery(); ok {
		p.requeueFront(m)
		return SendVerdict{Outcome: DeliveryDeferred, Receipt: m.Receipt}, true
	}
	reason := "waiting for earlier messages"
	if blocked {
		reason = "its box still holds an unsent message from " + senderName(b.msg.From)
	}
	return p.holdAgentMessage(QueuedMessage{Message: p.beingSent(text, enter), Since: time.Now(), behindBox: true}, agentFrame{}, reason), true
}

// keepsBoxText reports a pane whose sends leave a record. OpenCode checks its
// own box, and a raw pane has none that is read.
func (p *Pane) keepsBoxText() bool {
	return p.agentReader() != noAgentReader || p.typesClaudeStyle()
}

// typesClaudeStyle reports a pane that gets a bracketed paste checked in
// Claude's box.
func (p *Pane) typesClaudeStyle() bool {
	return p.agentReader() == noAgentReader && !p.noBracketedPaste && p.AgentType() != config.AgentTypeOpenCode
}

// moveBoxText hands a Claude text to the pane's successor: a resumed Claude
// Code session keeps its draft (ini-w6kr). Not on the caller's goroutine: a
// send that is ending can still hold the old pane.
func (p *Pane) moveBoxText(to *Pane) {
	p.sendMu.Lock()
	b := p.boxText
	if b == nil || b.claude == nil {
		p.sendMu.Unlock()
		return
	}
	if to == nil || p.operatorKeys.Load() != b.keys {
		// The new pane cannot tell of keys typed into this one.
		p.endBoxText(b, boxClosedVerdict(p, b))
		p.sendMu.Unlock()
		return
	}
	p.setBoxText(nil)
	p.sendMu.Unlock()

	to.sendMu.Lock()
	defer to.sendMu.Unlock()
	if to.boxText != nil || to.operatorKeys.Load() != 0 {
		to.endBoxText(b, boxClosedVerdict(p, b))
		return
	}
	// It has to be seen again there before an Enter, and a box that stays
	// without it for ten seconds ends it (tendBoxTextLocked).
	b.known, b.seen, b.moved, b.gone = b.seen || b.known, false, true, time.Time{}
	b.keys, b.oursReads, b.emptyReads, b.blind, b.emptied = 0, 0, 0, false, false
	b.unread = true // the new pane shows the history of a resumed conversation
	b.waitSince, b.boxAt = time.Now(), time.Now()
	b.claude.keysBeforePaste.Store(0)
	to.setBoxText(b)
	LogInfo("inject", "unsent text carried to the replacement pane", "pane", to.name, "receipt", b.msg.Receipt)
}

// endRemovedBoxText ends the record of an agent that is removed. It takes the
// send lock, so never on the main goroutine itself.
func (p *Pane) endRemovedBoxText() {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if b := p.boxText; b != nil {
		p.endBoxText(b, SendVerdict{Outcome: DeliveryUnconfirmed, Reason: fmt.Sprintf("not submitted so far, and %s was removed: it may or may not have arrived", p.name)})
	}
	mail := p.mailbox()
	mail.mu.Lock()
	clear(mail.by)
	mail.mu.Unlock()
	p.heldChanged()
}
