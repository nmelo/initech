//go:build !windows

package tui

import (
	"bufio"
	"encoding/json"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// readAgentOrder reads control messages, from the connection's one scanner,
// until an agent_order.
func readAgentOrder(t *testing.T, ctrl net.Conn, sc *bufio.Scanner) []string {
	t.Helper()
	for stripScan(ctrl, sc) {
		var m agentOrderMsg
		if json.Unmarshal(sc.Bytes(), &m) == nil && m.Action == agentOrderAction {
			return m.Names
		}
	}
	t.Fatalf("no agent_order: %v", sc.Err())
	return nil
}

// readNextOrder reads agent_order messages until one differs from prev. A
// repeat of the order already received is the connect-time send meeting a
// broadcast of the same order (both under orderMu, so the last frame is
// always the latest); it changes nothing in window 2.
func readNextOrder(t *testing.T, ctrl net.Conn, sc *bufio.Scanner, prev []string) []string {
	t.Helper()
	for {
		got := readAgentOrder(t, ctrl, sc)
		if !reflect.DeepEqual(got, prev) {
			return got
		}
	}
}

// window1Fleet is jnb2's window-1 fleet behind a real window server.
func window1Fleet(t *testing.T) (*TUI, string) {
	t.Helper()
	tu := jnb2Fleet(t)
	var local []*Pane
	for _, p := range tu.panes {
		local = append(local, p.(*Pane))
	}
	ws, addr := startTestWindowServer(t, local)
	tu.windowSrv = ws
	return tu, addr
}

// AC2 on the wire: window 1 sends its order to a connected window on every
// change (a move within a column, a move between groups, an add, a remove),
// and nothing when the order did not change; a window connecting later gets
// the current order at connect.
func TestAgentOrder_WindowOneSendsItOnEveryChange(t *testing.T) {
	tu, addr := window1Fleet(t)
	session, ctrl, sc := stripDial(t, addr, "window-2")
	defer session.Close()
	defer ctrl.Close()

	tu.saveLayoutIfConfigured()
	if got := readAgentOrder(t, ctrl, sc); !reflect.DeepEqual(got, w1Order) {
		t.Fatalf("first order %v, want %v", got, w1Order)
	}
	// No change: nothing sent. The stored order is the same slice, so
	// setAgentOrder did not run.
	tu.windowSrv.daemon.orderMu.Lock()
	stored := &tu.windowSrv.daemon.agentOrder[0]
	tu.windowSrv.daemon.orderMu.Unlock()
	tu.saveLayoutIfConfigured()
	tu.windowSrv.daemon.orderMu.Lock()
	same := stored == &tu.windowSrv.daemon.agentOrder[0]
	tu.windowSrv.daemon.orderMu.Unlock()
	if !same {
		t.Fatal("a save that changed no order sent one")
	}
	prev := w1Order
	steps := []struct {
		name string
		do   func()
		want []string
	}{
		{"move within a column", func() {
			tu.movePane(indexOfPane(tu, "lead1"), indexOfPane(tu, "pm"))
			tu.agentsPersistOrder()
		}, []string{"super", "lead1", "pm", "ios", "eng4", "eng5", "qa1", "qa2"}},
		{"move between groups", func() {
			tu.agentsGrabSplice(indexOfPane(tu, "ios"), indexOfPane(tu, "eng5"), "eng", true)
		}, []string{"super", "lead1", "pm", "eng4", "eng5", "ios", "qa1", "qa2"}},
		{"add", func() {
			tu.panes = append(tu.panes, testPane("eng6"))
			tu.ensureGroups(true)
		}, []string{"super", "lead1", "pm", "eng4", "eng5", "ios", "eng6", "qa1", "qa2"}},
		{"remove", func() {
			i := indexOfPane(tu, "pm")
			tu.panes = append(tu.panes[:i], tu.panes[i+1:]...)
			tu.saveLayoutIfConfigured()
		}, []string{"super", "lead1", "eng4", "eng5", "ios", "eng6", "qa1", "qa2"}},
	}
	for _, s := range steps {
		s.do()
		if got := readNextOrder(t, ctrl, sc, prev); !reflect.DeepEqual(got, s.want) {
			t.Fatalf("after %s: window 2 got %v, want %v", s.name, got, s.want)
		}
		prev = s.want
	}

	late, lctrl, lsc := stripDial(t, addr, "window-3")
	defer late.Close()
	defer lctrl.Close()
	if got := readAgentOrder(t, lctrl, lsc); !reflect.DeepEqual(got, steps[len(steps)-1].want) {
		t.Fatalf("at connect: %v, want the current order", got)
	}
}

// A second window never publishes: only window 1 sends its order.
func TestAgentOrder_OnlyWindowOneSendsIt(t *testing.T) {
	tu, _ := window1Fleet(t)
	tu.windowID = "window-2"
	tu.applyOverlayOrder()
	if tu.sentAgentOrder != nil || tu.windowSrv.daemon.agentOrder != nil {
		t.Fatalf("a second window published %v", tu.sentAgentOrder)
	}
}

// pm's placement proof: a new window 2 connecting, through its real peer
// manager, to a window 1 whose order differs from creation order shows the
// overlay order right after connect, with no change made after it. The
// callbacks are wired after the manager is made, as tui.go does.
func TestAgentOrder_ANewWindowShowsTheOrderRightAfterConnect(t *testing.T) {
	w1 := jnb2Fleet(t)
	defer w1.startWindowListener(&config.Project{WindowListen: "127.0.0.1:0", Token: testWindowToken}, "test", nil)()
	if w1.windowSrv == nil {
		t.Fatal("no listener")
	}
	w1.saveLayoutIfConfigured() // window 1 numbers by its overlay before anyone connects
	if reflect.DeepEqual(w1.sentAgentOrder, hireOrder) {
		t.Fatal("precondition: the overlay order must differ from creation order")
	}

	panesCh := make(chan []PaneView, 4)
	orderCh := make(chan []string, 4)
	quit := make(chan struct{})
	pm := newPeerManager(&config.Project{PeerName: "window-2", Remotes: map[string]config.Remote{WindowOnePeerName: {Addr: w1.windowSrv.Addr(), Token: testWindowToken}}},
		func(peer string, ps []PaneView, connected bool) {
			if peer == WindowOnePeerName && connected && len(ps) > 0 {
				panesCh <- ps
			}
		}, nil, quit)
	defer func() { close(quit); pm.wait() }()
	pm.SetOnAgentOrder(func(peer string, names []string) { orderCh <- names })

	var panes []PaneView
	var names []string
	for panes == nil || names == nil {
		select {
		case panes = <-panesCh:
		case names = <-orderCh:
		case <-time.After(stripReadBound): // hang guard, not a timing
			t.Fatalf("after connect: panes %d, order %v", len(panes), names)
		}
	}
	w2 := newTestTUI()
	w2.windowID = "window-2"
	w2.layoutState.Mode = LayoutGrid
	w2.layoutState.GridCols, w2.layoutState.GridRows = 4, 2
	w2.handlePeerUpdate(WindowOnePeerName, panes, true)
	w2.applyServedAgentOrder(WindowOnePeerName, names)
	got := map[string]int{}
	for i, p := range w2.panes {
		got[p.Name()] = w2.agentsGridNumber(i) + 1
	}
	for i, n := range w1Order {
		if got[n] != i+1 {
			t.Errorf("right after connect, window 2 numbers %s as %d, want %d (window 1's overlay)", n, got[n], i+1)
		}
	}
}
