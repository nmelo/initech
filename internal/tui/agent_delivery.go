package tui

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/clipperhouse/uax29/v2/graphemes"
)

const (
	codexUnreadable     = "Codex composer unreadable"
	codexReadBound      = 2 * time.Second
	codexStartupExpired = "Codex showed no composer during its first minute"
)

// Remember a composer observed either by a send or by a regular screen read.
func (p *Pane) agentFrameFrom(rows []string) agentFrame {
	r := p.agentReader()
	f := r.read(rows)
	if r == codexReader {
		if (f.dialogName == codexApproval || f.dialogName == codexHooksReview) && p.codexBoxPainted() {
			f = readCodexLiveBox(rows) // the menu's key row is part of a text in the box
		}
		if f.box || f.codexCut {
			p.codexBoxSeen.Store(true)
		}
		f = p.overCodexQuestion(f)
	}
	return f
}

// codexStillAfter is how long a Codex sends nothing before a row that could be a
// cut timer no longer counts as work. MEASURED on 0.177.3 at 24, 30 and 40
// columns: a working Codex draws every 1.1 seconds at the latest, one at rest not
// at all. Silence proves no free box: nothing is typed on it.
const codexStillAfter = 10 * time.Second

// stillFor reports that the pane has sent nothing for d.
func (p *Pane) stillFor(d time.Duration) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return time.Since(p.lastOutputTime) >= d
}

func (p *Pane) readAgentFrame() agentFrame {
	writes := p.writes.Load() // before the read: a later write makes it stale
	rows, _ := tryMessageRows(p)
	frame := p.agentFrameFrom(rows)
	frame.writes = writes
	frame.dialog = frame.asks(rows)
	return frame
}

// asksOnScreen reports a question open on rows, by the rule of the send path. An
// agent with a reader is asked there: with its input box drawn, the words of a
// question are a quoted one. screenShowsModal alone tells the two apart only on
// Claude's screen.
func (p *Pane) asksOnScreen(rows []string) bool {
	if p.agentReader() == noAgentReader {
		return screenShowsModal(rows)
	}
	return p.agentFrameFrom(rows).asks(rows)
}

// asks reports a question open on rows, which f was read from. A Codex whose
// timer a narrow pane cuts has its box: what it quotes above is no question.
func (f agentFrame) asks(rows []string) bool {
	return f.dialog || !f.box && !f.codexCut && screenShowsModal(rows)
}

// A send with a waiting caller can observe a repaint without accepting
// mail. The locked read refused before writing or queueing anything. Wait
// outside both sendMu and the typing FIFO so an urgent send can proceed.
func (p *Pane) waitForCodexComposer(text string, enter bool, o sendOrigin) SendVerdict {
	clock := p.holdClockOrReal()
	deadline := clock.Now().Add(codexReadBound)
	for {
		left := deadline.Sub(clock.Now())
		if left <= 0 {
			o.Unread = true // held: it goes in once the box can be read
			return p.deliverClean(text, enter, true, o)
		}
		select {
		case <-p.closingC():
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: "Codex pane closed"}
		case <-clock.After(min(left, 50*time.Millisecond)):
		}
		f := p.readAgentFrame()
		if f.box || f.dialog || p.dialogLatched() || p.IsSuspended() {
			// A fresh read under the send lock decides whether to type.
			v := p.deliverClean(text, enter, true, o)
			if v.Outcome != DeliveryNotDelivered || v.Reason != codexUnreadable {
				return v
			}
		}
	}
}

// heldWords end every answer about a message that waits untyped. No news is
// good news: only a message that fails is reported to its sender.
const heldWords = "nothing typed; it goes in when that ends. " + hearsOnly

// The promise in every held answer, in its two forms, and what stands in its
// place where no line reaches the sender (noLineBack).
const (
	hearsOnly = "You hear only if it fails; do not send it again"
	tellsOnly = " and tells you only if it fails; do not send it again"
	noLine    = "No line comes back to you, also if it fails: look at its pane before you send it again"
)

// noLineBack takes the promise out of an answer whose sender never hears of a late
// end. The panes of a serve daemon report to the event log of the connected
// initech alone, and a window has no pane for a sender on another machine.
func noLineBack(r ControlResp) ControlResp {
	r.Data = strings.Replace(r.Data, hearsOnly, noLine, 1)
	r.Data = strings.Replace(r.Data, tellsOnly, ". "+noLine, 1)
	return r
}

// holdAgentMessage returns the receipt and queue position from the same lock
// that appends the message. The native queue has already been typed.
func (p *Pane) holdAgentMessage(m QueuedMessage, f agentFrame, reason string) SendVerdict {
	defer p.heldChanged()
	p.mu.Lock()
	defer p.mu.Unlock()
	if limit := p.queueLimitLocked(m); limit != "" {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: queueRefusal(p.name, limit, sendAgainWhenTurnEnds)}
	}
	ahead := len(p.messageQueue) + f.native
	if m.HeldForDialog {
		LogInfo("inject", "deferred: modal open", "pane", p.name, "queued", ahead+1)
	}
	p.messageQueue = append(p.messageQueue, m)
	// Publish the hold before a drain or withdrawal can take the message.
	p.noteReceipt(m, ReceiptHeld)
	if m.HeldForDialog {
		name := ""
		if f.dialogName != "" {
			name = " (" + f.dialogName + ")"
		}
		return SendVerdict{Outcome: DeliveryHeld, Reason: fmt.Sprintf("held: %s is at a dialog%s, %d ahead, %s (receipt %s)", p.name, name, ahead, heldWords, m.Receipt)}
	}
	return SendVerdict{Outcome: DeliveryHeld, Reason: fmt.Sprintf("held for %s: %s, %d ahead, %s (receipt %s)", p.name, reason, ahead, heldWords, m.Receipt)}
}

func (p *Pane) agentSendLocked(text string, enter bool) SendVerdict {
	p.tendBoxTextLocked()
	f := p.readAgentFrame()
	p.mu.Lock()
	backlog := len(p.messageQueue) > 0 && !p.dnd
	waited, started := p.sendWaited, p.startedAt
	p.mu.Unlock()
	latched := p.dialogLatched()
	if waited && !p.sendAfter && p.agentReader() == codexReader && !f.box && !f.dialog && !latched && !p.inputWedged() {
		if p.codexBoxSeen.Load() {
			if !p.sendUnread {
				return SendVerdict{Outcome: DeliveryNotDelivered, Reason: codexUnreadable} // to waitForCodexComposer
			}
		} else if !started.IsZero() && time.Since(started) >= startupGateWindow {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: codexStartupExpired}
		}
	}
	// An empty composer during a Grok turn cannot distinguish a queued
	// message from a submission. Hold ordinary sends until idle too.
	workingSend := f.busy && !p.sendAfter && p.agentReader() != grokReader
	if workingSend && p.boxText == nil && !f.dialog && !latched && f.box && f.draft != "" {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: "cannot read an empty composer in the running task; use --after to hold the message"}
	}
	unsent, behind := p.boxText, p.mailBehindBox()
	steer := workingSend && f.box && f.draft == "" && !f.dialog && !behind
	if (!f.free() && !steer) || (backlog && !steer) || p.dialogLatched() || p.inputWedged() || unsent != nil {
		reason := "waiting for an empty input box"
		switch {
		case f.dialog || p.dialogLatched():
			reason = "a dialog is open"
		case unsent != nil:
			reason = "its box still holds an unsent message from " + senderName(unsent.msg.From)
		case p.inputWedged():
			reason = StuckInputDeferral
		case !f.box && p.codexBoxSeen.Load():
			reason = "its input box cannot be read just now"
		case f.busy:
			reason = "queued behind a running task"
		case backlog:
			reason = "waiting for earlier messages"
		}
		return p.holdAgentMessage(QueuedMessage{Message: p.beingSent(text, enter), Since: time.Now(), HeldForAgent: true, HeldForDialog: f.dialog || p.dialogLatched(), After: p.sendAfter, behindBox: unsent != nil || behind}, f, reason)
	}
	v := p.typeAgentMessage(text, enter, f)
	if v.Outcome == DeliveryDeferred {
		return p.holdAgentMessage(QueuedMessage{Message: p.beingSent(text, enter), Since: time.Now(), After: p.sendAfter}, f, StuckInputDeferral)
	}
	return v
}

func (p *Pane) unknownAgentSend(sent time.Time) SendVerdict {
	rows, _ := tryScreenRows(p)
	cols, height := p.emuSize()
	capture := writeInjectCapture(p.name, cols, height, rows)
	reason := withheldUnknownLine(p.name, sent)
	LogInfo("inject", "submit outcome UNKNOWN", "pane", p.name, "reason", reason, "capture", capture)
	return SendVerdict{Outcome: DeliveryUnconfirmed, Reason: reason}
}

// Measured on agy 1.5.30. Beyond either limit a paste becomes a numbered
// placeholder. Its count cannot distinguish our text from another draft.
const (
	agy1530PasteRunes = 1000
	agy1530PasteLines = 15
)

// A folded paste can sit beside a literal piece. Even an exact match after
// trimming spaces cannot prove ownership of the text behind that label.
var agyFoldedDraft = regexp.MustCompile(`\[Pasted text #\d+ (?:\d+ chars|\+\d+ lines)\]`)

// agyPasteBody frames one draft as adjacent literal pastes. Keep them in a
// single input item so the pane's writer cannot insert a key between them.
// A single grapheme that cannot fit has no safe split point.
func agyPasteBody(text string) []byte {
	var body []byte
	start, runes, lines := 0, 0, 1
	g := graphemes.FromString(text)
	for g.Next() {
		n := utf8.RuneCountInString(g.Value())
		if n > agy1530PasteRunes {
			return nil
		}
		newline := strings.HasSuffix(g.Value(), "\n")
		if runes+n > agy1530PasteRunes || (newline && lines == agy1530PasteLines) {
			body = append(body, bracketedBody(text[start:g.Start()])...)
			start, runes, lines = g.Start(), 0, 1
		}
		runes += n
		if newline {
			lines++
		}
	}
	if start == 0 {
		return bracketedBody(text)
	}
	return append(body, bracketedBody(text[start:])...)
}

// typeAgentMessage runs with sendMu held. A visible echo permits submission.
// Grok confirms by clearing that exact draft. Other readers also need
// evidence of a turn or a native queue entry. Codex can also confirm
// a running task from its timer when the user turn has scrolled away.
func (p *Pane) typeAgentMessage(text string, enter bool, before agentFrame) SendVerdict {
	text, _ = cleanMessage(text) // A suspended or restored queue can predate the send-side cleaner.
	if text == "" {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: "empty message"}
	}
	b := p.newBoxText(text, before, p.operatorKeys.Load())
	v := p.typeBoxText(b, text, enter, before)
	if enter && b.typed && (v.Outcome == DeliveryUnconfirmed || v.Outcome == DeliveryNotDelivered) {
		return p.keepBoxText(b)
	}
	return v
}

// typeBoxText types the text and watches it for about a second. A verdict of
// not delivered or unconfirmed with b.typed set is not the end of the text.
func (p *Pane) typeBoxText(b *boxText, text string, enter bool, before agentFrame) SendVerdict {
	r := p.agentReader()
	if r == grokReader {
		// Restored mail may predate the slash refusal.
		if why := p.slashPasteRefusal(text); why != "" {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: why}
		}
		if !before.free() {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: "Grok's input box was not empty before the paste"}
		}
	}
	start := time.Now()
	defer p.holdOperatorInput()()
	keys := p.operatorKeys.Load()
	b.keys = keys
	var body []byte
	idleAgy := r == agyReader && !before.busy
	if idleAgy {
		body = agyPasteBody(text)
		if body == nil {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("one character exceeds agy's paste limit of %d Unicode code points", agy1530PasteRunes)}
		}
	} else {
		body = bracketedBody(text)
	}
	b.split = bytes.Count(body, []byte("\x1b[200~")) > 1
	wrote := p.writeBody(body, "agent-bracketed")
	if wrote != childWritten {
		if wrote == childNotReached {
			return SendVerdict{Outcome: DeliveryDeferred, Reason: StuckInputDeferral}
		}
		// The rest of a stuck paste cannot be recalled: it goes in when the
		// agent reads again, and the text then stands in the box.
		b.typed = true
		return p.unknownAgentSend(start)
	}
	b.typed = true
	notePerfMarkerWritten(p, text)
	want, proofText := b.want, b.proof
	seenQueued := proofText.queueIndex(r, before.queued) != -1
	seenAbove := seenQueued || proofText.userTurn(r, before.transcript)
	wide := r.usesMessageRows() && hasWideGlyph(want)
	ours := func(f agentFrame) bool {
		held := b.holds(p, f)
		b.seen = b.seen || held
		return held
	}
	notSubmitted := func() SendVerdict {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text is in %s's box", p.name)}
	}
	state := before
	var beforeEnter agentFrame
	deadline := time.Now().Add(submitConfirmWindow)
	for {
		frame := p.readAgentFrame()
		if r == codexReader && frame.box {
			state = frame.codexPasteState(state)
		}
		changed := frame.box && frame.busy != before.busy
		if changed && r == grokReader {
			return notSubmitted()
		}
		if frame.box && !frame.dialog && !p.dialogLatched() && ours(frame) {
			if changed && (r != codexReader || (!frame.codexScrolled && !r.matchesUntakenDraft(frame.paddedRows, text))) {
				return p.unknownAgentSend(start)
			}
			// --after waits for idle before pasting. Once our draft
			// is in the box, submit it even if work has resumed.
			beforeEnter = frame
			seenQueued = seenQueued || proofText.queueIndex(r, frame.queued) != -1
			seenAbove = seenAbove || seenQueued || proofText.userTurn(r, frame.transcript)
			if !enter {
				return SendVerdict{Outcome: DeliveryDelivered}
			}
			pressed := p.enterBoxText(b, frame)
			if pressed == enterPressed {
				break
			}
			if pressed == enterMaybe || pressed == enterFailed {
				if r == grokReader && keys != p.operatorKeys.Load() {
					return notSubmitted()
				}
				return p.unknownAgentSend(start)
			}
			// The screen moved between the read and the key: read again.
		}
		if r == agyReader && frame.dialogName == agySlashMenu && frame.menuFilter == want && !before.busy && !p.dialogLatched() && !p.isClosing() {
			b.typed = false // the menu's own end: our text is taken out again
			return p.leaveAgyMenu(text, want, start)
		}
		if (changed && r != codexReader) || frame.dialog || p.isClosing() || !time.Now().Before(deadline) {
			if r == grokReader {
				return notSubmitted()
			}
			// No Enter went out. Report a retained draft only while the
			// same box still shows text and no operator key intervened.
			if wide && frame.box && frame.draft != "" && !frame.dialog && frame.busy == before.busy &&
				!p.dialogLatched() && !p.isClosing() && keys == p.operatorKeys.Load() &&
				(joinedEmoji(want) || r.outsideMargin(frame.paddedRows)) {
				return notSubmitted()
			}
			return p.unknownAgentSend(start)
		}
		time.Sleep(composerEchoPoll)
	}
	entered := time.Now()
	retried, waited := false, false
	deadline = entered.Add(submitConfirmWindow)
	proofLastSample := false
	fullLastSample := false
	nextToolLastSample := false
	// A scroll marker can authorize Enter on a known suffix, but the
	// timer proof requires the whole literal draft before that Enter.
	checkTimer := r == codexReader && !seenAbove && !strings.HasPrefix(want, "/") &&
		!beforeEnter.codexScrolled && r.matchesUntakenDraft(beforeEnter.paddedRows, text)
	takenLastSample := false
	for {
		f := p.readAgentFrame()
		if r == agyReader && f.box && f.draft == "" {
			if i := agyQueuedAppend(beforeEnter, f, proofText); i >= 0 {
				return SendVerdict{Outcome: DeliveryQueued, Reason: fmt.Sprintf("queued by %s: runs at the next step of its running task, %d ahead", p.name, i)}
			}
		}
		nextToolProof := false
		if r == codexReader && !seenQueued && f.box && f.draft == "" {
			if i := proofText.queueIndex(r, f.queued); i >= 0 {
				if !f.nextTool {
					return SendVerdict{Outcome: DeliveryQueued, Reason: fmt.Sprintf("queued by %s behind its running task, %d ahead", p.name, i)}
				}
				// The only change to this shelf must be our new, last slot.
				nextToolProof = f.nextToolAppend(beforeEnter, i)
				if nextToolProof && nextToolLastSample {
					return SendVerdict{Outcome: DeliveryQueued, Reason: fmt.Sprintf("queued by %s: runs at the next step of its running task, %d ahead", p.name, i+p.QueueLen())}
				}
			}
		}
		nextToolLastSample = nextToolProof
		proof := f.box && f.draft == ""
		if r == grokReader {
			proof = proof && !f.dialog && !p.dialogLatched()
		} else {
			proof = proof && !seenAbove && proofText.userTurn(r, f.transcript)
		}
		// After a task ends, a new complete user turn still proves
		// delivery. A clipped preview cannot establish it here.
		full := proof && state.busy && r == codexReader &&
			proofText.match(latestCodexTurn(f.transcript), false) == proofFull
		if full && fullLastSample && !f.busy {
			return SendVerdict{Outcome: DeliveryDelivered}
		}
		fullLastSample = full
		if proof && proofLastSample {
			if state.busy {
				if !f.busy || r == agyReader {
					return p.unknownAgentSend(start)
				}
				return SendVerdict{Outcome: DeliverySteered, Reason: fmt.Sprintf("steered into %s's running task", p.name)}
			}
			return SendVerdict{Outcome: DeliveryDelivered}
		}
		proofLastSample = proof
		taken := checkTimer && !retried && keys == p.operatorKeys.Load() && !p.dialogLatched() &&
			f.codexTookDraft(state, beforeEnter, time.Since(entered), nextToolProof, proofText)
		if taken && takenLastSample {
			if state.busy {
				return SendVerdict{Outcome: DeliverySteered, Reason: CodexTakenLine(p.name)}
			}
			return SendVerdict{Outcome: DeliveryDelivered}
		}
		takenLastSample = taken
		if !time.Now().Before(deadline) {
			// Grok never retries. Its unchanged draft proves the submit
			// failed even if the progress indicator appeared after Enter.
			if f.box && !f.dialog && !p.dialogLatched() && ours(f) {
				if r == codexReader {
					if keys != p.operatorKeys.Load() {
						return p.unknownAgentSend(start)
					}
					// A changed or hidden state does not grant a retry.
					if f.busy != state.busy {
						return notSubmitted()
					}
					if retried {
						return notSubmitted()
					}
					// As on Claude: no second Enter behind a command that the
					// agent may not have read yet.
					if strings.HasPrefix(want, "/") && !p.drewSince(b.lastEnter) {
						if waited {
							return notSubmitted()
						}
						waited, deadline = true, time.Now().Add(submitConfirmWindow)
						continue
					}
					switch pressed := p.enterBoxText(b, f); {
					case pressed == enterStale && time.Since(deadline) < submitConfirmWindow:
						time.Sleep(composerEchoPoll)
						continue
					case pressed != enterPressed:
						return p.unknownAgentSend(start)
					}
					retried = true
					deadline = time.Now().Add(submitConfirmWindow)
					continue
				}
				if r != grokReader && f.busy != before.busy {
					return p.unknownAgentSend(start)
				}
				return SendVerdict{Outcome: DeliveryNotDelivered, Reason: "Enter not taken; the text is still in the composer"}
			}
			return p.unknownAgentSend(start)
		}
		time.Sleep(composerEchoPoll)
	}
}

// enterResult is what became of an Enter meant for one frame.
type enterResult uint8

const (
	enterPressed enterResult = iota
	enterStale               // not pressed: the screen is no longer the one judged
	enterMaybe               // the write is stuck in the pane: it may still be read, so it counts
	enterFailed              // not pressed: a person's key, a dialog, a closed or stuck pane
)

// pressEnterOn presses Enter for the draft read in f, and only while f is
// still what the screen shows: a question that comes up in between must never
// get it. The check runs where the byte is written, after anything queued.
// Codex moves its idle screen all the time, so a stale frame is normal.
func (p *Pane) pressEnterOn(f agentFrame, keys uint64) enterResult {
	free := func() bool {
		return p.operatorKeys.Load() == keys && !p.dialogLatched() && !p.isClosing()
	}
	if !free() {
		return enterFailed
	}
	stale := false
	wrote, _ := p.writeInputItemWait(&inputItem{data: []byte("\r"), current: func() bool {
		// An Enter right behind replayed letters is taken as part of them
		// (replayCodexEnterGap): that also asks for another look, later.
		stale = p.outputPending.Load() || p.writes.Load() != f.writes || time.Now().Before(p.input.enterAfter)
		return !stale && free()
	}})
	switch {
	case wrote == childWritten:
		return enterPressed
	case wrote == childPartial:
		return enterMaybe
	case wrote == childNotReached && stale && free():
		return enterStale
	}
	return enterFailed
}

// agyMenuNotDelivered is the reason a send that opened agy's slash menu
// answers when the menu was closed and our text removed.
const agyMenuNotDelivered = "agy opened its slash menu and the highlighted command was not provably ours"

// leaveAgyMenu runs when our own typed text opened agy's slash menu in a box
// that read idle before typing (a steered send never comes here: Esc during a
// running turn cancels it). Enter is never pressed: the highlighted command
// is not provably ours. One Esc closes the menu, which leaves our text in the
// box; then, only if the box holds exactly that text, one Backspace per
// character typed removes it. A box read empty after that is not delivered;
// anything else is not known, with a capture, and no further key.
func (p *Pane) leaveAgyMenu(text, want string, start time.Time) SendVerdict {
	if wrote, _ := p.writeInputWait([]byte{0x1b}); wrote != childWritten {
		return p.unknownAgentSend(start)
	}
	f, ok := p.awaitAgentFrame(func(f agentFrame) bool { return !f.dialog && f.box })
	if !ok || f.busy || f.draft != want {
		return p.unknownAgentSend(start)
	}
	erase := bytes.Repeat([]byte{0x7f}, utf8.RuneCountInString(text))
	if wrote, _ := p.writeInputWait(erase); wrote != childWritten {
		return p.unknownAgentSend(start)
	}
	if _, ok := p.awaitAgentFrame(agentFrame.free); !ok {
		return p.unknownAgentSend(start)
	}
	LogInfo("inject", "agy slash menu closed and our text removed", "pane", p.name)
	return SendVerdict{Outcome: DeliveryNotDelivered, Reason: agyMenuNotDelivered}
}

// awaitAgentFrame reads the pane until a frame passes want, for at most
// submitConfirmWindow, and returns the last frame read.
func (p *Pane) awaitAgentFrame(want func(agentFrame) bool) (agentFrame, bool) {
	deadline := time.Now().Add(submitConfirmWindow)
	for {
		f := p.readAgentFrame()
		if want(f) {
			return f, true
		}
		if p.isClosing() || !time.Now().Before(deadline) {
			return f, false
		}
		time.Sleep(composerEchoPoll)
	}
}

// Family sequences, regional indicator pairs and skin tones can render
// differently across tools. Never guess at the missing parts of an echo.
func joinedEmoji(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return r == '\u200d' || (r >= '🇦' && r <= '🇿') || (r >= '🏻' && r <= '🏿')
	})
}

// Wraps split words or replace inter-word space with a row boundary.
func (f agentFrame) matchesDraft(text string) bool {
	if f.draftHidden > 0 {
		return f.draft != "" && matchesDisplayTail(f.draftRows, text)
	}
	return f.draft != "" && matchesDisplayRows(f.draftRows, text)
}

// drainAgentQueue picks the head only after the reader permits typing.
// Withdrawal and the transition to typing share mu. sendMu keeps a fresh
// sender from overtaking the head or modifying its composer during proof.
func (p *Pane) drainAgentQueue() {
	for {
		release := p.waitTypingHold()
		p.sendMu.Lock()
		endTurn := func() {
			p.sendMu.Unlock()
			release()
		}
		p.tendBoxTextLocked()
		f := p.readAgentFrame()
		if p.boxText != nil || !f.free() || p.dialogLatched() || p.inputWedged() {
			endTurn()
			return
		}
		p.mu.Lock()
		if !p.alive || p.suspended || p.dnd || len(p.messageQueue) == 0 || p.messageQueue[0].watchPending {
			p.mu.Unlock()
			endTurn()
			return
		}
		m := p.messageQueue[0]
		p.messageQueue = p.messageQueue[1:]
		p.heldTyping = &m
		p.agentReleaseDone = make(chan struct{})
		p.mu.Unlock()
		p.heldChanged()
		// Saving the typing state can take a filesystem round trip.
		// Recheck the composer before letting any bytes cross the PTY.
		f = p.readAgentFrame()
		p.mu.Lock()
		available := p.alive && !p.suspended && !p.dnd
		p.mu.Unlock()
		v := SendVerdict{Outcome: DeliveryDeferred}
		if available && f.free() && !p.dialogLatched() && !p.inputWedged() {
			v = p.typeAgentMessage(m.Text, m.Enter, f)
		}
		// Publish the verdict before waking withdrawals. A deferred write
		// leaves the receipt held and restores the queue under mu below.
		p.settleReceipt(m, v)
		p.mu.Lock()
		close(p.agentReleaseDone)
		p.agentReleaseDone = nil
		p.heldTyping = nil
		if v.Outcome == DeliveryDeferred {
			p.messageQueue = append([]QueuedMessage{m}, p.messageQueue...)
			p.mu.Unlock()
			p.heldChanged()
			endTurn()
			return
		}
		p.mu.Unlock()
		p.heldChanged()
		endTurn()
		if v.Outcome == DeliveryHeld {
			return // typed, and its text still stands in the box (boxText)
		}
		line := "delivered to " + p.name
		if v.Outcome != DeliveryDelivered {
			line = v.Reason
			if v.Outcome == DeliveryNotDelivered {
				line = sendFailureLine(p.name, v.Reason)
			}
		}
		// Only a failure is told to the sender. The event log has both.
		event := AgentEvent{Type: EventMessageSent, Pane: p.name, Detail: line, Time: time.Now()}
		if v.Outcome == DeliveryNotDelivered || v.Outcome == DeliveryUnconfirmed {
			event = m.lateEvent(p.name, line)
		}
		p.reportEvent(event)
		if v.Outcome != DeliveryDelivered || p.QueueLen() == 0 {
			return
		}
		time.Sleep(queueDrainInterval)
	}
}

// sameSender reports two stamps from one sender. The operator and a send
// from outside a pane are one person for a withdrawal: a receipt held before
// an upgrade was stamped as the operator, after it outside a pane (ini-slqv).
func sameSender(a, b string) bool {
	outside := func(s string) bool { return s == operatorSender || s == outsideSender }
	return a == b || (outside(a) && outside(b))
}

func (p *Pane) withdrawReceipt(id, from string) (string, error) {
	if strings.TrimSpace(id) == "" || strings.ContainsAny(id, "\r\n") {
		return "", fmt.Errorf("a withdrawal receipt is required on one line")
	}
	p.mu.Lock()
	// A write that never reaches the child restores this receipt to the queue.
	// Wait only for the writer of this receipt to decide its outcome.
	for p.heldTyping != nil && p.heldTyping.Receipt == id && p.agentReleaseDone != nil {
		done := p.agentReleaseDone
		p.mu.Unlock()
		<-done
		p.mu.Lock()
	}
	for i, m := range p.messageQueue {
		if m.Receipt != id {
			continue
		}
		if m.From != "" && !sameSender(m.From, from) {
			p.mu.Unlock()
			return "", fmt.Errorf("receipt %s belongs to another sender", id)
		}
		p.messageQueue = append(p.messageQueue[:i], p.messageQueue[i+1:]...)
		// A second withdrawal can run as soon as we release mu.
		p.noteReceipt(m, ReceiptWithdrawn)
		p.mu.Unlock()
		p.heldChanged()
		return "withdrawn: " + id, nil
	}
	p.mu.Unlock()
	r, ok := p.book().lookup(p.name, id)
	if !ok {
		return "", fmt.Errorf("unknown receipt %s", id)
	}
	if r.From != "" && !sameSender(r.From, from) {
		return "", fmt.Errorf("receipt %s belongs to another sender", id)
	}
	switch r.State {
	case ReceiptUnconfirmed, ReceiptUnchecked:
		return "", fmt.Errorf("receipt %s ended %s: %s; peek %s, cannot withdraw", id, r.State, r.Why, p.name)
	case ReceiptTyped:
		return "", fmt.Errorf("receipt %s was already typed, cannot withdraw", id)
	case ReceiptWithdrawn:
		return "", fmt.Errorf("receipt %s was already withdrawn", id)
	case ReceiptCleared:
		return "", fmt.Errorf("receipt %s: %s", id, r.clearedWords())
	case ReceiptDropped:
		return "", fmt.Errorf("not delivered: the release was refused (%s), nothing to withdraw", r.Why)
	case ReceiptHeld:
		if p.boxStands.Load() {
			return "", fmt.Errorf("receipt %s is in %s's box, not submitted yet; initech goes on with it, cannot withdraw", id, p.name)
		}
		return "", fmt.Errorf("receipt %s is being released, cannot withdraw", id)
	default:
		return "", fmt.Errorf("receipt %s delivery is unconfirmed, cannot withdraw", id)
	}
}

func newAgentReceipt() string { return rand.Text() }

func (p *Pane) receiptReply(id, from string) IPCResponse {
	line, err := p.withdrawReceipt(id, from)
	if err != nil {
		return IPCResponse{Error: err.Error()}
	}
	return IPCResponse{OK: true, Data: line, Delivery: "withdrawn"}
}

func (p *Pane) queueForWake(text string, enter bool, o sendOrigin) SendVerdict {
	m := waitingFrom(o.message(text, enter), time.Now())
	if p.agentReader() != noAgentReader {
		if p.agentReader() == codexReader {
			m.HeldForAgent, m.After = true, o.After
		}
		return p.holdAgentMessage(m, agentFrame{}, "waiting for the agent to wake")
	}
	why, receipt := p.enqueueReceipt(m, sendAgainWhenResumes)
	if why != "" {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: why}
	}
	// Delivered, as before, for the wake delivers it; the receipt tells a
	// drain re-sending it that it is held again (ini-yjcy).
	return SendVerdict{Outcome: DeliveryDelivered, Receipt: receipt}
}
