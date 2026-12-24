package tui

import (
	"fmt"
	"net"
	"time"
)

// Do-not-disturb (ini-x432): an agent runs initech dnd on in its own pane and
// sends from other agents wait on the pane's message queue -- the one a
// suspended pane and an open dialog already use -- until initech dnd off
// drains them in order through the normal send path.
//
// The hold sits in Pane.sendText, the primitive every send reaches (the IPC
// send, window 2's forward_send, the serve daemon), as the suspension guard
// does (ini-g7fl), so each answers with the same words without knowing
// do-not-disturb exists. The operator's own typing and pastes never pass
// through it. Nothing is written to disk: a restart clears it.

// Notices the dnd action answers with, printed by the CLI on stderr. A
// timer has no maximum (ini-pt3j): held mail is kept across a restart
// (ini-8rkg), so a long hold costs nothing but the wait.
const (
	dndIdleNotice = "pane is idle; do-not-disturb ends at turn end"
)

// operatorSender is the sender name of the operator's own hand: typing and
// pastes into a pane, the web companion and the app. Do-not-disturb lets it
// through. A CLI send run outside any pane is outsideSender (ini-slqv). "@" is not a valid role name, so no
// agent is named this.
const operatorSender = "@operator"

// OperatorSender is operatorSender for the CLI and the companion, which
// stamp it on the app’s keystrokes and the companion’s sends.
const OperatorSender = operatorSender

// outsideSender is the sender name of a send run outside any pane by the
// CLI: a person at a terminal or a script in a plain shell, which initech
// cannot tell apart (ini-slqv). Do-not-disturb holds it like an agent's
// message; it may break through with --urgent, as super may. The operator's
// own hand (typing, pastes, the companion) is operatorSender.
const outsideSender = "@outside"

// OutsideSender is outsideSender for the CLI, which stamps it.
const OutsideSender = outsideSender

// sendOrigin is who a send came from, as the sending initech stamped it
// (ini-x432): the agent's name, operatorSender, or "" when the sender's
// initech did not say (older than part 4) -- unknown, and held like an
// agent's. Urgent is send --urgent.
type sendOrigin struct {
	After    bool // Hold until the working agent is idle.
	Withdraw bool // A forwarded withdrawal never types its receipt.
	From     string
	Urgent   bool
	// Waiting: a caller waits on this send's verdict and tells the sender
	// itself (initech send), so a refusal before typing is said once, by the
	// verdict, not also by a line (ini-w6kr).
	Waiting bool
	// Unread: the wait for a readable input box is over, so the message is held.
	Unread bool
	// Msg: the message itself, once it is made. A re-send from a queue brings
	// its own, so it keeps its receipt (ini-yjcy).
	Msg *Message
	// Verify walks from the caller's connection to its process and reports
	// whether that is From. nil for a sender nobody can check: another
	// machine, another window, a schedule.
	Verify *senderCheck
}

// dndRuling is how do-not-disturb rules on one sender.
type dndRuling int

const (
	dndOriginThrough dndRuling = iota // not in it, the operator, or super --urgent: goes through now
	dndOriginRefused                  // --urgent from anyone but super: refused, nothing queued
	dndOriginWaits                    // anyone else: a send is held, a key is not delivered
)

// dndOrigin is the do-not-disturb rule on a sender, the one send and
// keystroke share: the operator always goes through, --urgent from super or
// from outside a pane (ini-slqv) breaks it
// (logged once: *broke is set when the break has been logged, so a sender
// judged twice logs once), --urgent from anyone else is refused, and anyone
// else waits. The verdict is set only for dndOriginRefused.
func (p *Pane) dndOrigin(o sendOrigin, broke *bool) (dndRuling, SendVerdict) {
	if !p.InDND() {
		return dndOriginThrough, SendVerdict{} // --urgent to an agent not in it is a plain send
	}
	switch {
	case o.From == operatorSender:
		return dndOriginThrough, SendVerdict{} // the operator always goes through
	case o.Urgent && (o.From == "super" || o.From == outsideSender):
		if !*broke {
			*broke = true
			who := "super"
			if o.From == outsideSender {
				who = "outside a pane"
			}
			line := "urgent from " + who + " broke do-not-disturb on " + p.name
			LogInfo("dnd", line, "pane", p.name)
			p.reportEvent(AgentEvent{Type: EventMessageSent, Pane: p.name, Detail: line, Time: time.Now()})
		}
		return dndOriginThrough, SendVerdict{}
	case o.Urgent:
		LogInfo("dnd", "NOT DELIVERED: --urgent from someone other than super or outside a pane", "pane", p.name, "from", o.From)
		return dndOriginRefused, SendVerdict{Outcome: DeliveryNotDelivered, Reason: dndOnlySuperReason}
	}
	return dndOriginWaits, SendVerdict{}
}

// dndGate is the do-not-disturb decision for one send: held, refused, or
// let through (false, nothing to return), by dndOrigin's rule.
func (p *Pane) dndGate(text string, enter bool, o sendOrigin, broke *bool) (SendVerdict, bool) {
	switch r, v := p.dndOrigin(o, broke); r {
	case dndOriginThrough:
		return SendVerdict{}, false
	case dndOriginRefused:
		return v, true
	}
	return p.holdIfDND(text, enter, o)
}

// dndOnlySuperReason is why an --urgent send from an agent other than super
// to an agent in do-not-disturb is refused; nothing is queued. (From outside
// a pane, --urgent breaks through too: the words name only the agents.)
const dndOnlySuperReason = "only super may break do-not-disturb"

// dndHeldLine is the sender's line for a message held for do-not-disturb:
// how long the agent has been in it, in the overlay's short form, and how
// many messages are queued ahead of this one.
func dndHeldLine(name string, age time.Duration, ahead int) string {
	n := fmt.Sprintf("%d messages ahead", ahead)
	if ahead == 1 {
		n = "1 message ahead"
	}
	return fmt.Sprintf("held: %s is in do-not-disturb (%s, %s)", name, shortAge(age), n)
}

// dndAge is how long the pane has been in do-not-disturb, and false when it
// is not.
func (p *Pane) dndAge(now time.Time) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.dnd {
		return 0, false
	}
	return now.Sub(p.dndSince), true
}

// dndFields is a pane's do-not-disturb as the list and patrol replies carry
// it: on or off, and the age in seconds while on. A pane another process
// runs answers nil for both: this process cannot know.
func dndFields(pv PaneView, now time.Time) (on *bool, ageSec *int) {
	p, ok := pv.(*Pane)
	if !ok {
		return nil, nil
	}
	age, in := p.dndAge(now)
	if in {
		s := int(age.Seconds())
		ageSec = &s
	}
	return &in, ageSec
}

// InDND reports whether the pane is in do-not-disturb.
func (p *Pane) InDND() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dnd
}

// startDND puts the pane in do-not-disturb with no timer of its own. It
// reports whether it was off.
func (p *Pane) startDND() bool {
	return p.startDNDFor(time.Now(), 0)
}

// startDNDFor is startDND with a timer: d > 0 ends it at now+d, replacing
// a timer already running; d == 0 keeps whatever timer runs (none: it ends
// at turn end). It reports whether it was off.
//
// The flag and the timer change in one step: the once-a-second tick must
// never see a timed do-not-disturb without its timer, or it would end it at
// turn end on an idle pane.
func (p *Pane) startDNDFor(now time.Time, d time.Duration) bool {
	return p.startDNDHold(now, d, false)
}

// startDNDHold is startDNDFor with until-off (ini-pt3j). What a second dnd on
// does: a plain one (no timer, not until-off) keeps whatever hold runs and
// never shortens it; a timer replaces a timer or an until-off; until-off
// replaces a timer. It reports whether the pane was off.
func (p *Pane) startDNDHold(now time.Time, d time.Duration, untilOff bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	was := p.dnd
	p.dnd = true
	if !was {
		p.dndSince = now
	}
	switch {
	case untilOff:
		p.dndUntilOff, p.dndUntil = true, time.Time{}
	case d > 0:
		p.dndUntilOff, p.dndUntil = false, now.Add(d)
	}
	return !was
}

// dndHold names the hold in force: "off" for until-off, an RFC3339 time for
// a timer, "" for until turn end or when not in do-not-disturb. It is the
// list reply's dnd_until (ini-pt3j).
func (p *Pane) dndHold() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case !p.dnd:
		return ""
	case p.dndUntilOff:
		return "off"
	case !p.dndUntil.IsZero():
		return p.dndUntil.Format(time.RFC3339)
	}
	return ""
}

// dndUntilField is dndHold for a PaneView: "" for one this process does not run.
func dndUntilField(pv PaneView) string {
	if p, ok := pv.(*Pane); ok {
		return p.dndHold()
	}
	return ""
}

// dndTimer is when the pane's do-not-disturb timer ends, and false when it
// has none.
func (p *Pane) dndTimer() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dndUntil, p.dnd && !p.dndUntil.IsZero()
}

// dndTurnEnded is the turn-end rule's reading of the pane: anything but
// running ends the turn -- idle, waiting on a dialog, background (quiet with
// a background job), suspended or dead. Deliberately not paneIsWorking,
// which keeps background in view as work (ini-fg1q): an agent that set
// do-not-disturb and went quiet with a job running has ended its turn.
func dndTurnEnded(p *Pane) bool {
	return p.Activity() != StateRunning
}

// endDNDIfDue ends do-not-disturb when its time has come: at the timer when
// one runs (turn end does not end it), else at turn end. Run once a second
// from maintainModal, in the TUI and the serve daemon alike. It reports
// whether it ended it.
func (p *Pane) endDNDIfDue(now time.Time) bool {
	p.mu.Lock()
	on, until, untilOff := p.dnd, p.dndUntil, p.dndUntilOff
	p.mu.Unlock()
	if !on || untilOff {
		return false // until-off ends only by dnd off or super's break
	}
	why := "timer"
	if until.IsZero() {
		if !dndTurnEnded(p) {
			return false
		}
		why = "turn end"
	} else if now.Before(until) {
		return false
	}
	held, was := p.endDND(now)
	if was {
		LogInfo("dnd", "do-not-disturb ended", "pane", p.name, "by", why, "held", held)
	}
	return was
}

// endDND takes the pane out of do-not-disturb and drains its queue, one
// message at a time, through the dialog drain. Held and dialog mail is
// marked released, so the dialog deadline counts from now, not from the
// quiet it sat through (an earlier release is replaced). It returns how many messages do-not-disturb held and
// whether the pane was in it.
func (p *Pane) endDND(now time.Time) (held int, was bool) {
	defer p.heldChanged() // the held file follows every change (ini-8rkg)
	p.mu.Lock()
	was = p.dnd
	p.dnd = false
	p.dndUntil = time.Time{}
	p.dndUntilOff = false
	if !was {
		// Never on: dialog mail keeps its own clock.
		p.mu.Unlock()
		return 0, false
	}
	for i := range p.messageQueue {
		m := &p.messageQueue[i]
		if m.DND || m.HeldForDialog {
			m.Released = now
		}
		if m.DND {
			held++
		}
	}
	p.mu.Unlock()
	p.startModalDrain()
	return held, was
}

// holdIfDND holds a send for a pane in do-not-disturb, reporting whether it
// did and the verdict the sender gets: held, or not delivered when the queue
// is full. A drain's own message that meets do-not-disturb (set again while
// the drain ran) goes back to the front with its time, and the drain stops
// (the ini-1898 re-hold rule).
func (p *Pane) holdIfDND(text string, enter bool, o sendOrigin) (SendVerdict, bool) {
	defer p.heldChanged() // the held file follows every change (ini-8rkg)
	native := 0
	if p.agentReader() != noAgentReader && p.InDND() {
		native = p.readAgentFrame().native
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.dnd {
		return SendVerdict{}, false
	}
	now := time.Now()
	held := SendVerdict{Outcome: DeliveryHeld, Reason: dndHeldLine(p.name, now.Sub(p.dndSince), len(p.messageQueue)+native) + ", " + heldWords}
	if m := p.redelivering; m != nil && m.Message == o.Msg {
		p.redelivering = nil
		p.messageQueue = append([]QueuedMessage{*m}, p.messageQueue...)
		held.Receipt = m.Receipt
		held.Reason = withReceipt(held.Reason, m.Receipt)
		return held, true
	}
	m := QueuedMessage{Message: o.message(text, enter), Since: now, DND: true, After: o.After}
	if limit := p.queueLimitLocked(m); limit != "" {
		LogInfo("dnd", "SEND NOT DELIVERED: do-not-disturb queue at its limit", "pane", p.name, "queued", len(p.messageQueue), "limit", limit)
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: queueRefusal(p.name, limit, p.dndWhenLocked())}, true
	}
	held.Receipt = m.Receipt
	held.Reason = withReceipt(held.Reason, m.Receipt)
	p.messageQueue = append(p.messageQueue, m)
	LogInfo("dnd", "held: do-not-disturb", "pane", p.name, "queued", len(p.messageQueue))
	defer p.noteReceipt(m, ReceiptHeld) // takes only the book's lock, never mu
	return held, true
}

// handleIPCDND is the dnd action, shared by the TUI and the serve daemon:
// Text "on" or "off" for the agent named by Target. The flag lives on the
// pane in this process only.
func handleIPCDND(h IPCHost, conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required"})
		return
	}
	if req.Text != "on" && req.Text != "off" {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("dnd takes on or off, not %q", req.Text)})
		return
	}
	pv, ok := h.FindPaneView(req.Target)
	if !ok {
		writeIPCResponse(conn, IPCResponse{Error: "shutting down"})
		return
	}
	if pv == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q not found", req.Target)})
		return
	}
	resp, _ := applyDND(pv, req)
	writeIPCResponse(conn, resp)
}

// applyDND is the operator key and command's common action. Alongside the
// command reply it returns the count released to the drain by an off action.
func applyDND(pv PaneView, req IPCRequest) (IPCResponse, int) {
	p, ok := pv.(*Pane)
	if !ok {
		return IPCResponse{Error: fmt.Sprintf(
			"%s runs in another window or on another machine; run initech dnd there", req.Target)}, 0
	}
	if req.Text == "on" {
		now := time.Now()
		d := time.Duration(req.ForSec) * time.Second // 0 or less: no timer
		if req.UntilOff && d > 0 {
			return IPCResponse{Error: "--for and --until-off cannot go together"}, 0
		}
		var notices []string
		p.startDNDHold(now, d, req.UntilOff)
		until, timed := p.dndTimer()
		untilOff := p.dndHold() == "off"
		if !timed && !untilOff && dndTurnEnded(p) {
			notices = append(notices, dndIdleNotice)
		}
		LogInfo("dnd", "do-not-disturb on", "pane", p.name, "until", until, "until_off", untilOff)
		line := fmt.Sprintf("do-not-disturb on for %s: messages from other agents wait until your turn ends or initech dnd off", p.name)
		switch {
		case untilOff:
			line = fmt.Sprintf("do-not-disturb on for %s until off: messages from other agents wait until initech dnd off", p.name)
		case timed:
			line = fmt.Sprintf("do-not-disturb on for %s until %s (%s): messages from other agents wait until then or initech dnd off",
				p.name, until.Format("15:04:05"), shortAge(until.Sub(now).Round(time.Second)))
		}
		return IPCResponse{OK: true, Data: line, Notices: notices}, 0
	}
	held, was := p.endDND(time.Now())
	if !was {
		return IPCResponse{OK: true, Data: fmt.Sprintf("%s was not in do-not-disturb", p.name)}, 0
	}
	LogInfo("dnd", "do-not-disturb off", "pane", p.name, "held", held)
	return IPCResponse{OK: true, Data: fmt.Sprintf(
		"do-not-disturb off for %s; %s delivering in order", p.name, heldCount(held))}, held
}

// dndToggleKey is the unshifted Alt/Option chord shown in the key table.
const dndToggleKey = 'h'

func (t *TUI) toggleFocusedDND() {
	pv := t.inputPane()
	if pv == nil {
		return
	}
	req := IPCRequest{Target: agentKey(pv), Text: "on", UntilOff: true}
	if p, ok := pv.(*Pane); ok && p.InDND() {
		req.Text = "off"
	}
	resp, held := applyDND(pv, req)
	t.cmd.error = resp.Error
	t.cmd.errorExpiry = time.Time{}
	if !resp.OK {
		return
	}
	switch {
	case req.Text == "on":
		t.cmd.notice = "dnd on, until off"
	case held > 0:
		t.cmd.notice = fmt.Sprintf("dnd off, %d held released", held)
	default:
		t.cmd.notice = "dnd off"
	}
	t.cmd.noticeUntil = time.Now().Add(time.Second)
}

// heldCount words a count of held messages.
func heldCount(n int) string {
	if n == 1 {
		return "1 held message"
	}
	return fmt.Sprintf("%d held messages", n)
}

// dndTitle is the ribbon badge of a pane in do-not-disturb: prefix (the
// number, name and marks) and the dnd mark, "dnd" when nothing is held and
// "dnd (N)" when N messages are. Column zero belongs to the running square.
// When the badge does not fit, the number wins over the word ("(N)"), and
// only then is the badge shortened, never the mark, even on a parked pane or
// a long name.
func dndTitle(prefix []rune, width, held int) string {
	marks := []string{" dnd"}
	if held > 0 {
		n := fmt.Sprintf("(%d)", held)
		marks = []string{" dnd " + n, " " + n}
	}
	room := width - 1 // column zero is the running square's
	for _, m := range marks {
		if len(prefix)+len(m) <= room {
			return string(prefix) + m + " "
		}
	}
	last := marks[len(marks)-1]
	if keep := room - len(last); keep > 0 {
		return string(prefix[:keep]) + last + " "
	}
	return last[1:] + " "
}

// heldBackCount is how many messages do-not-disturb holds back from the
// pane: its queue, and for an agent whose screen initech reads (Codex, agy)
// the messages the agent queued itself. It is the one count the ribbon's
// "dnd (N)" and initech status's queued_count show, and the number a held
// send's "N messages ahead" counts. A screen busy past the read budget keeps
// the last reading, so the number never drops the agent's own queue for a
// frame.
func (p *Pane) heldBackCount() int {
	n := p.QueuedMessageCount()
	r := p.agentReader()
	if r == noAgentReader {
		return n
	}
	if rows, ok := tryScreenRows(p); ok {
		p.nativeQueued.Store(int32(p.agentFrameFrom(rows).native))
	}
	return n + int(p.nativeQueued.Load())
}
