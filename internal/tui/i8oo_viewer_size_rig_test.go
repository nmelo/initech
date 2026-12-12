package tui

import (
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/nmelo/initech/internal/config"
)

// i8ooPainter stands in for Claude Code's repaint, the one thing the garble
// needs: on every SIGWINCH it clears and paints one line exactly as wide as
// the PTY says it is. The first viewer requests the initial paint with a
// newline. By then its live stream is registered, so that paint cannot
// fall between the daemon's replay and its subscription.
const i8ooPainter = `
import os, signal, sys

def paint(*_):
    cols = os.get_terminal_size(1).columns
    os.write(1, b"\x1b[2J\x1b[HSTART" + b"x" * (cols - 8) + b"END")

signal.signal(signal.SIGWINCH, paint)
for line in sys.stdin:
    paint()
`

type i8ooRig struct {
	daemon   *Daemon
	listener net.Listener
}

// i8ooPeer is a headless serve on loopback with one real agent, as RunDaemon
// wires it, taking real connections.
func i8ooPeer(t *testing.T) (*i8ooRig, *Pane) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the PTY painter needs SIGWINCH, unavailable on Windows")
	}
	d := newTestDaemon(t)
	d.headless = true
	d.project.PeerName = "wb"
	d.project.Token = "t"
	p, err := NewPane(PaneConfig{Name: "eng1", Command: []string{"python3", "-c", i8ooPainter}}, 24, 80)
	if err != nil {
		t.Fatal(err)
	}
	rb := NewRingBuf(DefaultRingBufSize)
	ms := NewMultiSink()
	ms.Add(rb)
	d.ringBufs["eng1"], d.multiSinks["eng1"] = rb, ms
	p.SetNetworkSink(ms)
	p.Start()
	d.panes = []*Pane{p}
	t.Cleanup(p.Close)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return &i8ooRig{daemon: d, listener: ln}, p
}

// Each dial has its own Accept. Only the return from handleConnection proves
// its deferred viewerLeft decision has run, even for two sessions of one name.
func (r *i8ooRig) viewer(t *testing.T, name string) (*peerConn, *RemotePane, <-chan struct{}) {
	t.Helper()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		if c, err := r.listener.Accept(); err == nil {
			r.daemon.handleConnection(c)
		}
	}()
	pc, err := connectPeer("wb", config.Remote{Addr: r.listener.Addr().String(), Token: "t"}, &config.Project{PeerName: name, Token: "t"})
	if err != nil {
		t.Fatalf("connect %s: %v", name, err)
	}
	t.Cleanup(func() {
		pc.Close()
		waitViewerEnd(t, ended)
	})
	for _, pv := range pc.panes {
		if rp, ok := pv.(*RemotePane); ok && rp.Name() == "eng1" {
			// connectPeer already started the reader. A second reader can
			// enqueue chunks from the same stream out of order.
			t.Cleanup(rp.Close)
			return pc, rp, ended
		}
	}
	t.Fatalf("%s has no eng1 pane", name)
	return nil, nil, nil
}

func waitViewerEnd(t *testing.T, ended <-chan struct{}) {
	t.Helper()
	select {
	case <-ended:
	case <-time.After(time.Minute):
		t.Fatal("viewer connection handler hung during teardown")
	}
}

func (r *i8ooRig) laptop(t *testing.T) *RemotePane {
	t.Helper()
	_, laptop, _ := r.viewer(t, "laptop")
	if _, err := laptop.stream.Write([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	// The signal handler is installed and the initial paint is complete before
	// the first resize. An old 80-column write cannot overtake the repaint.
	waitViewerPaint(t, laptop, 80)
	return laptop
}

// emuRows is the emulator's screen, one string per row, spaces trimmed.
func emuRows(e *vt.SafeEmulator) []string {
	var rows []string
	for y := 0; y < e.Height(); y++ {
		var b strings.Builder
		for x := 0; x < e.Width(); x++ {
			if c := e.CellAt(x, y); c != nil && c.Content != "" {
				b.WriteString(c.Content)
			} else {
				b.WriteByte(' ')
			}
		}
		rows = append(rows, strings.TrimRight(b.String(), " "))
	}
	return rows
}

// paintedAt reports whether the viewer's frame holds the agent's line whole on
// one row, exactly as wide as the viewer's own tile. Stranded at another
// width, the line wraps across rows and no row holds both ends.
func paintedAt(rp *RemotePane, cols int) bool {
	rp.DrainData()
	for _, r := range emuRows(rp.emu) {
		if strings.HasPrefix(r, "START") && strings.HasSuffix(r, "END") && len(r) == cols {
			return true
		}
	}
	return false
}

// waitViewerPaint consumes the same chunks as DrainData, including a line
// split across reads. The painter measures the real PTY. Even the negative
// check needs its complete 100-column line, not just the preceding clear.
func waitViewerPaint(t *testing.T, rp *RemotePane, cols int) {
	t.Helper()
	want := "START" + strings.Repeat("x", cols-8) + "END"
	hung := time.After(time.Minute)
	var received strings.Builder
	for !strings.Contains(received.String(), "END") {
		select {
		case chunk := <-rp.dataCh:
			rp.writeEmu(chunk)
			received.Write(chunk)
		case <-hung:
			t.Fatalf("hung waiting for %d-column PTY paint, received %q", cols, received.String())
		}
	}
	if !strings.HasSuffix(received.String(), want) {
		t.Fatalf("expected a %d-column PTY paint, received %q", cols, received.String())
	}
}

func peerCols(p *Pane) int { c, _ := p.emuSize(); return c }

// ini-i8oo AC2, by effect, with a real PTY and two real viewers: a second
// viewer connects at another size and leaves, and the remaining viewer's tile
// renders the line wrapped at its own width. Red at base: stranded at the
// departed viewer's size, the line broken across rows, for as long as nobody
// resizes (Nelson's screenshot; the scratch rig on the bead).
func TestViewerLeaving_TheRemainingTileGetsItsOwnSizeBack(t *testing.T) {
	if testing.Short() {
		t.Skip("real TCP peer sessions and a real PTY; runs in the full suite, skipped under -short")
	}
	rig, p := i8ooPeer(t)
	laptop := rig.laptop(t)
	laptop.Resize(22, 55)
	waitViewerPaint(t, laptop, 55)
	if !paintedAt(laptop, 55) {
		t.Fatalf("precondition: one viewer, sizes agreeing, the frame is not whole:\n%s", strings.Join(emuRows(laptop.emu), "\n"))
	}

	second, probe, ended := rig.viewer(t, "probe-pre")
	probe.Resize(30, 100)
	waitViewerPaint(t, laptop, 100)
	if peerCols(p) != 100 {
		t.Fatalf("the second viewer's size did not reach the PTY: %d", peerCols(p))
	}
	// The instrument can see the defect: while the sizes disagree the frame
	// holds no whole line (last to resize wins, the guide's stated limit).
	if paintedAt(laptop, 55) {
		t.Fatalf("sizes disagree yet the frame is whole, so this test cannot see the garble:\n%s", strings.Join(emuRows(laptop.emu), "\n"))
	}

	second.session.Close()
	waitViewerEnd(t, ended)
	if peerCols(p) != 55 {
		t.Fatalf("after the second viewer left the PTY stays %d wide under a 55-column tile", peerCols(p))
	}
	waitViewerPaint(t, laptop, 55)
	if !paintedAt(laptop, 55) {
		t.Errorf("the PTY is back but the frame is not whole:\n%s", strings.Join(emuRows(laptop.emu), "\n"))
	}
	pc, pr := p.emuSize()
	if lc, lr := laptop.emu.Width(), laptop.emu.Height(); pc != 55 || pr != 22 || lc != 55 || lr != 22 {
		t.Errorf("sizes disagree: peer %dx%d, viewer emulator %dx%d, tile 22x55", pr, pc, lr, lc)
	}
}

// AC3: a tile change reaches the peer, all three sizes agreeing, and a viewer
// reconnecting under its own name has not left: the old connection's end does
// not give its replacement's size away.
func TestViewerSizes_ATileChangeAgreesAndAReconnectIsNotALeave(t *testing.T) {
	if testing.Short() {
		t.Skip("real TCP peer sessions and a real PTY; runs in the full suite, skipped under -short")
	}
	rig, p := i8ooPeer(t)
	laptop := rig.laptop(t)
	laptop.Resize(20, 70)
	waitViewerPaint(t, laptop, 70)
	if !paintedAt(laptop, 70) {
		t.Fatalf("a tile change did not reach the agent: peer %d, frame:\n%s", peerCols(p), strings.Join(emuRows(laptop.emu), "\n"))
	}
	pc, pr := p.emuSize()
	if laptop.emu.Width() != 70 || laptop.emu.Height() != 20 || pc != 70 || pr != 20 {
		t.Errorf("tile 20x70, viewer emulator %dx%d, peer %dx%d", laptop.emu.Height(), laptop.emu.Width(), pr, pc)
	}

	_, first, oldEnded := rig.viewer(t, "second")
	first.Resize(30, 100)
	waitViewerPaint(t, laptop, 100)
	if peerCols(p) != 100 {
		t.Fatalf("second viewer's size did not arrive: %d", peerCols(p))
	}
	_, again, _ := rig.viewer(t, "second") // takes over the name; the old connection ends
	again.Resize(30, 90)
	waitViewerPaint(t, laptop, 90)
	if peerCols(p) != 90 {
		t.Fatalf("the replacement's size did not arrive: %d", peerCols(p))
	}
	waitViewerEnd(t, oldEnded)
	if got := peerCols(p); got != 90 {
		t.Errorf("the replaced connection's end took the size away: peer %d, want 90", got)
	}
}
