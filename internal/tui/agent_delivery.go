package tui

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"regexp"
	"strings"
	"sync"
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
	if r == codexReader && f.box {
		p.codexBoxSeen.Store(true)
	}
	return f
}

func (p *Pane) readAgentFrame() agentFrame {
	rows, _ := tryMessageRows(p)
	frame := p.agentFrameFrom(rows)
	if !frame.box && screenShowsModal(rows) {
		frame.dialog = true
	}
	return frame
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
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("%s for %s", codexUnreadable, codexReadBound)}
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
	mintReceipt(&m) // a re-sent message keeps its own (ini-yjcy)
	p.messageQueue = append(p.messageQueue, m)
	// Publish the hold before a drain or withdrawal can take the message.
	p.noteReceipt(m, ReceiptHeld)
	if m.HeldForDialog {
		name := f.dialogName
		if name == "" {
			name = "modal open"
		}
		return SendVerdict{Outcome: DeliveryHeld, Reason: fmt.Sprintf("held: %s is at a dialog (%s), %d ahead (receipt %s)", p.name, name, ahead, m.Receipt)}
	}
	return SendVerdict{Outcome: DeliveryHeld, Reason: fmt.Sprintf("held for %s: %s, %d ahead (receipt %s)", p.name, reason, ahead, m.Receipt)}
}

func (p *Pane) agentSendLocked(text string, enter bool) SendVerdict {
	f := p.readAgentFrame()
	p.mu.Lock()
	from, backlog := p.sendFrom, len(p.messageQueue) > 0 && !p.dnd
	waited, started := p.sendWaited, p.startedAt
	p.mu.Unlock()
	latched := p.dialogLatched()
	if waited && !p.sendAfter && p.agentReader() == codexReader && !f.box && !f.dialog && !latched && !p.inputWedged() {
		if p.codexBoxSeen.Load() {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: codexUnreadable}
		}
		if !started.IsZero() && time.Since(started) >= startupGateWindow {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: codexStartupExpired}
		}
	}
	// An empty composer during a Grok turn cannot distinguish a queued
	// message from a submission. Hold ordinary sends until idle too.
	workingSend := f.busy && !p.sendAfter && p.agentReader() != grokReader
	if workingSend && !f.dialog && !latched && (!f.box || f.draft != "") {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: "cannot read an empty composer in the running task; use --after to hold the message"}
	}
	steer := workingSend && f.box && f.draft == "" && !f.dialog
	m := QueuedMessage{Text: text, Enter: enter, From: from, After: p.sendAfter, Clear: p.sendClear}
	if (!f.free() && !steer) || (backlog && !steer) || p.dialogLatched() || p.inputWedged() {
		reason := "waiting for an empty input box"
		switch {
		case f.dialog || p.dialogLatched():
			reason = "a dialog is open"
		case p.inputWedged():
			reason = StuckInputDeferral
		case f.busy:
			reason = "queued behind a running task"
		case backlog:
			reason = "waiting for earlier messages"
		}
		m.Time, m.HeldForAgent, m.HeldForDialog = time.Now(), true, f.dialog || p.dialogLatched()
		return p.holdAgentMessage(m, f, reason)
	}
	v := p.typeAgentMessage(m, f, nil)
	p.noteCodexTurn(m, v)
	if v.Outcome == DeliveryDeferred {
		m.Time = time.Now()
		return p.holdAgentMessage(m, f, StuckInputDeferral)
	}
	return v
}

// Only initech clear checks for a reset. An ordinary send of the same
// text can be delivered as a visible turn without clearing anything.
func (p *Pane) noteCodexTurn(m QueuedMessage, v SendVerdict) {
	if p.onCodexTurn != nil && (m.Text != "/clear" || m.Clear) {
		p.onCodexTurn(p.cfg, m.Text, m.Enter, v)
	}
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
func (p *Pane) typeAgentMessage(m QueuedMessage, before agentFrame, wake *codexWakeProof) SendVerdict {
	text, _ := cleanMessage(m.Text) // A suspended or restored queue can predate the send-side cleaner.
	if text == "" {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: "empty message"}
	}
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
	release := sync.OnceFunc(p.holdOperatorInput())
	defer release()
	keys := p.operatorKeys.Load()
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
	p.untakenText = ""
	p.untakenOperatorKey = keys
	wrote := p.writeBody(body, "agent-bracketed")
	if wrote != childWritten {
		if wrote == childNotReached {
			return SendVerdict{Outcome: DeliveryDeferred, Reason: StuckInputDeferral}
		}
		return p.unknownAgentSend(start)
	}
	if wake != nil {
		p.wakeBodyWritten()
	}
	notePerfMarkerWritten(p, text)
	want := strings.TrimSpace(text)
	proofText := newMessageProof(want)
	seenQueued := proofText.queueIndex(r, before.queued) != -1
	seenAbove := seenQueued || proofText.userTurn(r, before.transcript)
	wide := r.usesMessageRows() && hasWideGlyph(want)
	// A folded or scrolled echo needs evidence from before the paste.
	ours := func(f agentFrame) bool {
		if r == grokReader {
			if keys != p.operatorKeys.Load() {
				return false
			}
			if strings.HasPrefix(f.draft, "[Pasted: ") {
				// Grok counts a final newline as a terminator. A second
				// one still represents an empty line in the paste.
				lines := 1 + strings.Count(strings.TrimSuffix(text, "\n"), "\n")
				return f.draftHidden == 0 && len(f.visibleRows) == 1 &&
					f.visibleRows[0] == fmt.Sprintf("[Pasted: %d lines]", lines)
			}
		}
		if (f.codexScrolled || r == grokReader && f.draftHidden > 0) &&
			(!before.box || before.draft != "" ||
				keys != p.operatorKeys.Load() || utf8.RuneCountInString(strings.Join(f.draftRows, "")) < 12) {
			return false
		}
		if wide {
			if f.draft == "" {
				return false
			}
			if f.codexScrolled || f.draftHidden > 0 {
				return matchesRowTail(f.paddedRows, want, r.matchesUntakenDraft)
			}
			// A literal Grok draft shows the final blank row. The
			// exact wide-cell matcher needs its matching line break.
			if r == grokReader && strings.HasSuffix(text, "\n") {
				return r.matchesUntakenDraft(f.paddedRows, text)
			}
			return r.matchesUntakenDraft(f.paddedRows, want)
		}
		if f.codexScrolled {
			return matchesDisplayTail(f.draftRows, want)
		}
		return f.matchesDraft(want)
	}
	notSubmitted := func() SendVerdict {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text is in %s's box", p.name)}
	}
	state := before
	var beforeEnter agentFrame
	deadline := time.Now().Add(submitConfirmWindow)
	for {
		frame := p.readAgentFrame()
		if idleAgy && agyFoldedDraft.MatchString(frame.draft) {
			return p.unknownAgentSend(start)
		}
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
			break
		}
		if r == agyReader && frame.dialogName == agySlashMenu && frame.menuFilter == want && !before.busy && !p.dialogLatched() && !p.isClosing() {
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
	if !m.Enter {
		return SendVerdict{Outcome: DeliveryDelivered}
	}
	if r == grokReader && keys != p.operatorKeys.Load() {
		return notSubmitted()
	}
	pressEnter := func() bool {
		if r == codexReader && keys != p.operatorKeys.Load() {
			return false
		}
		wrote, _ := p.writeInputWait([]byte("\r"))
		return wrote == childWritten
	}
	if !pressEnter() {
		return p.unknownAgentSend(start)
	}
	// A reset produces no user turn. It must never take the ordinary
	// send's queue, turn or retry paths, even if the draft remains.
	if r == codexReader && m.Clear && text == "/clear" {
		if !before.busy && !state.busy && !before.codexEmptyConversation() && p.confirmCodexClear(keys) {
			return SendVerdict{Outcome: DeliveryDelivered}
		}
		return p.unknownAgentSend(start)
	}
	entered := time.Now()
	retried := false
	deadline = entered.Add(submitConfirmWindow)
	var interrupted, draftLastSample bool
	if wake != nil {
		// Only the paste and its Enter own the operator's keyboard.
		// An edit replayed here is also a veto on any later Enter.
		release()
		interrupted = wake.stopped(p)
		deadline = entered.Add(codexWakeConfirm)
		if wake.until.Before(deadline) {
			deadline = wake.until
		}
	}
	proofLastSample := false
	fullLastSample := false
	nextToolLastSample := false
	// A scroll marker can authorize Enter on a known suffix, but the
	// timer proof requires the whole literal draft before that Enter.
	checkTimer := r == codexReader && !seenAbove && !strings.HasPrefix(want, "/") &&
		!beforeEnter.codexScrolled && r.matchesUntakenDraft(beforeEnter.paddedRows, text)
	takenLastSample := false
	for {
		if wake != nil && !interrupted && keys != p.operatorKeys.Load() {
			return p.unknownAgentSend(start)
		}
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
		if wake != nil {
			if interrupted {
				return SendVerdict{Outcome: DeliveryUnconfirmed, Reason: p.name + " was interrupted before initech could confirm"}
			}
			draft := !state.busy && p.wakeDraftMatches(f, text)
			if left := time.Until(deadline); left > 0 {
				draftLastSample = draft
				interrupted = wake.interrupted(p, time.After(min(left, composerEchoPoll)))
				continue
			}
			// Never interpret a clipped observation or a single frame
			// as permission to retry or report a failed submission.
			if !draft || !draftLastSample || (!retried && time.Until(wake.until) < submitConfirmWindow) {
				return p.unknownAgentSend(start)
			}
			if wake.stopped(p) {
				interrupted = true
				continue
			}
		}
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
						p.untakenText = text
						return notSubmitted()
					}
					if wake != nil {
						// Recheck at the writer. An operator key can arrive
						// between this sample and the actual retry.
						wrote, _ := p.writeInputItemWait(&inputItem{data: []byte("\r"), current: func() bool {
							return !wake.stopped(p) && keys == p.operatorKeys.Load() && time.Now().Before(wake.until)
						}})
						if wrote != childWritten {
							if wake.stopped(p) {
								interrupted = true
								continue
							}
							return p.unknownAgentSend(start)
						}
					} else if !pressEnter() {
						return p.unknownAgentSend(start)
					}
					retried = true
					draftLastSample = false
					deadline = time.Now().Add(submitConfirmWindow)
					if wake != nil && wake.until.Before(deadline) {
						deadline = wake.until
					}
					continue
				}
				if r != grokReader && f.busy != before.busy {
					return p.unknownAgentSend(start)
				}
				// Only a positively observed, unsubmitted send can authorize a later key.
				p.untakenText = text
				return SendVerdict{Outcome: DeliveryNotDelivered, Reason: "Enter not taken; the text is still in the composer"}
			}
			return p.unknownAgentSend(start)
		}
		time.Sleep(composerEchoPoll)
	}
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
		f := p.readAgentFrame()
		if !f.free() || p.dialogLatched() || p.inputWedged() {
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
		var wake *codexWakeProof
		if p.agentReader() == codexReader && time.Now().Before(m.codexWakeUntil) {
			wake = &codexWakeProof{until: m.codexWakeUntil, cut: make(chan struct{})}
			p.wakeProof = wake
		}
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
			v = p.typeAgentMessage(m, f, wake)
			p.noteCodexTurn(m, v)
		}
		// A wake can already have told withdrawals that the write
		// succeeded. Publish the result before releasing any other
		// waiters. A deferred write goes back on the queue below.
		p.settleReceipt(m, v)
		p.mu.Lock()
		p.wakeProof = nil
		if p.agentReleaseDone != nil {
			close(p.agentReleaseDone)
			p.agentReleaseDone = nil
		}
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
		line := "delivered to " + p.name
		if v.Outcome != DeliveryDelivered {
			line = v.Reason
			if v.Outcome == DeliveryNotDelivered {
				line = sendFailureLine(p.name, v.Reason)
			}
		}
		event := AgentEvent{Type: EventMessageSent, Pane: p.name, Detail: line, From: m.From, ToSender: line, Time: time.Now()}
		if len(m.WatchIDs) > 0 && (v.Outcome == DeliveryUnconfirmed || v.Outcome == DeliveryUnchecked) {
			// The notification has its own receipt. A sender report to
			// "initech" would send an extra alert to super.
			event.ToSender = ""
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
	for p.heldTyping != nil && p.heldTyping.Receipt == id {
		if p.agentReleaseDone == nil {
			if p.wakeProof == nil {
				break // Another type of drain owns this receipt.
			}
			owner := p.heldTyping.From
			p.mu.Unlock()
			if owner != "" && !sameSender(owner, from) {
				return "", fmt.Errorf("receipt %s belongs to another sender", id)
			}
			return "", fmt.Errorf("receipt %s was already typed, cannot withdraw", id)
		}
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
	case ReceiptDropped:
		if r.Kind == "withheld" {
			return "", fmt.Errorf("not submitted by initech: %s, nothing to withdraw", r.Why)
		}
		return "", fmt.Errorf("not delivered: the release was refused (%s), nothing to withdraw", r.Why)
	case ReceiptHeld:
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
	m := QueuedMessage{Text: text, Enter: enter, From: o.From, Time: time.Now(), Receipt: o.Receipt}
	if p.agentReader() != noAgentReader {
		if p.agentReader() == codexReader {
			m.HeldForAgent, m.After, m.Clear = true, o.After, o.Clear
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
