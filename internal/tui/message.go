package tui

import (
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Message is one message to an agent. There is one object for it, made when
// the send arrives (newMessage) or when held mail is read back at a start
// (restoredMessage), with one receipt, and it moves: on its way, waiting in a
// queue, being typed, standing in the agent's box, ended. The queue, the box's
// record and "the sender's newest" point at it. Nobody copies it, and nobody
// gives it another receipt.
//
// Text, From, Receipt, Enter, Arrived and WatchIDs never change once it is made,
// and are read without a lock. What becomes of it is guarded by the lock of
// the newestMail it was entered in. That lock is a leaf: nothing else is taken
// while it is held, no pane lock, no send lock, no receipt book, no screen and
// no file.
type Message struct {
	Text string
	// From is who sent it, as the send path names its origin (an agent, the
	// operator, a peer): the held file keeps it, so a message that cannot be
	// delivered after a restart is said to its sender (ini-8rkg).
	From    string
	Receipt string
	Enter   bool
	// Arrived is when it was sent. How long it waits, and for what, is the
	// queue entry's (QueuedMessage.Since): no limit counts from here.
	Arrived  time.Time
	WatchIDs []string // the watch endings a watch line carries (ini-kbpo)

	running bool      // the send is still on its way: waiting, or typing
	joined  bool      // the same words came again meanwhile, and were promised the end
	went    time.Time // when it went in, for one that ended with its answer
	told    time.Time // since when the sender knows that it went in
	unknown bool      // it ended "may have arrived"
	refused bool      // a resend was already told that it may have arrived
	onDisk  bool      // the held file has it as one that went in
}

// newMessage makes the object for a message that arrives, and its receipt.
func newMessage(text, from string, enter bool) *Message {
	return newWatchMessage(text, from, enter, time.Now(), nil)
}

// newWatchMessage is newMessage for a watch's line, on the watch's clock.
func newWatchMessage(text, from string, enter bool, at time.Time, watchIDs []string) *Message {
	return &Message{Text: text, From: from, Receipt: newAgentReceipt(), Enter: enter, Arrived: at, WatchIDs: watchIDs}
}

// restoredMessage makes it again from the held file, with the receipt it had.
// An initech that minted none left it empty.
func restoredMessage(e heldEntry) *Message {
	receipt := e.Receipt
	if receipt == "" {
		receipt = newAgentReceipt()
	}
	return &Message{Text: e.Text, From: e.From, Receipt: receipt, Enter: e.Enter, Arrived: e.Time, WatchIDs: e.WatchIDs}
}

// toldBefore reports whether the sender knew that m went in when he sent the
// message at. Words sent before that are no second order. Under the lock.
func (m *Message) toldBefore(at time.Time) bool {
	return !m.told.IsZero() && !m.told.After(at)
}

// newestMail is each sender's newest message to one agent, and the lock of
// those messages' states. It belongs to the agent, not to its pane: a pane's
// successor gets the same one (replacePane), so a wake or a restart loses
// nothing, and a message handed over is still under its one lock.
type newestMail struct {
	mu    sync.Mutex
	by    map[string]*Message
	stale time.Time // when the held file next has to drop a message that went in
	// owner is the pane the agent has now, the one that writes them there.
	owner atomic.Pointer[Pane]
}

// mailbox is the pane's newestMail, made at its first use.
func (p *Pane) mailbox() *newestMail {
	if m := p.newest.Load(); m != nil {
		return m
	}
	mail := &newestMail{by: map[string]*Message{}}
	mail.owner.Store(p)
	p.newest.CompareAndSwap(nil, mail)
	return p.newest.Load()
}

// forgetWentIn forgets the messages that went in, because the agent's
// conversation is a new one that knows nothing of them: the same words again
// are then a task for it. What waits or stands in the box stays, and so does
// what may have arrived, which is refused once.
func (p *Pane) forgetWentIn() {
	mail, book := p.mailbox(), p.book()
	mail.mu.Lock()
	all := make(map[string]*Message, len(mail.by))
	for from, m := range mail.by {
		all[from] = m
	}
	mail.mu.Unlock()
	for from, m := range all {
		typed := book.state(p.name, m.Receipt).State == ReceiptTyped // its own lock, never under mail's
		mail.mu.Lock()
		if mail.by[from] == m && !m.running && (typed || !m.went.IsZero()) {
			delete(mail.by, from)
			mail.stale = time.Now() // the next tick takes it out of the held file
		}
		mail.mu.Unlock()
	}
}

// startsConversation reports whether the message, once it is in, makes the
// agent begin a new conversation.
func (m *Message) startsConversation() bool {
	word, _, _ := strings.Cut(strings.TrimSpace(m.Text), " ")
	return word == "/clear" || word == "/new"
}

// message is the object this send carries, made now for a send that has none.
func (o sendOrigin) message(text string, enter bool) *Message {
	if o.Msg != nil {
		return o.Msg
	}
	return newMessage(text, o.From, enter)
}

// setSending records whose message the send path is typing, for a hold inside
// it, and returns what puts back the one before: a person's paste is typed
// inside a running send. The caller holds sendMu around the send it names.
func (p *Pane) setSending(m *Message) (restore func()) {
	p.mu.Lock()
	before := p.sending
	p.sending = m
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		p.sending = before
		p.mu.Unlock()
	}
}

// waitingFrom is m's place in a queue, waiting since at.
func waitingFrom(m *Message, at time.Time) QueuedMessage { return QueuedMessage{Message: m, Since: at} }

// beingSent is the message the send path is typing. The product always names
// it (setSending); only a test of an inner step has none, and one is made here.
func (p *Pane) beingSent(text string, enter bool) *Message {
	p.mu.Lock()
	m := p.sending
	p.mu.Unlock()
	if m == nil {
		LogWarn("send", "the send path does not know whose message it types", "pane", p.name)
		return newMessage(text, "", enter)
	}
	if m.Text == "" {
		return newMessage(text, m.From, enter)
	}
	return m
}

// inheritMemory gives p, the successor of old, the agent's memory of who sent
// what: the same object, not a copy. Call it before p runs.
func (p *Pane) inheritMemory(old *Pane) { p.newest.Store(old.mailbox()) }

// wakesAnew reports a wake that is known to begin a new conversation: Codex
// found none to continue, or the agent's command is claude itself and carries
// no form of the flags that continue one. Where it cannot be told (Grok, agy,
// a wrapper, which may add the flag), what went in stays remembered: at worst
// the same words are answered "already submitted" once, and never delivered
// twice.
func wakesAnew(command []string, codexNew bool) bool {
	if codexNew {
		return true
	}
	if len(command) == 0 || strings.TrimSuffix(filepath.Base(command[0]), ".exe") != "claude" {
		return false
	}
	for _, a := range command[1:] {
		flag, _, _ := strings.Cut(a, "=")
		short := len(a) > 1 && a[0] == '-' && a[1] != '-'
		if flag == "--continue" || flag == "--resume" || short && strings.ContainsAny(a[1:2], "cr") {
			return false
		}
	}
	return true
}
