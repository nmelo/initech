package tui

// Window 1 sends its overlay order after replay and on each change. Older
// viewers ignore the action and keep the creation order from hello_ok.

import (
	"maps"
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

// setAgentOrder records window 1's order and wakes the sender. It never
// writes: window 1's main loop calls it, and a window that stops reading
// must not stall that loop. The latest order wins: changes made while the
// sender is busy are sent once, as the newest.
func (w *windowServer) setAgentOrder(names []string) {
	if w == nil || w.daemon == nil {
		return
	}
	d := w.daemon
	d.orderMu.Lock()
	d.agentOrder = slices.Clone(names) // [] clears the order, nil means none sent yet
	kick := d.orderKick
	d.orderMu.Unlock()
	if kick != nil {
		select {
		case kick <- struct{}{}:
		default: // already woken; it sends the newest order
		}
	}
}

// startOrderSender starts the one goroutine that writes window 1's order to
// its attached windows, each under that window's control lock, and returns
// its stop. A window server made without it (tests) keeps the order only.
func (d *Daemon) startOrderSender(safeGo func(func())) (stop func()) {
	kick := make(chan struct{}, 1)
	quit := make(chan struct{})
	d.orderMu.Lock()
	d.orderKick = kick
	d.orderClients = make(map[net.Conn]*sync.Mutex)
	d.orderMu.Unlock()
	safeGo(func() {
		for {
			select {
			case <-quit:
				return
			case <-kick:
			}
			d.orderMu.Lock()
			writers := maps.Clone(d.orderClients)
			d.orderMu.Unlock()
			for ctrl, mu := range writers {
				d.writeLatestOrder(ctrl, mu)
			}
		}
	})
	var once sync.Once
	return func() { once.Do(func() { close(quit) }) }
}

// subscribeAgentOrder starts updates only after the client has readied its
// panes. The general clients map includes peers still waiting for hello_ok.
// Register before reading the latest order so a concurrent move cannot be lost.
func (d *Daemon) subscribeAgentOrder(ctrl net.Conn, mu *sync.Mutex) func() {
	d.orderMu.Lock()
	if d.orderClients == nil || ctrl == nil {
		d.orderMu.Unlock()
		return func() {}
	}
	d.orderClients[ctrl] = mu
	d.orderMu.Unlock()
	d.writeLatestOrder(ctrl, mu)
	return func() {
		d.orderMu.Lock()
		delete(d.orderClients, ctrl)
		d.orderMu.Unlock()
	}
}

// writeLatestOrder writes the newest order to one window under its control
// lock. orderMu is held only to read the order, never across the write, so a
// window that stops reading blocks only its own lock. Reading inside the
// window's lock is what keeps each window's last frame the newest order,
// whichever of the connect send and the sender writes last.
func (d *Daemon) writeLatestOrder(ctrl net.Conn, mu *sync.Mutex) {
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	d.orderMu.Lock()
	names := d.agentOrder
	d.orderMu.Unlock()
	if names == nil {
		return
	}
	writeJSON(ctrl, agentOrderMsg{Action: agentOrderAction, Names: names}) //nolint:errcheck // a dead window is dropped by its own reader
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

// applyServedAgentOrder changes only the viewer's numbers. The viewer
// keeps its own arrangement and saves nothing. Main goroutine.
func (t *TUI) applyServedAgentOrder(peerName string, names []string) {
	if t.servedAgentOrder == nil {
		t.servedAgentOrder = make(map[string][]string)
	}
	t.servedAgentOrder[peerName] = append([]string(nil), names...)
	t.restampServedOrder(peerName)
	// Ribbons draw the Index copied into the plan at layout time.
	t.applyLayout()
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
