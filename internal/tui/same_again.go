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

// alreadyInFor is how long after a message went in the same words are taken
// for it. Its sender was not told that it went in, so he may send it again out
// of doubt, but an hour later "continue" is a new order.
const alreadyInFor = 10 * time.Minute

// beginSend enters m as its sender's newest message, before the send waits for
// anything, or joins it to the same words of his that are on their way at this
// moment. One lock covers the look and the entry, so of two sends in the same
// instant one always joins.
func (p *Pane) beginSend(m *Message) (SendVerdict, bool) {
	mail := p.mailbox()
	mail.mu.Lock()
	defer mail.mu.Unlock()
	if v, ok := p.joinRunningLocked(mail, m.Text, m.From); ok {
		return v, true
	}
	m.running = true
	mail.by[m.From] = m
	return SendVerdict{}, false
}

// joinRunningLocked runs under mail's lock.
func (p *Pane) joinRunningLocked(mail *newestMail, text, from string) (SendVerdict, bool) {
	m := mail.by[from]
	if m == nil || !m.running || m.Text != text {
		return SendVerdict{}, false
	}
	m.joined = true
	return SendVerdict{Outcome: DeliveryHeld, Receipt: m.Receipt,
		Reason: fmt.Sprintf("held: the same message is on its way to %s and goes in once. You hear only if it fails; do not send it again (receipt %s)", p.name, m.Receipt)}, true
}

// endSend records how the send answered. A resend that joined it was promised
// the end, so an answer that is one is also told by receipt and line.
func (p *Pane) endSend(m *Message, v SendVerdict) {
	waits := v.Outcome == DeliveryHeld || v.Outcome == DeliveryDeferred || v.Receipt != ""
	mail := p.mailbox()
	mail.mu.Lock()
	m.running = false
	joined := m.joined && !waits
	switch {
	case waits:
	case v.Outcome == DeliveryUnconfirmed:
		m.unknown = true
	case v.Outcome != DeliveryNotDelivered:
		m.went = time.Now()
	}
	mail.mu.Unlock()
	if !waits && v.Outcome != DeliveryNotDelivered && m.startsConversation() {
		p.forgetWentIn()
	}
	if joined {
		b := &boxText{msg: waitingFrom(m, m.Arrived), kept: true}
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
	mail := p.mailbox()
	mail.mu.Lock()
	defer mail.mu.Unlock()
	if m := mail.by[from]; m != nil && !m.running && m.Text == text && !m.went.IsZero() {
		m.told = time.Now()
		if m.onDisk { // written between the end and this answer
			mail.stale = m.told
		}
	}
}

// joinWaiting answers a resend of from's newest message while that one is on
// its way or waits untyped: no second copy. An urgent resend takes the waiting
// one's place instead, under the same receipt; taken is then that copy, to be
// put back if the urgent one is refused. It takes no send lock, so it serves a
// suspended pane on the main goroutine too.
func (p *Pane) joinWaiting(text string, o *sendOrigin) (v SendVerdict, joined bool, taken *QueuedMessage) {
	mail := p.mailbox()
	mail.mu.Lock()
	v, joined = p.joinRunningLocked(mail, text, o.From)
	newest := mail.by[o.From]
	mail.mu.Unlock()
	if joined {
		return v, true, nil
	}
	p.mu.Lock()
	at := -1
	for i, m := range p.messageQueue {
		if m.From == o.From && len(m.WatchIDs) == 0 {
			at = i
		}
	}
	if at < 0 {
		// A drain or a wake has taken his newest off the queue to type it.
		var hand []QueuedMessage
		for _, m := range []*QueuedMessage{p.redelivering, p.heldTyping} {
			if m != nil {
				hand = append(hand, *m)
			}
		}
		hand = append(hand, p.heldInHand...)
		for i, m := range slices.Backward(hand) {
			if m.From != o.From || len(m.WatchIDs) > 0 {
				continue
			}
			if m.Text != text || (newest != nil && newest.Text != text) {
				break
			}
			p.mu.Unlock()
			return p.waitsOnce(m, i), true, nil
		}
	}
	if at < 0 || p.messageQueue[at].Text != text || (newest != nil && newest.Text != text) {
		p.mu.Unlock()
		return SendVerdict{}, false, nil
	}
	m := p.messageQueue[at]
	if o.Urgent {
		p.messageQueue = append(p.messageQueue[:at:at], p.messageQueue[at+1:]...)
		p.mu.Unlock()
		p.heldChanged()
		o.Msg = m.Message
		m.place = at
		return SendVerdict{}, false, &m
	}
	p.mu.Unlock()
	return p.waitsOnce(m, at), true, nil
}

// waitsOnce answers a resend of m, which waits behind ahead others.
func (p *Pane) waitsOnce(m QueuedMessage, ahead int) SendVerdict {
	return SendVerdict{Outcome: DeliveryHeld, Receipt: m.Receipt,
		Reason: fmt.Sprintf("held for %s: the same message already waits, %d ahead, and goes in once. You hear only if it fails; do not send it again (receipt %s)", p.name, ahead, m.Receipt)}
}

// putBack returns a waiting message to its place in the queue.
func (p *Pane) putBack(m QueuedMessage) {
	p.mu.Lock()
	p.messageQueue = slices.Insert(p.messageQueue, min(m.place, len(p.messageQueue)), m)
	p.mu.Unlock()
	p.heldChanged()
}

// joinTyped answers a resend of from's newest message, or of one that was left
// in the box, once that was typed: it
// stands in the box, was left there, or ended without from knowing. It may
// type nothing and press one Enter, the sender's own.
func (p *Pane) joinTyped(text string, o sendOrigin) (SendVerdict, bool) {
	if !p.keepsBoxText() {
		return SendVerdict{}, false
	}
	mail := p.mailbox()
	mail.mu.Lock()
	m := mail.by[o.From]
	mail.mu.Unlock()
	if (m == nil || m.Text != text) && !p.boxStands.Load() {
		return SendVerdict{}, false
	}
	// Another send can hold the lock for its whole look at the box. If it is
	// this sender's own, with these words, there is nothing to wait for.
	for !p.sendMu.TryLock() {
		mail.mu.Lock()
		v, joined := p.joinRunningLocked(mail, text, o.From)
		mail.mu.Unlock()
		if joined {
			return v, true
		}
		time.Sleep(composerEchoPoll)
	}
	defer p.sendMu.Unlock()
	p.tendBoxTextLocked()
	mail.mu.Lock()
	m = mail.by[o.From] // it can be another one by now
	mail.mu.Unlock()
	b := p.boxText
	// He was told that this text was not submitted. Its words again mean it,
	// also after another message of his: typed anew, both would go in.
	if b != nil && (b.left || b.asked) && b.msg.From == o.From && b.msg.Text == text {
		m = b.msg.Message
	}
	if m == nil || m.Text != text {
		return SendVerdict{}, false
	}
	if b != nil && b.msg.Message == m {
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
	r := p.book().state(p.name, m.Receipt)
	mail.mu.Lock()
	defer mail.mu.Unlock()
	switch {
	case !m.refused && (m.unknown || r.State == ReceiptUnconfirmed):
		m.refused = true
		return SendVerdict{Outcome: DeliveryUnconfirmed, Reason: fmt.Sprintf("not typed again: your same message to %s may have arrived; peek first, and send it once more if it did not", p.name)}, true
	case !m.toldBefore(o.Msg.Arrived) && (r.State == ReceiptTyped || !m.went.IsZero()):
		if m.went.IsZero() {
			m.went = r.At
		}
		if o.Msg.Arrived.Sub(m.went) >= alreadyInFor {
			break // so late it is meant
		}
		m.told = time.Now()
		mail.stale = m.told // the next tick takes it out of the held file
		return SendVerdict{Outcome: DeliveryHeld, Reason: fmt.Sprintf("already submitted at %s; send it once more if you mean it twice (receipt %s)", m.went.Format("15:04"), m.Receipt)}, true
	}
	return SendVerdict{}, false
}

// sendersEnter presses one Enter for a text that was left in the box, because
// its sender sent the same words again.
func (p *Pane) sendersEnter(b *boxText, o sendOrigin) SendVerdict {
	f := b.frame(p)
	if f.dialog || p.dialogLatched() || !b.holdsByHand(p, f) {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text is still in %s's box, and it cannot be submitted now; peek %s", p.name, p.name)}
	}
	// The one rule of a send and a keystroke, asked last: breaking
	// do-not-disturb is logged, and only a key that goes out breaks it.
	switch r, v := p.dndOrigin(o, new(bool)); r {
	case dndOriginRefused:
		return v
	case dndOriginWaits:
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text is still in %[1]s's box, and %[1]s is in do-not-disturb; send it again when that ends", p.name)}
	}
	if r := p.enterBoxText(b, f); r != enterPressed && r != enterMaybe {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text is still in %s's box, and it cannot be submitted now; peek %s", p.name, p.name)}
	}
	b.enters, b.seen = max(b.enters, boxEnters), true // no automatic one follows
	b.left, b.asked, b.told, b.kept, b.waitSince = false, true, false, true, time.Now()
	p.boxWaits.Store(true)
	p.noteBoxHeld(b, false)
	mail := p.mailbox()
	mail.mu.Lock()
	b.msg.told = time.Time{}
	mail.mu.Unlock()
	return SendVerdict{Outcome: DeliveryHeld, Receipt: b.msg.Receipt,
		Reason: fmt.Sprintf("held: your text stood in %s's box, Enter is pressed on it now. You hear only if it fails; do not send it again (receipt %s)", p.name, b.msg.Receipt)}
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
	if !enter || o.From == "" {
		return p.sendText(text, enter, true, o)
	}
	o.Msg = newMessage(clean, o.From, enter)
	v, joined, taken := p.joinWaiting(clean, &o)
	if joined {
		return v
	}
	if taken == nil {
		if v, joined := p.joinTyped(clean, o); joined {
			return v
		}
	}
	if v, joined := p.beginSend(o.Msg); joined {
		return v
	}
	v = p.sendText(text, enter, true, o)
	if taken != nil && v.Outcome == DeliveryNotDelivered {
		p.putBack(*taken)
	}
	p.endSend(o.Msg, v)
	return v
}

// queueNew is sendNew for a pane that cannot be typed into yet: queue puts the
// message on its queue, unless the same words wait there already.
func (p *Pane) queueNew(clean string, enter bool, o sendOrigin, queue func(sendOrigin) SendVerdict) (v SendVerdict, joined bool) {
	o.Msg = o.message(clean, enter)
	if !enter || o.From == "" {
		return queue(o), false
	}
	v, joined, taken := p.joinWaiting(clean, &o)
	if joined {
		return v, true
	}
	if v, joined := p.beginSend(o.Msg); joined {
		return v, true
	}
	v = queue(o)
	if taken != nil && v.Outcome == DeliveryNotDelivered {
		p.putBack(*taken)
	}
	p.endSend(o.Msg, v)
	return v, false
}
