package tui

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/hashicorp/yamux"
	"github.com/nmelo/initech/internal/config"
)

// A second window numbers window 1's agents as window 1 does, from
// the agent_order window 1 sends at connect and on every change of its
// overlay order.

// w1Order is window 1's overlay order for the hireOrder fleet (columns core,
// eng, qa).
var w1Order = []string{"super", "pm", "lead1", "ios", "eng4", "eng5", "qa1", "qa2"}

// w2Fleet is a second window showing window 1's agents, numbered from the
// hello list (creation order), as today.
func w2Fleet(t *testing.T, names ...string) *TUI {
	t.Helper()
	if len(names) == 0 {
		names = hireOrder
	}
	tu := newTestTUI()
	tu.windowID = "window-2"
	tu.projectRoot = t.TempDir()
	tu.layoutState.Mode = LayoutGrid
	tu.layoutState.GridCols, tu.layoutState.GridRows = 4, 3
	for _, n := range names {
		i := indexIn(hireOrder, n)
		tu.panes = append(tu.panes, &RemotePane{name: n, host: WindowOnePeerName, alive: true, fleetNum: i + 1})
	}
	return tu
}

func indexIn(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

// AC1: window 1's order arrives; window 2's numbers follow it, on the grid
// and on every ribbon (red at base: creation order, lead1 7).
func TestAgentOrder_TheSecondWindowNumbersFollowWindowOnesOrder(t *testing.T) {
	tu := w2Fleet(t)
	tu.applyServedAgentOrder(WindowOnePeerName, w1Order)
	got := numbersOf(t, tu)
	for i, n := range w1Order {
		if got[n] != i+1 {
			t.Errorf("%s is %d in window 2, want %d as in window 1", n, got[n], i+1)
		}
	}
}

// Feed-it-nothing: an order equal to the hello list changes no number, and
// with no order at all the hello numbers stand.
func TestAgentOrder_AnOrderEqualToHelloChangesNothing(t *testing.T) {
	tu := w2Fleet(t)
	tu.restampServedOrder(WindowOnePeerName) // no order yet
	before := numbersOf(t, tu)
	tu.applyServedAgentOrder(WindowOnePeerName, hireOrder)
	if after := numbersOf(t, tu); !reflect.DeepEqual(before, after) {
		t.Fatalf("hello-order list renumbered: before %v after %v", before, after)
	}
	for i, n := range hireOrder {
		if before[n] != i+1 {
			t.Fatalf("with no order, %s is %d, want its hello place %d", n, before[n], i+1)
		}
	}
}

// An agent window 2 does not show (hidden there) keeps its slot: the others
// keep window 1's numbers.
func TestAgentOrder_AnAgentThisWindowDoesNotShowShiftsNoOne(t *testing.T) {
	var shown []string
	for _, n := range hireOrder {
		if n != "pm" {
			shown = append(shown, n)
		}
	}
	tu := w2Fleet(t, shown...)
	tu.applyServedAgentOrder(WindowOnePeerName, w1Order)
	got := numbersOf(t, tu)
	if got["lead1"] != 3 || got["super"] != 1 || got["qa2"] != 8 {
		t.Fatalf("numbers %v, want super 1, lead1 3, qa2 8 as in window 1 (pm not shown here)", got)
	}
}

// Partial list: a name window 2 does not know is ignored, and a pane the list
// leaves out comes after the listed ones in its current order.
func TestAgentOrder_APartialListNeverScramblesNumbers(t *testing.T) {
	tu := w2Fleet(t)
	tu.applyServedAgentOrder(WindowOnePeerName, w1Order)
	tu.applyServedAgentOrder(WindowOnePeerName, []string{"qa2", "ghost", "super", "pm"})
	got := numbersOf(t, tu)
	want := map[string]int{"qa2": 1, "super": 3, "pm": 4, // listed, by place; ghost holds 2
		"lead1": 5, "ios": 6, "eng4": 7, "eng5": 8, "qa1": 9} // left out, in their order
	for n, w := range want {
		if got[n] != w {
			t.Errorf("%s is %d, want %d (all: %v)", n, got[n], w, got)
		}
	}
}

// AC2: a pane that attaches after the order (an add whose order arrived
// first) takes its listed place.
func TestAgentOrder_APaneThatArrivesAfterTheOrderTakesItsPlace(t *testing.T) {
	tu := w2Fleet(t)
	order := []string{"super", "pm", "lead1", "ios", "eng4", "eng5", "eng6", "qa1", "qa2"}
	tu.applyServedAgentOrder(WindowOnePeerName, order)
	tu.handlePeerPaneAdded(WindowOnePeerName, &RemotePane{name: "eng6", host: WindowOnePeerName, alive: true})
	got := numbersOf(t, tu)
	if got["eng6"] != 7 || got["qa1"] != 8 || got["qa2"] != 9 {
		t.Fatalf("numbers %v, want eng6 7, qa1 8, qa2 9", got)
	}
}

// Another machine's agents keep numbering after window 1's fleet.
func TestAgentOrder_AnotherMachinesAgentsStayAfter(t *testing.T) {
	tu := w2Fleet(t)
	far := &RemotePane{name: "pm", host: "far", alive: true, fleetNum: 1}
	tu.panes = append(tu.panes, far)
	tu.applyServedAgentOrder(WindowOnePeerName, w1Order)
	if far.fleetNum != 1 {
		t.Fatalf("another machine's pane was re-stamped to %d", far.fleetNum)
	}
	if n := tu.agentsGridNumber(len(tu.panes)-1) + 1; n != 9 {
		t.Fatalf("far:pm is %d, want 9 after window 1's eight", n)
	}
}

// Window 2 saves nothing from agent_order: no layout file, no order or groups.
func TestAgentOrder_TheSecondWindowSavesNothing(t *testing.T) {
	tu := w2Fleet(t)
	tu.applyServedAgentOrder(WindowOnePeerName, w1Order)
	if tu.layoutState.Order != nil || tu.layoutState.GroupOf != nil || tu.layoutState.Groups != nil {
		t.Fatalf("window 2 wrote arrangement: order %v groups %v group_of %v", tu.layoutState.Order, tu.layoutState.Groups, tu.layoutState.GroupOf)
	}
	if _, err := os.Stat(filepath.Join(tu.projectRoot, ".initech", "layout.yaml")); !os.IsNotExist(err) {
		t.Fatalf("window 2 wrote a layout file: %v", err)
	}
}

// The window 2 mux keeps agent_order lossless and in order, on the queue the
// strips use, never the drop-oldest events buffer.
func TestAgentOrder_TheViewerQueuesItLosslessly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer a.Close()
		m := NewControlMux(b)
		defer m.Close()
		go writeJSON(a, agentOrderMsg{Action: agentOrderAction, Names: []string{"super", "pm"}})
		synctest.Wait()
		select {
		case <-m.Announcements():
		case ev := <-m.Events():
			t.Fatalf("agent_order went to the events buffer: %+v", ev)
		default:
			t.Fatal("no announcement")
		}
		got := m.TakeAnnouncements()
		if len(got) != 1 || got[0].Action != agentOrderAction || !reflect.DeepEqual(got[0].Names, []string{"super", "pm"}) {
			t.Fatalf("announcements %+v", got)
		}
	})
}

// consumeEvents hands agent_order to the callback, with the peer.
func TestAgentOrder_ConsumeEventsDeliversIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, client := net.Pipe()
		defer server.Close()
		defer client.Close()
		mux := NewControlMux(client)
		defer mux.Close()
		got := make(chan []string, 1)
		done := make(chan struct{})
		pm := &peerManager{quit: make(chan struct{}), onAgentOrder: func(peer string, names []string) {
			if peer == WindowOnePeerName {
				got <- names
			}
		}}
		go pm.consumeEvents(WindowOnePeerName, &peerConn{mux: mux}, done)
		defer close(done)
		writeJSON(server, agentOrderMsg{Action: agentOrderAction, Names: w1Order})
		synctest.Wait()
		select {
		case names := <-got:
			if !reflect.DeepEqual(names, w1Order) {
				t.Fatalf("callback got %v", names)
			}
		default:
			t.Fatal("agent_order never reached the callback")
		}
	})
}

// AC3, mixed versions: a window that does not know an action (as one older
// than agent_order does not know it) passes over it, keeps its connection,
// and applies the next event. replay_start and replay_done, which the mux
// now reads from the handshake's buffer (AC6), are passed over the same way.
func TestAgentOrder_AWindowThatDoesNotKnowTheActionPassesOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, action := range []string{"a_later_action", agentOrderAction, "replay_start", "replay_done"} {
			server, client := net.Pipe()
			mux := NewControlMux(client)
			status := make(chan string, 1)
			done := make(chan struct{})
			// No onAgentOrder: the window has no handler for it, as an older one.
			pm := &peerManager{quit: make(chan struct{}), onAgentStatus: func(name string, _ []string, _ string, _ string, _ string, _ WaitingState, _ bool) {
				status <- name
			}}
			pc := &peerConn{mux: mux}
			go pm.consumeEvents(WindowOnePeerName, pc, done)
			writeJSON(server, ControlResp{Action: action, Names: w1Order})
			writeJSON(server, ControlResp{Action: agentStatusAction, Name: "eng1"})
			synctest.Wait()
			select {
			case n := <-status:
				if n != "eng1" {
					t.Errorf("%s: next event for %q", action, n)
				}
			default:
				t.Fatalf("%s: the event after it was never applied", action)
			}
			if pc.evicted.Load() {
				t.Errorf("%s: the window dropped its connection", action)
			}
			select {
			case <-mux.Done():
				t.Errorf("%s: the control stream closed", action)
			default:
			}
			close(done)
			mux.Close()
			server.Close()
		}
	})
}

// An order that arrives before the TUI wired its callback (the manager
// connects as soon as it is made) is delivered when the callback is set.
func TestAgentOrder_AnOrderBeforeTheCallbackIsDeliveredWhenItIsSet(t *testing.T) {
	pm := &peerManager{}
	pm.deliverAgentOrder(WindowOnePeerName, w1Order)
	var got []string
	pm.SetOnAgentOrder(func(peer string, names []string) {
		if peer == WindowOnePeerName {
			got = names
		}
	})
	if !reflect.DeepEqual(got, w1Order) {
		t.Fatalf("callback set after the order got %v, want %v", got, w1Order)
	}
}

// burstAfterStreamMap writes stream_map and the frames behind it in ONE
// write, so the handshake scanner reads them all at once: the case where a
// quick replay put window 1's connect frames in the same read as stream_map.
func burstAfterStreamMap(t *testing.T, w net.Conn, frames ...any) {
	t.Helper()
	var buf []byte
	for _, f := range append([]any{StreamMapMsg{Action: "stream_map", Streams: map[uint32]string{3: "eng1"}}}, frames...) {
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(append(buf, b...), '\n')
	}
	go w.Write(buf)
}

// AC6: the strips and the order window 1 writes at connect reach window 2
// even when they arrive in the same read as stream_map: the mux reads on
// with the handshake's scanner. Red with a fresh scanner (as shipped before
// this change): the strip and the order were lost in the first scanner's
// buffer.
func TestAgentOrder_ConnectTimeStripsAndOrderAreApplied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server, client := net.Pipe()
		defer server.Close()
		defer client.Close()
		burstAfterStreamMap(t, server,
			ControlResp{Action: "replay_start"},
			ControlResp{Action: "replay_done"},
			stripMsg{Action: stripAction, Name: "eng1", Items: []string{"one", "two"}},
			agentOrderMsg{Action: agentOrderAction, Names: w1Order})

		sc := NewIPCScanner(client)
		if _, err := readStreamMap(sc, WindowOnePeerName, &HelloOKMsg{}); err != nil {
			t.Fatal(err)
		}
		mux := newControlMuxFrom(client, sc)
		defer mux.Close()
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		shown := NewRemotePane("eng1", WindowOnePeerName, a, drainedMux(t), 80, 24)
		defer shown.Close()
		pc := &peerConn{mux: mux, panes: []PaneView{shown}}
		order := make(chan []string, 1)
		pm := &peerManager{quit: make(chan struct{}), onAgentOrder: func(_ string, names []string) { order <- names }}
		done := make(chan struct{})
		defer close(done)
		go pm.consumeEvents(WindowOnePeerName, pc, done)

		synctest.Wait()
		select {
		case names := <-order:
			if !reflect.DeepEqual(names, w1Order) {
				t.Fatalf("order %v", names)
			}
		default:
			t.Fatal("the connect-time order never reached window 2")
		}
		// The strip was written before the order and the queue is taken in
		// arrival order on this one goroutine, so it is applied by now.
		if got := shown.StripItems(); !reflect.DeepEqual(got, []string{"one", "two"}) {
			t.Fatalf("connect-time strip on the shown pane: %q, want [one two]", got)
		}
	})
}

// connectOrderPeer sends stream_map and the following frames in one write
// through connectPeer. The hello list deliberately differs from stream order.
func connectOrderPeer(t *testing.T, events ...any) *peerConn {
	t.Helper()
	frames := []any{
		StreamMapMsg{Action: "stream_map", Streams: map[uint32]string{2: "eng1", 4: "eng2"}},
		ControlResp{Action: "replay_start"},
		ControlResp{Action: "replay_done"},
	}
	var burst string
	for _, f := range append(frames, events...) {
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		burst += string(b) + "\n"
	}
	srv := startMemPeerServer(t, remotePeerServerConfig{
		firstResponse: HelloOKMsg{Action: "hello_ok", Version: ProtocolVersion, PeerName: WindowOnePeerName,
			Agents: []AgentStatus{{Name: "eng2", Alive: true}, {Name: "eng1", Alive: true}}},
		agentNames: []string{"eng1", "eng2"},
		streamMap:  burst,
	})
	pc, err := connectPeer(WindowOnePeerName, config.Remote{Addr: srv.addr}, &config.Project{PeerName: "window-2", Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, pane := range pc.panes {
			pane.Close()
		}
		pc.Close()
		// Let the server observe EOF before its cleanup closes the streams.
		synctest.Wait()
	})
	if len(pc.panes) != 2 || pc.panes[0].Name() != "eng1" || pc.panes[1].Name() != "eng2" {
		t.Fatal("expected streams eng1 then eng2")
	}
	return pc
}

// AC6 through the shipped connect path. A new scanner would lose both frames.
func TestAgentOrder_ConnectPeerKeepsTheFramesBehindStreamMap(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		want := []string{"eng1", "eng2"}
		pc := connectOrderPeer(t, stripMsg{Action: stripAction, Name: "eng1", Items: []string{"one", "two"}},
			agentOrderMsg{Action: agentOrderAction, Names: want})
		order := make(chan []string, 1)
		pm := &peerManager{quit: make(chan struct{}), onAgentOrder: func(_ string, names []string) { order <- names }}
		done := make(chan struct{})
		defer close(done)
		go pm.consumeEvents(WindowOnePeerName, pc, done)
		synctest.Wait()
		select {
		case names := <-order:
			if !slices.Equal(names, want) {
				t.Fatalf("order %v, want %v", names, want)
			}
		default:
			t.Error("the order behind stream_map never reached window 2")
		}
		if got := pc.panes[0].(*RemotePane).StripItems(); !slices.Equal(got, []string{"one", "two"}) {
			t.Fatalf("connect-time strip: %q, want [one two]", got)
		}
	})
}

// With no order or strips, an older server's hello sets the numbers.
func TestAgentOrder_AConnectWithNoStripsAndNoOrderIsAsToday(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		pc := connectOrderPeer(t, ControlResp{Action: agentStatusAction, Name: "eng1"})
		status := make(chan string, 1)
		pm := &peerManager{quit: make(chan struct{}), onAgentStatus: func(name string, _ []string, _ string, _ string, _ string, _ WaitingState, _ bool) {
			status <- name
		}}
		done := make(chan struct{})
		defer close(done)
		go pm.consumeEvents(WindowOnePeerName, pc, done)
		synctest.Wait()
		select {
		case <-status:
		default:
			t.Fatal("the event behind stream_map never arrived")
		}
		pm.cbMu.Lock()
		orders := len(pm.lastOrder)
		pm.cbMu.Unlock()
		for i, pane := range pc.panes {
			rp := pane.(*RemotePane)
			if orders != 0 || rp.StripItems() != nil || rp.FleetIdx() != 1-i {
				t.Fatalf("%s: orders %d, strip %q, index %d, want none, none and hello index %d", rp.Name(), orders, rp.StripItems(), rp.FleetIdx(), 1-i)
			}
		}
	})
}

// A client with no control stream (as tests stand for a connected window) is
// skipped by the order broadcast, never a panic; the order is still kept for
// the next window to connect.
func TestAgentOrder_AClientWithNoStreamIsSkipped(t *testing.T) {
	ws := &windowServer{daemon: &Daemon{}}
	stop := ws.daemon.startOrderSender(func(f func()) { go f() })
	defer stop()
	ws.setAgentOrder(w1Order)
	defer ws.daemon.subscribeAgentOrder(nil, &sync.Mutex{})()
	if !reflect.DeepEqual(ws.daemon.agentOrder, w1Order) {
		t.Fatalf("order kept %v", ws.daemon.agentOrder)
	}
}

// stuckConn is a window that stopped reading: its first Write reports that it
// was entered and then blocks until released.
type stuckConn struct {
	net.Conn
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (c *stuckConn) Write(b []byte) (int, error) {
	c.once.Do(func() { close(c.entered) })
	<-c.release
	return 0, io.EOF
}

// A window that stops reading never stalls window 1. With
// the sender stuck writing to it, window 1 can still set its order as often
// as it likes, the latest is what is kept, and another window connecting is
// still sent the order (orderMu is never held across a write).
func TestAgentOrder_AWindowThatStopsReadingNeverBlocksWindowOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stuck := &stuckConn{entered: make(chan struct{}), release: make(chan struct{})}
		defer close(stuck.release)
		d := &Daemon{}
		stop := d.startOrderSender(func(f func()) { go f() })
		defer stop()
		defer d.subscribeAgentOrder(stuck, &sync.Mutex{})()
		ws := &windowServer{daemon: d}

		set := make(chan struct{})
		go func() { ws.setAgentOrder([]string{"first"}); close(set) }()
		synctest.Wait()
		select {
		case <-set:
		default:
			t.Fatal("window 1 blocked setting its order on a window that stops reading")
		}
		select {
		case <-stuck.entered: // the sender is now blocked in window 2's write
		default:
			t.Fatal("the sender never wrote to window 2")
		}

		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := 0; i < 50; i++ {
				ws.setAgentOrder([]string{fmt.Sprint(i)})
			}
		}()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("window 1 blocked setting its order while a window stopped reading")
		}
		d.orderMu.Lock()
		kept := d.agentOrder
		d.orderMu.Unlock()
		if !reflect.DeepEqual(kept, []string{"49"}) {
			t.Fatalf("kept %v, want the latest [49]", kept)
		}

		// A window connecting now is sent the order although the sender is stuck.
		near, far := net.Pipe()
		defer near.Close()
		defer far.Close()
		got := make(chan []string, 1)
		go func() {
			var m agentOrderMsg
			if json.NewDecoder(far).Decode(&m) == nil {
				got <- m.Names
			}
		}()
		go d.writeLatestOrder(near, &sync.Mutex{})
		synctest.Wait()
		select {
		case names := <-got:
			if !reflect.DeepEqual(names, []string{"49"}) {
				t.Fatalf("connect-time order %v, want [49]", names)
			}
		default:
			t.Fatal("a connecting window waited on the stuck one")
		}
	})
}

// Read the actual plan. Computing a fresh plan in the assertion would
// hide a stale ribbon until the next keypress or change of focus.
func TestAgentOrder_TheSecondWindowsRibbonsFollowAtOnce(t *testing.T) {
	tu := w2Fleet(t)
	tu.applyServedPaneOwnership(map[string]string{"qa1": "window-2", "qa2": "window-2"})
	check := func(first, second int) {
		t.Helper()
		got := map[string]int{}
		for _, pr := range tu.plan.Panes {
			got[pr.Pane.Name()] = pr.Index
		}
		if len(got) != 2 || got["qa1"] != first || got["qa2"] != second {
			t.Fatalf("ribbons %v, want qa1 %d and qa2 %d", got, first, second)
		}
	}
	check(4, 5) // creation order
	tu.applyServedAgentOrder(WindowOnePeerName, w1Order)
	check(7, 8)
	moved := slices.Clone(w1Order)
	moved[6], moved[7] = moved[7], moved[6]
	tu.applyServedAgentOrder(WindowOnePeerName, moved)
	check(8, 7)
	// An add outside this window changes both numbers without changing ownership.
	tu.applyServedAgentOrder(WindowOnePeerName, append([]string{"extra"}, moved...))
	check(9, 8)
	tu.applyServedAgentOrder(WindowOnePeerName, moved)
	check(8, 7)
}

// A move during hello must not become the first message on the new stream.
// Pause the real server at the ownership lookup, after client registration.
func TestAgentOrder_ChangeDuringHelloWaitsForReplay(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		entered, resume := make(chan struct{}), make(chan struct{})
		d := &Daemon{project: &config.Project{PeerName: WindowOnePeerName, Token: "t"},
			paneOwnership: func(string) map[string]string {
				close(entered)
				<-resume
				return nil
			}}
		stop := d.startOrderSender(func(f func()) { go f() })
		defer stop()
		server, client := net.Pipe()
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			d.handleConnection(server)
		}()
		session, err := yamux.Client(client, yamux.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		ctrl, err := session.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			ctrl.Close()
			<-finished
			d.orderMu.Lock()
			defer d.orderMu.Unlock()
			if len(d.orderClients) != 0 {
				t.Error("a disconnected viewer still receives orders")
			}
		}()
		if err := writeJSON(ctrl, HelloMsg{Action: "hello", PeerName: "window-2", Version: ProtocolVersion, Token: "t"}); err != nil {
			t.Fatal(err)
		}
		<-entered
		ws := &windowServer{daemon: d}
		ws.setAgentOrder(w1Order)
		synctest.Wait()
		close(resume)
		sc := NewIPCScanner(ctrl)
		for _, want := range []string{"hello_ok", "stream_map", "replay_start", "replay_done", agentOrderAction} {
			var msg agentOrderMsg
			if !sc.Scan() || json.Unmarshal(sc.Bytes(), &msg) != nil || msg.Action != want {
				t.Fatalf("got %q, want %q during connect", msg.Action, want)
			}
			if want == agentOrderAction && !reflect.DeepEqual(msg.Names, w1Order) {
				t.Fatalf("order after replay = %v, want %v", msg.Names, w1Order)
			}
		}
	})
}

// A restarted window 1 may be an older version. Its hello stands by itself.
func TestAgentOrder_ReconnectToOlderWindowUsesNewHello(t *testing.T) {
	tu := newTestTUI()
	tu.windowID = "window-2"
	tu.applyServedAgentOrder(WindowOnePeerName, w1Order)
	tu.handlePeerUpdate(WindowOnePeerName, nil, false)
	tu.handlePeerUpdate(WindowOnePeerName, w2Fleet(t).panes, true)
	wantNumbers(t, tu, hireOrder...)
	tu.handlePeerPaneAdded(WindowOnePeerName, &RemotePane{name: "extra", host: WindowOnePeerName, alive: true})
	wantNumbers(t, tu, append(slices.Clone(hireOrder), "extra")...)
}

func TestAgentOrder_LastRemovalPublishesAnEmptyList(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.windowSrv = &windowServer{daemon: &Daemon{}}
	tu.applyLayout()
	if !reflect.DeepEqual(tu.windowSrv.daemon.agentOrder, w1Order) {
		t.Fatal("missing initial order")
	}
	tu.panes = nil
	tu.applyLayout()
	if got := tu.windowSrv.daemon.agentOrder; got == nil || len(got) != 0 {
		t.Fatalf("order after last removal = %#v, want []", got)
	}
}

// An update arriving while the initial callback is busy must win.
func TestAgentOrder_UpdateDuringCallbackReplay(t *testing.T) {
	pm := &peerManager{}
	pm.deliverAgentOrder(WindowOnePeerName, hireOrder)
	started, resume := make(chan struct{}), make(chan struct{})
	applied := make(chan []string, 2)
	done := make(chan struct{})
	go func() {
		defer close(done)
		pm.SetOnAgentOrder(func(_ string, order []string) {
			if slices.Equal(order, hireOrder) {
				close(started)
				<-resume
			}
			applied <- order
		})
	}()
	<-started
	pm.deliverAgentOrder(WindowOnePeerName, w1Order)
	close(resume)
	<-done
	if first, last := <-applied, <-applied; !slices.Equal(first, hireOrder) || !slices.Equal(last, w1Order) {
		t.Fatalf("orders applied %v then %v, want latest %v last", first, last, w1Order)
	}
}
