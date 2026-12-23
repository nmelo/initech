package tui

import (
	"fmt"
	"net"
	"slices"
	"time"
)

// The same words again. A sender told "held", or whose connection was lost,
// may send the same text once more. While the first copy waits, stands in the
// box or went in unnoticed, a second one would reach the agent twice. So the
// same words from the same sender join his newest message to that agent. Only
// the newest: A, B, A is three messages.

// sentMail is a sender's newest message to a pane, entered before the send
// waits for anything. Guarded by Pane.mu.
type sentMail struct {
	text    string
	receipt string
	running bool      // the send is still on its way: waiting, or typing
	joined  bool      // the same words came again meanwhile, and were promised the end
	went    time.Time // when it went in, for one that ended with its answer
	told    bool      // the sender knows that it went in
	unknown bool      // it ended "may have arrived"
	refused bool      // a resend was already told that it may have arrived
}

// reachedByLine reports whether a line about an end gets to from. The app, a
// terminal and a sender with no name are answered, but never sent a line of
// success.
func reachedByLine(from string) bool {
	return from != "" && from != operatorSender && from != outsideSender
}

// beginSend enters the message as from's newest one, or joins it to the same
// words of his that are on their way at this moment. One lock covers the look
// and the entry, so of two sends in the same instant one always joins.
func (p *Pane) beginSend(text string, o *sendOrigin) (*sentMail, SendVerdict, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if v, ok := p.joinRunningLocked(text, o.From); ok {
		return nil, v, true
	}
	if o.Receipt == "" {
		o.Receipt = newAgentReceipt()
	}
	m := &sentMail{text: text, receipt: o.Receipt, running: true}
	if p.lastSent == nil {
		p.lastSent = map[string]*sentMail{}
	}
	p.lastSent[o.From] = m
	return m, SendVerdict{}, false
}

func (p *Pane) joinRunningLocked(text, from string) (SendVerdict, bool) {
	m := p.lastSent[from]
	if m == nil || !m.running || m.text != text {
		return SendVerdict{}, false
	}
	m.joined = true
	return SendVerdict{Outcome: DeliveryHeld, Receipt: m.receipt,
		Reason: fmt.Sprintf("held: the same message is on its way to %s and goes in once; do not send it again (receipt %s)", p.name, m.receipt)}, true
}

// endSend records how the send answered. A resend that joined it was promised
// the end, so an answer that is one is also told by receipt and line.
func (p *Pane) endSend(m *sentMail, from string, v SendVerdict) {
	waits := v.Outcome == DeliveryHeld || v.Outcome == DeliveryDeferred || v.Receipt != ""
	p.mu.Lock()
	m.running = false
	joined := m.joined && !waits
	switch {
	case waits:
	case v.Outcome == DeliveryUnconfirmed:
		m.unknown = true
	case v.Outcome != DeliveryNotDelivered:
		m.went = time.Now()
	}
	p.mu.Unlock()
	if joined {
		b := &boxText{msg: QueuedMessage{Text: m.text, From: from, Receipt: m.receipt, Time: time.Now()}, kept: true}
		switch v.Outcome {
		case DeliverySteered, DeliveryQueued, DeliveryUnchecked:
			v = SendVerdict{Outcome: DeliveryDelivered}
		}
		p.settleReceipt(b.msg, v)
		p.tellBoxSender(b, v)
	}
}

// noteAnswered records that the answer to from's newest message was written to
// him. Until then he may be gone, and "delivered" was said to nobody.
func (p *Pane) noteAnswered(from, text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if m := p.lastSent[from]; m != nil && !m.running && m.text == text && !m.went.IsZero() {
		m.told = true
	}
}

// noteTold marks a receipt whose end went to its sender in a line.
func (p *Pane) noteTold(from, receipt string) {
	if receipt == "" || !reachedByLine(from) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if m := p.lastSent[from]; m != nil && m.receipt == receipt {
		m.told = true
	}
}

// joinWaiting answers a resend of from's newest message while that one is on
// its way or waits untyped: no second copy. An urgent resend takes the waiting
// one's place instead, under the same receipt; taken is then that copy, to be
// put back if the urgent one is refused. It takes no send lock, so it serves a
// suspended pane on the main goroutine too.
func (p *Pane) joinWaiting(text string, o *sendOrigin) (v SendVerdict, joined bool, taken *QueuedMessage) {
	if o.From == "" || o.Receipt != "" {
		return SendVerdict{}, false, nil
	}
	p.mu.Lock()
	if v, ok := p.joinRunningLocked(text, o.From); ok {
		p.mu.Unlock()
		return v, true, nil
	}
	newest := p.lastSent[o.From]
	at := -1
	for i, m := range p.messageQueue {
		if m.From == o.From && len(m.WatchIDs) == 0 {
			at = i
		}
	}
	if at < 0 || p.messageQueue[at].Text != text || (newest != nil && newest.text != text) {
		p.mu.Unlock()
		return SendVerdict{}, false, nil
	}
	m := p.messageQueue[at]
	if o.Urgent {
		p.messageQueue = append(p.messageQueue[:at:at], p.messageQueue[at+1:]...)
		p.mu.Unlock()
		p.heldChanged()
		o.Receipt = m.Receipt
		m.place = at
		return SendVerdict{}, false, &m
	}
	p.mu.Unlock()
	return SendVerdict{Outcome: DeliveryHeld, Receipt: m.Receipt,
		Reason: fmt.Sprintf("held for %s: the same message already waits, %d ahead; it goes in once (receipt %s)", p.name, at, m.Receipt)}, true, nil
}

// putBack returns a waiting message to its place in the queue.
func (p *Pane) putBack(m QueuedMessage) {
	p.mu.Lock()
	p.messageQueue = slices.Insert(p.messageQueue, min(m.place, len(p.messageQueue)), m)
	p.mu.Unlock()
	p.heldChanged()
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
	case !m.told && (r.State == ReceiptTyped || !m.went.IsZero()):
		m.told = true
		if m.went.IsZero() {
			m.went = r.At
		}
		return SendVerdict{Outcome: DeliveryHeld, Reason: fmt.Sprintf("already submitted at %s; send it once more if you mean it twice (receipt %s)", m.went.Format("15:04"), m.receipt)}, true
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
	p.mu.Lock()
	if m := p.lastSent[o.From]; m != nil {
		m.receipt, m.told = b.msg.Receipt, false
	}
	p.mu.Unlock()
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
	v, joined, taken := p.joinWaiting(clean, &o)
	if joined {
		return v
	}
	if taken == nil {
		if v, joined := p.joinTyped(clean, o); joined {
			return v
		}
	}
	m, v, joined := p.beginSend(clean, &o)
	if joined {
		return v
	}
	v = p.sendText(text, enter, true, o)
	if taken != nil && v.Outcome == DeliveryNotDelivered {
		p.putBack(*taken)
	}
	p.endSend(m, o.From, v)
	return v
}

// queueNew is sendNew for a pane that cannot be typed into yet: queue puts the
// message on its queue, unless the same words wait there already.
func (p *Pane) queueNew(clean string, enter bool, o sendOrigin, queue func(sendOrigin) SendVerdict) (v SendVerdict, joined bool) {
	if !enter || o.From == "" {
		return queue(o), false
	}
	v, joined, taken := p.joinWaiting(clean, &o)
	if joined {
		return v, true
	}
	m, v, joined := p.beginSend(clean, &o)
	if joined {
		return v, true
	}
	v = queue(o)
	if taken != nil && v.Outcome == DeliveryNotDelivered {
		p.putBack(*taken)
	}
	p.endSend(m, o.From, v)
	return v, false
}
