package tui

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/gdamore/tcell/v2"
)

// filePty wraps an *os.File to satisfy xpty.Pty for tests that inject a pipe
// as the PTY handle. Only Read/Write/Close/Fd are real; other methods are stubs.
type filePty struct{ *os.File }

func (f *filePty) Resize(int, int) error   { return nil }
func (f *filePty) Size() (int, int, error) { return 80, 24, nil }
func (f *filePty) Name() string            { return "test" }
func (f *filePty) Start(*exec.Cmd) error   { return nil }

// TermRawMode: a filePty stands in for a Claude pane, whose terminal is in raw
// mode, so the send path types the stash key into it as into a real Claude
// (stash_mode.go). A pipe has no termios to read.
func (f *filePty) TermRawMode() (bool, error) { return true, nil }

// drainPaneInput waits for the pane's input writer, for a test that reads what
// reached the child (writes go through a queue, pane_input.go).
func drainPaneInput(t *testing.T, p *Pane) {
	t.Helper()
	if !p.awaitInputDrained(5 * time.Second) {
		t.Fatal("the pane's input did not drain")
	}
}

// fakePaneSpawner is a TUI.paneSpawner that wakes an agent with no process
// behind it: the production NewParkedPane, set alive and awake like a fresh
// NewPane, reading from a pipe that has already said "up". So readLoop
// records output and waitForInit returns at its first tick, with no fork/exec
// for machine load to delay. calls counts the panes it made.
func fakePaneSpawner(t *testing.T, calls *atomic.Int32) func(PaneConfig, int, int) (*Pane, error) {
	t.Helper()
	return func(cfg PaneConfig, rows, cols int) (*Pane, error) {
		p := NewParkedPane(cfg, rows, cols)
		p.ptmx = newSpawnPty(t) // in memory, so it may run in a bubble (ini-t0y1)
		p.alive = true
		p.suspended = false
		p.activity = StateIdle
		calls.Add(1)
		return p, nil
	}
}

// testPane creates a minimal Pane for testing (no PTY or process).
// Includes a SafeEmulator so layout, render, and visibility tests work.
func testPane(name string) *Pane {
	return &Pane{
		name:    name,
		emu:     vt.NewSafeEmulator(80, 24),
		alive:   true,
		visible: true,
		cfg:     PaneConfig{BeadsEnabled: true},
	}
}

// hiddenTestPane creates a testPane with visible=false.
func hiddenTestPane(name string) *Pane {
	p := testPane(name)
	p.visible = false
	return p
}

// testPanes creates a []PaneView from names, each with a SafeEmulator.
func testPanes(names ...string) []PaneView {
	panes := make([]PaneView, len(names))
	for i, n := range names {
		panes[i] = testPane(n)
	}
	return panes
}

// toPaneViews converts a []*Pane to []PaneView.
func toPaneViews(panes []*Pane) []PaneView {
	views := make([]PaneView, len(panes))
	for i, p := range panes {
		views[i] = p
	}
	return views
}

// newTestTUI creates a TUI with the given panes and no screen.
// Panes with visible=false are added to layoutState.Hidden.
func newTestTUI(panes ...*Pane) *TUI {
	names := make([]string, len(panes))
	for i, p := range panes {
		names[i] = p.name
	}
	ls := DefaultLayoutState(names)
	// The rig panel starts off in a test TUI (ini-cdgj): it takes rows above
	// the grid, and a test that is not about the panel measures the grid
	// alone, as it did when the overlay floated over the panes. Production
	// starts it pinned in Run; panel tests turn it on.
	ls.Overlay = false
	for _, p := range panes {
		if !p.visible {
			if ls.Hidden == nil {
				ls.Hidden = make(map[string]bool)
			}
			ls.Hidden[p.name] = true
		}
	}
	views := make([]PaneView, len(panes))
	for i, p := range panes {
		views[i] = p
	}
	// quitCh is always non-nil in production (made in Run); a nil one makes
	// any quit-path test panic on close instead of testing anything.
	return &TUI{panes: views, layoutState: ls, quitCh: make(chan struct{}), keystrokeIdentify: keystrokeAsNamed}
}

// keystrokeAsNamed is the test TUIs' keystroke caller: whoever the request
// names, the operator when it names no one. Production never believes a
// name (keystrokeSender); the tests of that rule set their own caller.
func keystrokeAsNamed(_ net.Conn, req IPCRequest) (string, error) {
	if req.From == "" {
		return operatorSender, nil
	}
	return req.From, nil
}

// newTestTUIWithScreen creates a TUI with a 120x40 SimulationScreen.
// Each pane gets a SafeEmulator with a background response drain goroutine
// (prevents SendKey from blocking on the internal io.Pipe).
func newTestTUIWithScreen(names ...string) (*TUI, tcell.SimulationScreen) {
	s := tcell.NewSimulationScreen("")
	s.Init()
	s.SetSize(120, 40)

	panes := make([]*Pane, len(names))
	for i, n := range names {
		emu := vt.NewSafeEmulator(40, 10)
		go func() {
			buf := make([]byte, 256)
			for {
				_, err := emu.Read(buf)
				if err != nil {
					return
				}
			}
		}()
		panes[i] = &Pane{
			name:    n,
			emu:     emu,
			alive:   true,
			visible: true,
			region:  Region{X: i * 60, Y: 0, W: 60, H: 20},
		}
	}

	ls := DefaultLayoutState(names)
	ls.Overlay = false // The rig panel starts off in a test TUI; see newTestTUI.
	views := make([]PaneView, len(panes))
	for i, p := range panes {
		views[i] = p
	}
	t := &TUI{
		screen:      s,
		panes:       views,
		layoutState: ls,
		lastW:       120,
		lastH:       40,
	}
	t.plan = computeLayout(ls, views, 120, 40)
	return t, s
}

// fakeRemotePaneView is a no-op PaneView for tests that only need remote
// identity semantics (paneKey, layout filtering, top actions) without the
// network machinery and resize timers of a real RemotePane.
type fakeRemotePaneView struct {
	name     string
	host     string
	emu      *vt.SafeEmulator
	region   Region
	alive    bool
	visible  bool
	beadID   string
	activity ActivityState
}

func newFakeRemotePaneView(name, host string) *fakeRemotePaneView {
	return &fakeRemotePaneView{
		name:    name,
		host:    host,
		emu:     vt.NewSafeEmulator(10, 5),
		region:  Region{W: 10, H: 5},
		alive:   true,
		visible: true,
	}
}

func (p *fakeRemotePaneView) Name() string              { return p.name }
func (p *fakeRemotePaneView) Host() string              { return p.host }
func (p *fakeRemotePaneView) Visible() bool             { return p.visible }
func (p *fakeRemotePaneView) IsAlive() bool             { return p.alive }
func (p *fakeRemotePaneView) IsSuspended() bool         { return false }
func (p *fakeRemotePaneView) IsProtected() bool         { return false }
func (p *fakeRemotePaneView) Activity() ActivityState   { return p.activity }
func (p *fakeRemotePaneView) LastOutputTime() time.Time { return time.Time{} }
func (p *fakeRemotePaneView) BeadID() string            { return p.beadID }
func (p *fakeRemotePaneView) BeadIDs() []string {
	if p.beadID == "" {
		return nil
	}
	return []string{p.beadID}
}
func (p *fakeRemotePaneView) SessionDesc() string        { return "" }
func (p *fakeRemotePaneView) IdleWithBacklog() bool      { return false }
func (p *fakeRemotePaneView) BacklogCount() int          { return 0 }
func (p *fakeRemotePaneView) Emulator() *vt.SafeEmulator { return p.emu }
func (p *fakeRemotePaneView) GetRegion() Region          { return p.region }
func (p *fakeRemotePaneView) SetBead(id, title string)   { p.beadID = id }
func (p *fakeRemotePaneView) SetBeads(ids []string) {
	if len(ids) > 0 {
		p.beadID = ids[0]
	} else {
		p.beadID = ""
	}
}
func (p *fakeRemotePaneView) SendKey(ev *tcell.EventKey)       {}
func (p *fakeRemotePaneView) SendText(text string, enter bool) {}

// FlushPaste satisfies the contract without pretending to deliver anything
// (ini-a9d8). Under-capable on purpose: a fake that appears to paste would let
// a cell certify a delivery path the product never ran.
func (p *fakeRemotePaneView) FlushPaste(content []byte)      {}
func (p *fakeRemotePaneView) AgentType() string              { return "" }
func (p *fakeRemotePaneView) SubmitKey() string              { return "" }
func (p *fakeRemotePaneView) ActiveRunStart() time.Time      { return time.Time{} }
func (p *fakeRemotePaneView) ActiveRunBytes() int64          { return 0 }
func (p *fakeRemotePaneView) LastMessageReceived() time.Time { return time.Time{} }
func (p *fakeRemotePaneView) LastEventTime() time.Time       { return time.Time{} }
func (p *fakeRemotePaneView) SetVisible(v bool)              { p.visible = v }
func (p *fakeRemotePaneView) Render(screen tcell.Screen, focused bool, dimmed bool, index int, sel Selection) {
}
func (p *fakeRemotePaneView) Resize(rows, cols int)                                {}
func (p *fakeRemotePaneView) ScrollUp(n int)                                       {}
func (p *fakeRemotePaneView) ScrollDown(n int)                                     {}
func (p *fakeRemotePaneView) InScrollback() bool                                   { return false }
func (p *fakeRemotePaneView) ForwardWheel(lx, ly int, up bool, mods tcell.ModMask) {}
func (p *fakeRemotePaneView) Close()                                               {}

// waitForAsyncWake dispatches an async wake (any trigger that ends up calling
// wakePanesInBackground or wakeSuspendedPaneFromKeystroke) and blocks until it
// has FULLY finished, including the t.panes mutation inside resumePane
// (ini-4cfl).
//
// WHY THIS EXISTS RATHER THAN A POLL LOOP: t.panes has no lock, by design --
// production confines every touch to the single main goroutine via
// runOnMain, so none is needed there. A test's own goroutine polling
// tui.panes (or findLocalPane, which ranges over it) while this background
// goroutine writes it is a genuine data race, not a benign one: -race caught
// it as 7 warnings across 3 tests once the gate could see it (previously
// invisible, since `make test` runs -short with no -race). The fix is not a
// tighter poll, because no poll interval makes an unsynchronized read safe --
// it is giving the test a REAL synchronization point. tui.onWakeComplete is
// exactly that: a channel close IS a happens-before edge over everything the
// writing goroutine did before it, per the Go memory model, which a raw
// slice read can never be.
func waitForAsyncWake(t *testing.T, tui *TUI, trigger func(), timeout time.Duration) {
	t.Helper()
	// Buffered + non-blocking send, not close(done): close panics on a
	// second fire, and a second fire is exactly what a bug in the
	// double-resolution guard (ini-vpwg's compare-and-clear) would produce.
	// The hook must survive being called more than once without turning a
	// real defect into a test-harness panic that obscures it.
	done := make(chan struct{}, 1)
	tui.setOnWakeComplete(func() {
		select {
		case done <- struct{}{}:
		default:
		}
	})
	defer tui.setOnWakeComplete(nil)
	trigger()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("async wake did not complete within the timeout -- onWakeComplete never fired")
	}
}

// testSubmitDelay is the submit wait the shared delivering helpers use. It
// stays above zero so the body and the Enter still go out as two writes, in
// the production order.
const testSubmitDelay = 10 * time.Millisecond

// shortSubmitDelays shortens both submit waits for one test and restores the
// production values in Cleanup (ini-02h). It is the only writer of the waits
// in the package; TestSubmitDelays_NoTestSetsThemDirectly holds that.
func shortSubmitDelays(t *testing.T) {
	t.Helper()
	bracketedPasteSubmitDelay.set(testSubmitDelay)
	rawSubmitDelay.set(testSubmitDelay)
	t.Cleanup(func() {
		bracketedPasteSubmitDelay.set(prodBracketedPasteSubmitDelay)
		rawSubmitDelay.set(prodRawSubmitDelay)
	})
}

// tempProjectRoot is a plain temporary project root with its .initech folder,
// for a test that needs a rig folder and nothing in it.
func tempProjectRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".initech"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	return root
}
