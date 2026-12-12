package tui

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
	"golang.org/x/term"
)

// The sentinel in e1Rig.keys follows every earlier key on the same pipe.
func retryPane(t *testing.T) (*Pane, *vt.SafeEmulator, *e1Rig, <-chan AgentEvent) {
	t.Helper()
	p, keys, events := proofPaneSized(t, 80, 24)
	return p, p.emu, &e1Rig{p: p, submits: keys}, events
}

func drainRetryEvents(ch <-chan AgentEvent) []AgentEvent {
	var out []AgentEvent
	for {
		select {
		case e := <-ch:
			if e.Receipt == nil {
				out = append(out, e)
			}
		default:
			return out
		}
	}
}

// Draw both borders so late proof checks the actual contents.
func proofScreen(row string) string {
	rule := strings.Repeat("─", 40)
	return "\x1b[2J\x1b[H" + rule + "\r\n" + row + "\r\n" + rule
}

func composerShowing(emu *vt.SafeEmulator, content string) {
	_, _ = emu.Write([]byte(proofScreen("❯ " + content)))
}

// The AC's first case: the message ARRIVES once the composer repaints holding
// our text. This is the whole point of the fix -- before it, a withheld submit
// was the end of the message.
func TestWithheldSubmit_DeliversOnceTheComposerRepaintsHoldingOurText(t *testing.T) {
	p, emu, w, ch := retryPane(t)
	captureLogs(t)

	composerShowing(emu, "") // busy agent: composer present, body not rendered
	withholdSubmit(p, newPendingSubmit("deploy the thing", "bracketed", ""), "", "")
	if p.pendingSubmit == nil {
		t.Fatal("withholding did not arm a retry, so nothing can ever deliver it")
	}
	drainRetryEvents(ch)

	// The agent finally repaints, and our text is there.
	composerShowing(emu, "deploy the thing")
	p.maybeRetryWithheldSubmit()
	if got := strings.Count(w.keys(t), "\r"); got != 1 {
		t.Errorf("want exactly 1 submit after the composer repainted holding our text, got %d", got)
	}
	if p.pendingSubmit != nil {
		t.Error("pendingSubmit still armed after delivery: it would fire again")
	}
	if evs := drainRetryEvents(ch); len(evs) == 0 || !strings.Contains(evs[0].Detail, "delivered") {
		t.Errorf("delivery not surfaced to the operator: %+v", evs)
	}
}

// The AC's second case: a composer that changed to something that is NOT ours.
// We do not know whether our text is still there, and a submit into an unknown
// composer is a FORGED submit -- the exact thing the belt exists to prevent.
func TestWithheldSubmit_NeverForgesASubmitWhenTheComposerChanged(t *testing.T) {
	p, emu, w, ch := retryPane(t)
	captureLogs(t)

	composerShowing(emu, "")
	withholdSubmit(p, newPendingSubmit("deploy the thing", "bracketed", ""), "", "")
	drainRetryEvents(ch)

	// The operator started typing, or the agent cleared and reused the composer.
	composerShowing(emu, "something the operator is typing")
	p.maybeRetryWithheldSubmit()
	p.maybeRetryWithheldSubmit()
	if got := strings.Count(w.keys(t), "\r"); got != 0 {
		t.Errorf("FORGED SUBMIT: sent %d Enter(s) into a composer that no longer holds our text", got)
	}
	if p.pendingSubmit != nil {
		t.Error("pendingSubmit still armed: it would keep watching a composer that moved on")
	}
	evs := drainRetryEvents(ch)
	if len(evs) == 0 || !strings.HasPrefix(evs[0].Detail, notSubmittedPrefix) {
		t.Errorf("an undeliverable message was not surfaced loudly: %+v", evs)
	}
}

// While nothing has changed, the retry waits rather than giving up or guessing.
func TestWithheldSubmit_KeepsWaitingWhileTheComposerHasNotRepainted(t *testing.T) {
	p, emu, w, _ := retryPane(t)
	captureLogs(t)

	composerShowing(emu, "")
	withholdSubmit(p, newPendingSubmit("deploy the thing", "bracketed", ""), "", "")
	p.maybeRetryWithheldSubmit()
	if got := strings.Count(w.keys(t), "\r"); got != 0 {
		t.Errorf("submitted %d time(s) while the composer had not repainted", got)
	}
	if p.pendingSubmit == nil {
		t.Error("gave up while still inside the window: the busy agent it is waiting for had not answered yet")
	}
}

// Bounded: it does not wait forever, and when it gives up it says so.
func TestWithheldSubmit_GivesUpLoudlyAfterTheWindow(t *testing.T) {
	p, emu, w, ch := retryPane(t)
	captureLogs(t)

	composerShowing(emu, "")
	withholdSubmit(p, newPendingSubmit("deploy the thing", "bracketed", ""), "", "")
	drainRetryEvents(ch)

	p.mu.Lock()
	p.pendingSubmit.deadline = time.Now().Add(-time.Second)
	p.mu.Unlock()
	p.maybeRetryWithheldSubmit()

	// The retry decides synchronously; its report is an event (no sleep).
	ev := nextSubmitReport(ch)
	if got := strings.Count(w.keys(t), "\r"); got != 0 {
		t.Errorf("submitted %d time(s) after giving up", got)
	}
	if p.pendingSubmit != nil {
		t.Error("still armed after the window expired: it would spin")
	}
	// Nobody can infer loss from an empty box. Only report our own action.
	if !strings.HasPrefix(ev.Detail, notSubmittedPrefix) {
		t.Errorf("missing not-submitted report: %+v", ev)
	}
}

// THE DOUBLE-DELIVERY GUARD. The withheld thing is the SUBMIT; the body is
// already in the composer. A retry that re-pastes the body delivers the message
// twice, which is why enqueue-the-whole-message was the wrong shape here.
func TestWithheldSubmit_RetryNeverRewritesTheBodyToThePTY(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping PTY test in short mode")
	}
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	defer ptmx.Close()
	defer tty.Close()

	// RAW MODE, or this test is blind: the tty defaults to CANONICAL mode, where
	// a read only returns on a complete line. Both the control write and any
	// re-pasted body are newline-free, so without this every read returns
	// nothing and the test passes no matter what the code does. This is the
	// same MakeRaw the existing inject tests do, and skipping it is what let the
	// re-paste mutant survive.
	oldState, err := term.MakeRaw(int(tty.Fd()))
	if err != nil {
		t.Fatalf("MakeRaw: %v", err)
	}
	defer term.Restore(int(tty.Fd()), oldState)

	emu := vt.NewSafeEmulator(80, 24)
	p := &Pane{name: "eng1", emu: emu, eventCh: make(chan AgentEvent, 16), ptmx: &filePty{ptmx}}
	captureLogs(t)
	w := emu.InputPipe().(*io.PipeWriter)
	t.Cleanup(func() { w.CloseWithError(io.EOF) })
	go io.Copy(io.Discard, emu)

	composerShowing(emu, "")
	withholdSubmit(p, newPendingSubmit("deploy the thing", "bracketed", ""), "", "")
	composerShowing(emu, "deploy the thing")
	p.maybeRetryWithheldSubmit()

	// POSITIVE CONTROL FIRST. Without it this test cannot fail: if reading the
	// tty side does not work, "the body never appeared" is satisfied by an
	// instrument that observes nothing at all, and a mutant that re-pastes the
	// body survives. It did survive, before this control was added.
	const sentinel = "SENTINEL-instrument-is-live"
	if _, err := ptmx.Write([]byte(sentinel)); err != nil {
		t.Fatalf("control write failed: %v", err)
	}
	var read strings.Builder
	buf := make([]byte, 256)
	for !strings.Contains(read.String(), sentinel) {
		n, err := tty.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		read.Write(buf[:n])
	}
	seen := read.String()
	if strings.Contains(seen, "deploy the thing") {
		t.Errorf("DOUBLE DELIVERY: the retry re-pasted the body to the PTY. The body was already "+
			"in the composer; only the submit was withheld. Saw: %q", seen)
	}
}
