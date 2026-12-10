package tui

// agent_order.go carries window 1's agent order to every window attached to
// it (ini-vlq4), so a second window numbers window 1's agents as window 1
// does. Window 1 sends the names of its agents, in its overlay order, on the
// control stream each window already has: at connect, after the lists, and
// on every change of that order. A window re-stamps each of window 1's panes
// from it. The message carries nothing but names window 2 already has. A
// window that predates the action ignores it, as it ignores every action it
// does not know, and keeps the order hello_ok gave it.

import (
	"net"
	"slices"
	"sort"
	"sync"
)

// agentOrderAction is the control message carrying window 1's agent order.
const agentOrderAction = "agent_order"

// agentOrderMsg is the message as written: the action and the names.
type agentOrderMsg struct {
	Action string   `json:"action"`
	Names  []string `json:"names"`
}

// setAgentOrder records window 1's order and sends it to every attached
// window, each under its control-stream lock.
func (w *windowServer) setAgentOrder(names []string) {
	if w == nil || w.daemon == nil {
		return
	}
	d := w.daemon
	d.orderMu.Lock()
	defer d.orderMu.Unlock()
	d.agentOrder = append([]string(nil), names...)
	d.sessionsMu.Lock()
	type cw struct {
		ctrl net.Conn
		mu   *sync.Mutex
	}
	var writers []cw
	for o, c := range d.clients {
		writers = append(writers, cw{ctrl: c, mu: d.clientCtrlMu[o]})
	}
	d.sessionsMu.Unlock()
	msg := agentOrderMsg{Action: agentOrderAction, Names: d.agentOrder}
	for _, cw := range writers {
		writeLocked(cw.ctrl, cw.mu, msg)
	}
}

// sendAgentOrder sends the last order to one window that has just connected.
// Nothing when no order was set (a serve daemon, or before window 1 numbered
// its agents).
func (d *Daemon) sendAgentOrder(ctrl net.Conn, mu *sync.Mutex) {
	d.orderMu.Lock()
	defer d.orderMu.Unlock()
	if d.agentOrder == nil {
		return
	}
	writeLocked(ctrl, mu, agentOrderMsg{Action: agentOrderAction, Names: d.agentOrder})
}

// publishAgentOrder sends window 1's agent order to its windows when it
// differs from the order last sent. Window 1 only; main goroutine.
func (t *TUI) publishAgentOrder() {
	if t.windowSrv == nil || !t.isFleetAuthority() {
		return
	}
	names := make([]string, 0, len(t.panes))
	for _, p := range t.panes {
		if lp, ok := p.(*Pane); ok { // a *Pane is always this machine's
			names = append(names, lp.Name())
		}
	}
	if t.sentAgentOrder != nil && slices.Equal(names, t.sentAgentOrder) {
		return
	}
	t.sentAgentOrder = names
	t.windowSrv.setAgentOrder(names)
}

// applyServedAgentOrder keeps the order a peer sent and re-stamps that peer's
// panes from it. It saves nothing: a second window never writes window 1's
// order or groups. Main goroutine.
func (t *TUI) applyServedAgentOrder(peerName string, names []string) {
	if t.servedAgentOrder == nil {
		t.servedAgentOrder = make(map[string][]string)
	}
	t.servedAgentOrder[peerName] = append([]string(nil), names...)
	t.restampServedOrder(peerName)
}

// restampServedOrder numbers peerName's panes from the order it last sent.
// A listed agent takes its place in the list, so a name this window does not
// show (hidden here, or not yet attached) keeps its number and shifts no one,
// and the numbers match window 1's. A shown pane the list leaves out comes
// after the listed ones, in its current order. Panes of another machine keep
// numbering after the local fleet (paneNumber). No order sent: nothing
// changes, and the hello_ok numbers stand. Main goroutine.
func (t *TUI) restampServedOrder(peerName string) {
	names, ok := t.servedAgentOrder[peerName]
	if !ok {
		return
	}
	var shown []*RemotePane
	for _, p := range t.panes {
		if rp, ok := p.(*RemotePane); ok && rp.Host() == peerName && !paneIsRemoteMachine(rp) {
			shown = append(shown, rp)
		}
	}
	at := make(map[string]int, len(names))
	for i, n := range names {
		if _, dup := at[n]; !dup {
			at[n] = i
		}
	}
	var rest []*RemotePane
	for _, rp := range shown {
		if i, listed := at[rp.Name()]; listed {
			rp.fleetNum = i + 1
		} else {
			rest = append(rest, rp)
		}
	}
	// The left-out panes keep their relative order: by the number each had,
	// unnumbered ones last, ties in pane order.
	sort.SliceStable(rest, func(a, b int) bool {
		na, nb := rest[a].FleetIdx(), rest[b].FleetIdx()
		if (na < 0) != (nb < 0) {
			return nb < 0
		}
		return na < nb
	})
	for k, rp := range rest {
		rp.fleetNum = len(names) + k + 1
	}
}
