package tui

import (
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// The typing hold: an agent message to a pane the operator is typing in
// waits for a quiet gap, so the draft is not stashed and restored mid-word.
// It waits at most max from the message's arrival, then is delivered anyway,
// through the unchanged send order (dialog guard, stash, paste, belt).
//
// Several messages to one pane wait in a FIFO line and go one after another;
// once a line exists, every later send to that pane joins it, typing or not,
// so nothing overtakes a held message.

// typingHoldSettings is the effective quiet window and cap. quiet 0 disables.
type typingHoldSettings struct {
	quiet, max time.Duration
}

// typingHoldConfig is set once at TUI or daemon start from initech.yaml.
// Unset means the defaults, the same as absent keys.
var typingHoldConfig atomic.Pointer[typingHoldSettings]

// applyTypingHold sets the hold from a loaded project and logs one warning per
// key that fell back. A nil project leaves the defaults.
func applyTypingHold(p *config.Project) {
	if p == nil {
		return
	}
	quiet, max, warnings := p.TypingHold()
	for _, w := range warnings {
		LogWarn("config", "typing hold setting ignored", "detail", w)
	}
	setTypingHold(time.Duration(quiet)*time.Second, time.Duration(max)*time.Second)
}

func setTypingHold(quiet, max time.Duration) {
	typingHoldConfig.Store(&typingHoldSettings{quiet: quiet, max: max})
}

func currentTypingHold() typingHoldSettings {
	if s := typingHoldConfig.Load(); s != nil {
		return *s
	}
	return typingHoldSettings{
		quiet: config.DefaultTypingHoldQuietS * time.Second,
		max:   config.DefaultTypingHoldMaxS * time.Second,
	}
}

// holdClock is the time source for the hold. Nil on a pane means real time;
// tests swap in a fake.
type holdClock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realHoldClock struct{}

func (realHoldClock) Now() time.Time                         { return time.Now() }
func (realHoldClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func (p *Pane) holdClockOrReal() holdClock {
	if p.holdClk != nil {
		return p.holdClk
	}
	return realHoldClock{}
}

// holdLine is a pane's FIFO of held messages: tickets in arrival order, one
// served at a time. The served message keeps its turn through delivery.
type holdLine struct {
	mu            sync.Mutex
	cond          *sync.Cond
	next, serving uint64
}

// noteOperatorKey records that a key the operator pressed reached this pane,
// from this window or any other. Mouse input is not typing and never calls it.
func (p *Pane) noteOperatorKey() {
	p.operatorKeys.Add(1)
	p.noteTyping()
}

// A queued key starts the quiet interval now. It changes the composer's
// edit counter only at replay, when it can first affect a submit.
func (p *Pane) noteTyping() {
	p.lastOperatorKey.Store(p.holdClockOrReal().Now().UnixNano())
}

// sinceOperatorKey is how long ago the operator last typed into this pane,
// and false when they never have.
func (p *Pane) sinceOperatorKey(now time.Time) (time.Duration, bool) {
	ns := p.lastOperatorKey.Load()
	if ns == 0 {
		return 0, false
	}
	return now.Sub(time.Unix(0, ns)), true
}

// HeldMessages is how many messages this pane is holding for the operator's
// typing, including one being delivered at the end of its hold. The ribbon
// shows a mark while it is above zero.
func (p *Pane) HeldMessages() int {
	return int(p.heldCount.Load())
}

// waitTypingHold waits out the typing hold for one message and returns the
// function that ends its turn, to be called after delivery. A send to a pane
// nobody is typing in, with no line, returns at once.
func (p *Pane) waitTypingHold() (release func()) {
	s := currentTypingHold()
	if s.quiet <= 0 {
		return func() {}
	}
	clk := p.holdClockOrReal()
	arrival := clk.Now()

	l := &p.hold
	l.mu.Lock()
	if l.cond == nil {
		l.cond = sync.NewCond(&l.mu)
	}
	since, typed := p.sinceOperatorKey(arrival)
	// Even an idle pane reserves its turn through delivery. Otherwise a
	// second send can pass the quiet check before the first held key arrives
	// and wait only on sendMu, never seeing that keystroke.
	waiting := l.next != l.serving || (typed && since < s.quiet)
	ticket := l.next
	l.next++
	if waiting {
		p.heldCount.Add(1)
	}
	for l.serving != ticket {
		l.cond.Wait()
	}
	l.mu.Unlock()

	release = func() {
		if waiting {
			p.heldCount.Add(-1)
		}
		l.mu.Lock()
		l.serving++
		l.cond.Broadcast()
		l.mu.Unlock()
	}
	if !waiting {
		return release
	}
	capReached := false
	for p.alivePane() {
		now := clk.Now()
		since, typed := p.sinceOperatorKey(now)
		if !typed || since >= s.quiet {
			break
		}
		waited := now.Sub(arrival)
		if waited >= s.max {
			capReached = true
			break
		}
		<-clk.After(min(s.quiet-since, s.max-waited))
	}
	LogInfo("send", "message held", "pane", p.name, "reason", "operator typing",
		"held_s", clk.Now().Sub(arrival).Round(100*time.Millisecond).Seconds(), "cap_reached", capReached)

	return release
}

// A stream read may contain several reports followed by a key. Exempt
// only complete runs of focus, X10 mouse or SGR mouse reports.
var streamReports = regexp.MustCompile(`^(?:\x1b\[(?:[IO]|M...|<[0-9]+;[0-9]+;[0-9]+[Mm]))+$`)

func isMouseOrFocusReport(b []byte) bool {
	return streamReports.Match(b)
}

// deliverOffReader delivers a control-stream send on its own goroutine, so a
// message held for the operator's typing never stalls the stream's reader and
// every other request on the connection. Sends to one target stay in order.
func (d *Daemon) deliverOffReader(sends *targetSerializer, p *Pane, cmd ControlCmd, respond func(string, ControlResp) bool) {
	id, text, enter, operator := cmd.ID, cmd.Text, cmd.Enter, cmd.Operator
	o := sendOrigin{From: cmd.From, Urgent: cmd.Urgent, Clear: cmd.Clear, After: cmd.Action == "send_after" || cmd.Action == "forward_send_after"}
	sends.Run(cmd.Target, func() {
		switch {
		case operator:
			p.SendOperatorText(text, enter)
		case d.serve:
			// initech serve answers as the TUI does: refused, deferred or OK
			// (ini-ei8l), with the verdict (ini-69fy).
			respond(id, servedSend(p, text, enter, o))
			return
		default:
			// Window 1's window server refuses nothing it did not before,
			// and answers with the verdict (ini-69fy).
			respond(id, verdictSend(p, text, enter, o))
			return
		}
		respond(id, ControlResp{OK: true})
	})
}

// forwardSendWait is how long a forward waits for its peer to confirm: the
// base budget, plus the cap above the one it was sized for (this machine's setting is the
// stand-in for the peer's; the guide asks for the same value on both).
func forwardSendWait() time.Duration {
	return forwardSendTimeout + holdCapAboveBudgetBase()
}

// sendReplyWait is how long a viewer waits for the reply to a send it made
// through the control stream: the reply comes after any typing hold.
func sendReplyWait() time.Duration {
	return 45*time.Second + holdCapAboveBudgetBase()
}

// holdCapAboveBudgetBase is how far the effective typing-hold cap is above
// the cap the reply budgets were sized for (config.TypingHoldBudgetBaseS).
func holdCapAboveBudgetBase() time.Duration {
	return max(0, currentTypingHold().max-config.TypingHoldBudgetBaseS*time.Second)
}

// targetSerializer runs functions one at a time per key, in submission order,
// each key on its own goroutine that exits when its queue drains.
type targetSerializer struct {
	mu    sync.Mutex
	queue map[string][]func()
}

func newTargetSerializer() *targetSerializer {
	return &targetSerializer{queue: map[string][]func(){}}
}

// Run queues fn behind earlier work for key and returns at once.
func (s *targetSerializer) Run(key string, fn func()) {
	s.mu.Lock()
	q, running := s.queue[key]
	s.queue[key] = append(q, fn)
	s.mu.Unlock()
	if running {
		return
	}
	go func() {
		for {
			s.mu.Lock()
			q := s.queue[key]
			if len(q) == 0 {
				delete(s.queue, key)
				s.mu.Unlock()
				return
			}
			f := q[0]
			s.queue[key] = q[1:]
			s.mu.Unlock()
			f()
		}
	}()
}
