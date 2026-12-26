package tui

import (
	"fmt"
	"net"
	"slices"
	"strings"
)

// An agent reads and clears what waits for its own pane (ini-zq8f): initech dnd
// list and initech dnd clear. Neither touches do-not-disturb itself. A message can
// be cleared only when a list has shown it, whole: that is why its sender hears
// nothing, and why one that came later is never lost.

// The socket's names for the two. An initech that does not know them answers
// "unknown action" and changes nothing.
const (
	ActionDNDList  = "dnd_list"
	ActionDNDClear = "dnd_clear"
)

// ClearThrough in the request's Text means: everything in the list up to the one
// receipt named, that one included. Without it each receipt is named.
const ClearThrough = "through"

const nothingCleared = "nothing cleared: "

// heldItem is one message in the list. inFlight: a drain, a wake or the send path
// has it, so it may be typed at any moment.
type heldItem struct {
	QueuedMessage
	inFlight bool
}

// heldItemsLocked is what waits for the pane, in the order it would be typed: what
// is in hand first, then the queue. A watch line that is not yet marked handed is
// left out: its watch would send it again. The caller holds p.mu.
func (p *Pane) heldItemsLocked() []heldItem {
	var out []heldItem
	add := func(m QueuedMessage, inFlight bool) {
		if m.Message == nil || m.watchPending || slices.ContainsFunc(out, func(o heldItem) bool { return o.Receipt == m.Receipt }) {
			return
		}
		if r, ok := p.book().lookup(p.name, m.Receipt); inFlight && ok && ended(r.State) {
			return // it went in; only its mark is still there
		}
		out = append(out, heldItem{m, inFlight})
	}
	for _, m := range []*QueuedMessage{p.redelivering, p.heldTyping} {
		if m != nil {
			add(*m, true)
		}
	}
	if e := p.heldBox; e != nil && e.WentIn == nil {
		m := waitingFrom(restoredMessage(*e), e.Time)
		m.DND, m.HeldForDialog, m.HeldForAgent = e.Kind == heldKindDND, e.Kind == heldKindDialog, e.Kind == heldKindAgent
		add(m, true)
	}
	for _, m := range p.heldInHand {
		add(m, true)
	}
	for _, m := range p.messageQueue {
		add(m, false)
	}
	return out
}

// listHeld words the list and marks what it shows as listed.
func (p *Pane) listHeld() string {
	hold := p.dndWords()
	p.mu.Lock()
	items := p.heldItemsLocked()
	shown := map[string]bool{}
	last := ""
	for _, it := range items {
		if !it.inFlight {
			shown[it.Receipt], last = true, it.Receipt
		}
	}
	for i := range p.messageQueue {
		if shown[p.messageQueue[i].Receipt] {
			p.messageQueue[i].listed = true
		}
	}
	p.mu.Unlock()
	if len(items) == 0 {
		return "nothing is held for " + p.name
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s held for %s, %s\n", messageCount(len(items)), p.name, hold)
	for i, it := range items {
		at := it.Arrived
		if at.IsZero() {
			at = it.Since
		}
		fmt.Fprintf(&b, "\n%d. from %s, %s, %s (receipt %s)", i+1, senderName(it.From), at.Local().Format("01-02 15:04"), heldForWords(it.QueuedMessage), it.Receipt)
		if it.inFlight {
			b.WriteString(", being typed, cannot be cleared")
		}
		// Indented, so that no message can pass for a line of the list.
		b.WriteString("\n    " + strings.ReplaceAll(it.Text, "\n", "\n    ") + "\n")
	}
	if last != "" {
		fmt.Fprintf(&b, "\nTo clear these %d: initech dnd clear --through %s", len(shown), last)
	}
	return strings.TrimRight(b.String(), "\n")
}

// clearHeld takes the named messages out of the queue, or with through all listed
// ones up to the one named. All of them or none. It never touches do-not-disturb.
func (p *Pane) clearHeld(ids []string, through bool) (string, error) {
	if len(ids) == 0 || through && len(ids) != 1 {
		return "", fmt.Errorf("name what to clear: --through <receipt>, or receipts from initech dnd list")
	}
	p.mu.Lock()
	items := p.heldItemsLocked()
	pick := map[string]bool{}
	for _, id := range ids {
		at := slices.IndexFunc(items, func(it heldItem) bool { return it.Receipt == id })
		var why string
		switch {
		case at < 0 || id == "":
			why = fmt.Sprintf("no message %s is held for %s", id, p.name)
		case items[at].inFlight:
			why = id + " is being typed now; run initech dnd list again"
		case !items[at].listed:
			why = id + " was not in your list yet; run initech dnd list again"
		}
		if why != "" {
			p.mu.Unlock()
			return "", fmt.Errorf("%s%s", nothingCleared, why)
		}
		pick[id] = true
		for _, it := range items[:at] {
			if through && !it.inFlight && it.listed {
				pick[it.Receipt] = true
			}
		}
	}
	var gone, keep []QueuedMessage
	var places []int
	for i, m := range p.messageQueue {
		if pick[m.Receipt] && !m.watchPending {
			gone, places = append(gone, m), append(places, i)
		} else {
			keep = append(keep, m)
		}
	}
	p.messageQueue = keep
	p.mu.Unlock()

	// The file first: no receipt says "cleared" of a message a restart would type.
	if !p.heldOnDisk() {
		p.mu.Lock()
		for i, m := range gone {
			p.messageQueue = slices.Insert(p.messageQueue, min(places[i], len(p.messageQueue)), m)
		}
		p.mu.Unlock()
		p.heldChanged()
		return "", fmt.Errorf("%sthe held file could not be written; a restart would type them", nothingCleared)
	}
	for _, m := range gone {
		p.noteReceipt(m, ReceiptCleared)
	}
	LogInfo("dnd", "held messages cleared by their agent", "pane", p.name, "cleared", len(gone), "still_held", len(items)-len(gone))
	stays := "do-not-disturb is off"
	if p.InDND() {
		stays = "do-not-disturb stays on"
	}
	return fmt.Sprintf("cleared %s for %s, not typed; %d still held; %s", messageCount(len(gone)), p.name, len(items)-len(gone), stays), nil
}

// clearedWords is what somebody who asks for a cleared message is told.
func (r ReceiptState) clearedWords() string {
	return fmt.Sprintf("%s read it in its held list and cleared it at %s%s", r.Pane, r.At.Local().Format("15:04"), clearedSuffix)
}

// clearedSuffix ends clearedWords; a watch that ends with it is not told to super.
const clearedSuffix = "; it was not typed"

func messageCount(n int) string {
	if n == 1 {
		return "1 message"
	}
	return fmt.Sprintf("%d messages", n)
}

// dndWords says how the pane's do-not-disturb stands and ends.
func (p *Pane) dndWords() string {
	if !p.InDND() {
		return "do-not-disturb off"
	}
	switch until, timed := p.dndTimer(); {
	case p.dndHold() == "off":
		return "do-not-disturb on until off"
	case timed:
		return "do-not-disturb on until " + until.Local().Format("15:04")
	}
	return "do-not-disturb on until its turn ends"
}

// heldForWords says what a message waits for.
func heldForWords(m QueuedMessage) string {
	switch {
	case m.DND:
		return "do-not-disturb"
	case m.HeldForDialog:
		return "an open dialog"
	case m.After:
		return "the end of its turn"
	case m.HeldForAgent:
		return "a free input box"
	}
	return "its turn in the queue"
}

// handleIPCDNDHeld is both actions, shared by the TUI and the serve daemon. The
// caller is the pane's own agent: do-not-disturb's courtesy, INITECH_AGENT.
func handleIPCDNDHeld(h IPCHost, conn net.Conn, req IPCRequest) {
	fail := func(why string) { writeIPCResponse(conn, IPCResponse{Error: why}) }
	if req.Target == "" {
		fail("target is required")
		return
	}
	if req.From != req.Target {
		fail(fmt.Sprintf("an agent lists and clears only its own held messages; %q is not %s", req.From, req.Target))
		return
	}
	pv, ok := h.FindPaneView(req.Target)
	if !ok {
		fail("shutting down")
		return
	}
	if pv == nil {
		fail(fmt.Sprintf("pane %q not found", req.Target))
		return
	}
	p, ok := pv.(*Pane)
	if !ok {
		fail(fmt.Sprintf("%s runs in another window or on another machine; run initech dnd there", req.Target))
		return
	}
	if req.Action == ActionDNDList {
		writeIPCResponse(conn, IPCResponse{OK: true, Data: p.listHeld()})
		return
	}
	line, err := p.clearHeld(req.Items, req.Text == ClearThrough)
	if err != nil {
		fail(err.Error())
		return
	}
	writeIPCResponse(conn, IPCResponse{OK: true, Data: line})
}
