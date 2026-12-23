package tui

import (
	"fmt"
	"net"
	"time"
)

// The same words again. A sender told "held", or whose connection was lost,
// may send the same text once more. While the first copy waits, stands in the
// box or went in unnoticed, a second one would reach the agent twice. So the
// same words from the same sender join his newest message to that agent. Only
// the newest: A, B, A is three messages.

// sentMail is a sender's newest message to a pane. Guarded by Pane.mu.
type sentMail struct {
	text    string
	receipt string // "" for one that ended with its answer
	told    bool   // the sender knows how it ended
	unknown bool   // answered "may have arrived", with no receipt to ask
	refused bool   // a resend was already told that it may have arrived
}

// reached reports whether a line or an answer about an end gets to from. The
// app, a terminal and a sender with no name are answered, but never sent a
// line of success.
func reachedByLine(from string) bool {
	return from != "" && from != operatorSender && from != outsideSender
}

// noteSent remembers the message as from's newest, with its answer.
func (p *Pane) noteSent(text, from string, v SendVerdict) {
	m := &sentMail{text: text, receipt: v.Receipt}
	if m.receipt == "" {
		_, m.receipt = SplitReceipt(v.Reason)
	}
	switch v.Outcome {
	case DeliveryHeld, DeliveryDeferred:
	case DeliveryUnconfirmed:
		m.unknown = m.receipt == ""
	default:
		m.told = true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastSent == nil {
		p.lastSent = map[string]*sentMail{}
	}
	if m.receipt != "" && m.receipt == p.lastTold {
		m.told = true // it ended before its own answer was noted
	}
	p.lastSent[from] = m
}

// noteTold marks a receipt whose end went to its sender in a line.
func (p *Pane) noteTold(from, receipt string) {
	if receipt == "" || !reachedByLine(from) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastTold = receipt
	if m := p.lastSent[from]; m != nil && m.receipt == receipt {
		m.told = true
	}
}

// joinWaiting answers a resend of from's newest message while that one still
// waits untyped: no second copy. An urgent resend takes its place instead,
// under the same receipt. It takes no send lock, so it serves a suspended
// pane on the main goroutine too.
func (p *Pane) joinWaiting(text string, o *sendOrigin) (SendVerdict, bool) {
	if o.From == "" || o.Receipt != "" {
		return SendVerdict{}, false
	}
	through := !p.InDND() || o.From == superPaneName || o.From == outsideSender
	p.mu.Lock()
	newest := p.lastSent[o.From]
	at := -1
	for i, m := range p.messageQueue {
		if m.From == o.From && len(m.WatchIDs) == 0 {
			at = i
		}
	}
	if at < 0 || p.messageQueue[at].Text != text || (newest != nil && newest.text != text) {
		p.mu.Unlock()
		return SendVerdict{}, false
	}
	m := p.messageQueue[at]
	if o.Urgent && through {
		p.messageQueue = append(p.messageQueue[:at:at], p.messageQueue[at+1:]...)
		p.mu.Unlock()
		p.heldChanged()
		o.Receipt = m.Receipt
		return SendVerdict{}, false
	}
	p.mu.Unlock()
	return SendVerdict{Outcome: DeliveryHeld, Receipt: m.Receipt,
		Reason: fmt.Sprintf("held for %s: the same message already waits, %d ahead; it goes in once (receipt %s)", p.name, at, m.Receipt)}, true
}

// joinTyped answers a resend of from's newest message once that was typed: it
// stands in the box, was left there, or ended without from knowing. It may
// type nothing and press one Enter, the sender's own.
func (p *Pane) joinTyped(text string, o sendOrigin) (SendVerdict, bool) {
	if o.From == "" || o.Receipt != "" || p.agentReader() == noAgentReader {
		return SendVerdict{}, false
	}
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	p.tendBoxTextLocked()
	p.mu.Lock()
	m := p.lastSent[o.From]
	p.mu.Unlock()
	if m == nil || m.text != text {
		return SendVerdict{}, false
	}
	if b := p.boxText; b != nil && m.receipt != "" && b.msg.Receipt == m.receipt {
		switch {
		case !b.left:
			return p.heldBoxVerdict(b), true
		case !o.checked():
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text is still in %s's box", p.name)}, true
		}
		return p.sendersEnter(b, o), true
	}
	// Told "may have arrived", he still does not know: that is not told.
	if !o.checked() {
		return SendVerdict{}, false
	}
	r := p.book().state(p.name, m.receipt)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case !m.refused && (m.unknown || r.State == ReceiptUnconfirmed):
		m.refused = true
		return SendVerdict{Outcome: DeliveryUnconfirmed, Reason: fmt.Sprintf("not typed again: your same message to %s may have arrived; peek first, and send it once more if it did not", p.name)}, true
	case !m.told && m.receipt != "" && r.State == ReceiptTyped:
		m.told = true
		return SendVerdict{Outcome: DeliveryHeld, Reason: fmt.Sprintf("already submitted at %s; send it once more if you mean it twice (receipt %s)", r.At.Format("15:04"), m.receipt)}, true
	}
	return SendVerdict{}, false
}

// sendersEnter presses one Enter for a text that was left in the box, because
// its sender sent the same words again. The text gets a new receipt: the old
// one already ended.
func (p *Pane) sendersEnter(b *boxText, o sendOrigin) SendVerdict {
	f := p.readAgentFrame()
	if (p.InDND() && o.From != superPaneName) || f.dialog || p.dialogLatched() || !b.holdsExactly(p, f) {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text is still in %s's box, and it cannot be submitted now; peek %s", p.name, p.name)}
	}
	if r := p.enterBoxText(b, f); r != enterPressed && r != enterMaybe {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text is still in %s's box, and it cannot be submitted now; peek %s", p.name, p.name)}
	}
	b.enters = max(b.enters, boxEnters) // no automatic one follows
	b.left, b.told, b.waitSince = false, false, time.Now()
	b.msg.Receipt = ""
	mintReceipt(&b.msg)
	p.noteReceipt(b.msg, ReceiptHeld)
	return SendVerdict{Outcome: DeliveryHeld, Receipt: b.msg.Receipt,
		Reason: fmt.Sprintf("held: your text stood in %s's box, Enter is pressed on it now; initech tells you how it ends; do not send it again (receipt %s)", p.name, b.msg.Receipt)}
}

// senderCheck finds out whether a sender is who it says. A pointer, so that
// an origin stays comparable; run only when an answer hangs on it.
type senderCheck struct{ ok func() bool }

// checked reports whether the sender's process was found to be who it says.
func (o sendOrigin) checked() bool { return o.Verify != nil && o.Verify.ok() }

// checkedOrigin is the origin of a send that came over this window's own
// socket. The app has no pane: it is the one that says it is the operator and
// whose process is in none.
func (t *TUI) checkedOrigin(conn net.Conn, req IPCRequest) sendOrigin {
	o := req.origin()
	o.Verify = &senderCheck{func() bool {
		caller, err := t.keystrokeCaller(conn, req)
		switch {
		case err != nil || req.From == "" || req.From == outsideSender:
			return false // two terminals are two senders with one name
		case req.From == operatorSender:
			return caller == outsideSender || caller == operatorSender
		}
		return caller == req.From
	}}
	return o
}

// sendNew is a new message on its way in: joined to the sender's newest one
// when it is that one again, delivered and remembered otherwise.
func (p *Pane) sendNew(text string, enter bool, o sendOrigin) SendVerdict {
	clean, _ := cleanMessage(text)
	if !enter || o.From == "" || o.Receipt != "" {
		return p.sendText(text, enter, true, o)
	}
	if v, joined := p.joinWaiting(clean, &o); joined {
		return v
	}
	v, joined := p.joinTyped(clean, o)
	if !joined {
		v = p.sendText(text, enter, true, o)
	} else if v.Receipt == "" {
		return v // nothing new to remember
	}
	p.noteSent(clean, o.From, v)
	return v
}
