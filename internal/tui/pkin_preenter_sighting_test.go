package tui

import (
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"
)

// ini-pkin: the sighting of our body is taken during the wait before the
// Enter and carried into the watch after it, so a busy agent whose every
// post-Enter frame is mid-repaint no longer ends "could not confirm". These
// cells drive the whole send (sendPaneTextLocked) against a fake Claude on
// the far side of the PTY.

// pkinWrite is one read of what the send path wrote to the PTY.
type pkinWrite struct {
	at time.Time
	b  string
}

// pkinFake stands in for Claude: it reads the PTY, paints our body into the
// box when the paste ends, and on each Enter clears the box (or not) the way
// its test says.
type pkinFake struct {
	p       *Pane
	body    string
	shows   string                       // the box once the paste ends; "" is "❯ " + body
	after   string                       // the box after a taken Enter
	takes   func(n int) bool             // whether Enter number n is taken
	busy    bool                         // tear every post-Enter sample while the box holds our text
	screen  func(composer string) string // the whole screen around the box; nil draws the box alone at the top
	key     func(b string)               // sees every write outside a paste, before the Enter handling (ini-1etm)
	stall   func(b string)               // runs after each read is handled; while it blocks, the agent reads nothing
	pasted  func()                       // runs when a paste ends, before the box is painted
	mu      sync.Mutex
	writes  []pkinWrite
	samples atomic.Int32 // samples through the hook (busy only)
	torn    atomic.Bool  // a sample after the sighter's was torn
	taken   atomic.Bool  // an Enter was taken
	cleared atomic.Bool
	clear   sync.Once
	enters  atomic.Int32
	frame   atomic.Int32
	// inFlight counts the delayed paints still to land; the rig's cleanup
	// waits for them, so none outlives its test (a synctest bubble fails a
	// test that leaves one asleep, ini-8yrl).
	inFlight sync.WaitGroup
}

func (f *pkinFake) paint(composer string) {
	if f.screen != nil {
		f.p.emu.Write([]byte(f.screen(composer)))
		return
	}
	f.p.emu.Write([]byte("\x1b[2J\x1b[H" + strings.Repeat("─", 40) + "\r\n" + composer + "\r\n" + strings.Repeat("─", 40)))
}

func (f *pkinFake) saw(b string) {
	if f.stall != nil {
		defer f.stall(b)
	}
	f.mu.Lock()
	f.writes = append(f.writes, pkinWrite{time.Now(), b})
	f.mu.Unlock()
	if f.key != nil {
		if out := outsidePaste(b); out != "" {
			f.key(out)
		}
	}
	if strings.Contains(b, "\x1b[201~") {
		if f.pasted != nil {
			f.pasted()
		}
		if f.shows != "" {
			f.paint(f.shows)
		} else {
			f.paint("❯ " + f.body)
		}
	}
	if strings.ContainsAny(outsidePaste(b), "\r\n") {
		n := int(f.enters.Add(1))
		if f.takes(n) {
			if f.busy {
				f.taken.Store(true)
				f.maybeClear()
				return
			}
			// Claude takes an Enter within one sample (869 of 1,088 measured
			// confirmations landed at 50-99 ms).
			f.inFlight.Add(1)
			go func() {
				defer f.inFlight.Done()
				time.Sleep(20 * time.Millisecond)
				f.paint(f.after)
			}()
		}
	}
}

// outsidePaste is what a chunk the fake read holds outside a bracketed paste.
// A newline inside the paste is part of the message, as it is in Claude's
// box; only one outside it is an Enter (ini-vlgq: read as an Enter, it
// cleared the box 20 ms after painting the body, and a send whose first
// echo sample missed those 20 ms withheld its submit).
func outsidePaste(b string) string {
	var out strings.Builder
	for {
		i := strings.Index(b, "\x1b[200~")
		if i < 0 {
			out.WriteString(b)
			return out.String()
		}
		out.WriteString(b[:i])
		j := strings.Index(b[i:], "\x1b[201~")
		if j < 0 {
			return out.String()
		}
		b = b[i+j+len("\x1b[201~"):]
	}
}

// maybeClear clears a busy agent's box 20 ms after it has both taken an
// Enter and had a sample torn, whichever came second. Never on a timer of
// its own: on a loaded host a timer can clear the box before any sample ran,
// and the fixture would no longer be a busy agent.
func (f *pkinFake) maybeClear() {
	if !f.taken.Load() || !f.torn.Load() {
		return
	}
	f.clear.Do(func() {
		f.inFlight.Add(1)
		go func() {
			defer f.inFlight.Done()
			time.Sleep(20 * time.Millisecond)
			f.paint(f.after)
			f.cleared.Store(true)
		}()
	})
}

func (f *pkinFake) stream() (all string, bodyAt, enterAt time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, w := range f.writes {
		all += w.b
		if strings.Contains(w.b, "\x1b[201~") {
			bodyAt = w.at
		}
		if strings.ContainsAny(w.b, "\r\n") && enterAt.IsZero() {
			enterAt = w.at
		}
	}
	return all, bodyAt, enterAt
}

// pkinSendRig builds a pane whose PTY is read by a fake Claude, with the
// emulator's own replies (the stash key, the Enter) forwarded to the PTY the
// way responseLoop does.
func pkinSendRig(t *testing.T, f *pkinFake) (*Pane, <-chan AgentEvent) {
	t.Helper()
	shortSubmitDelays(t)
	return pkinSendRigSized(t, f, 120, 40)
}

// pkinSendRigSized is pkinSendRig with the pane a given size, for a capture
// whose borders span a pane of its own width (ini-cnp).
func pkinSendRigSized(t *testing.T, f *pkinFake, cols, rows int) (*Pane, <-chan AgentEvent) {
	t.Helper()
	// Over io.Pipe, not os.Pipe, so a test may build this rig inside a
	// synctest bubble (mem_pty_test.go); outside one it behaves the same.
	return pkinSendRigOn(t, f, cols, rows, func(t *testing.T) (*Pane, io.ReadCloser) { return paneWithMemPipe(t) })
}

// pkinSendRigOn is pkinSendRigSized over the pipe pipeFor gives: the fidelity
// check runs the same send over os.Pipe and over memPty (ini-8yrl).
func pkinSendRigOn(t *testing.T, f *pkinFake, cols, rows int, pipeFor func(*testing.T) (*Pane, io.ReadCloser)) (*Pane, <-chan AgentEvent) {
	t.Helper()
	p, r := pipeFor(t)
	ptmx := p.ptmx
	p.name = "eng2"
	p.alive = true
	p.emu = vt.NewSafeEmulator(cols, rows)
	events := make(chan AgentEvent, 8)
	p.eventCh = events
	p.claudeVersion = measuredOnlyVersionProbe()
	f.p = p
	f.paint("❯ ")

	if f.busy {
		setSampleMidpoint(t, p, func() {
			// The first sample is the sighter's, during the wait: the one
			// stable frame a busy agent shows. Every later sample, which is
			// the watch after the Enter, is torn while the box holds our
			// text. Counting samples, not reading when the fake saw the
			// Enter, keeps that true under any scheduling. The repaint lands
			// on the box's bottom border: only the composer rows tear a
			// sample (ini-s1kd), so a spinner elsewhere would leave these
			// samples whole and the carried sighting untested.
			if f.samples.Add(1) == 1 || f.cleared.Load() {
				return
			}
			p.emu.Write([]byte("\x1b[3;45H✻ Working " + strconv.Itoa(int(f.frame.Add(1)))))
			f.torn.Store(true)
			f.maybeClear()
		})
	}

	relayInput := f.pasted != nil
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if relayInput {
			// Exercise the real queue when injecting input between writes.
			p.responseLoop()
			return
		}
		buf := make([]byte, 4096)
		for {
			n, err := p.emu.Read(buf)
			if n > 0 {
				_, _ = p.ptmx.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				f.saw(string(buf[:n]))
			}
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		if w, ok := p.emu.InputPipe().(*io.PipeWriter); ok {
			w.CloseWithError(io.EOF)
		}
		_ = ptmx.Close() // the pane drops its own when the test closes it
		_ = r.Close()
		wg.Wait()
		// Only once the readers are gone: they add to inFlight (saw), and an
		// Add racing a Wait is a data race.
		f.inFlight.Wait()
	})
	return p, events
}

func pkinSend(p *Pane, text string) SendVerdict {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	return sendPaneTextLocked(p, text, true)
}

// pkinBusyBound is the confirm window for the busy-agent cells: a bound, not
// a clock (ini-jyh3). The watch returns the moment the box clears after the
// torn sample, so a passing run never reaches it; a 300 ms window here was
// the clock a loaded CI host ran out before the fake's clear landed, and the
// cell read "could not confirm" for a send that was taken.
const pkinBusyBound = 5 * time.Second

// pkinDeliveredByEffect asserts what the send itself answered, delivered,
// and that the fixture really was the busy agent: a sample after the
// sighter's was torn and the box then cleared. The verdict is the effect;
// no window of silence afterwards stands in for it.
func pkinDeliveredByEffect(t *testing.T, f *pkinFake, v SendVerdict) {
	t.Helper()
	if v.Outcome != DeliveryDelivered {
		t.Fatalf("the send answered %q (%s) for a message the fake took", v.Outcome, v.Reason)
	}
	if !f.torn.Load() || !f.cleared.Load() {
		t.Fatalf("torn %v, cleared %v: the fixture did not produce the busy agent", f.torn.Load(), f.cleared.Load())
	}
}

func pkinNoEvent(t *testing.T, events <-chan AgentEvent) {
	t.Helper()
	select {
	case ev := <-events:
		t.Fatalf("reported %q for a message the fake took", ev.Detail)
	case <-time.After(100 * time.Millisecond):
	}
}

// Criterion 1: delivery unchanged. The PTY sees the stash key, the bracketed
// body, then ONE Enter, and the Enter goes out after the 500 ms wait, the
// same as before the sighting existed. Holds at 4af6701 and after.
func TestPkin_DeliveryBytesAndEnterMomentAreUnchanged(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		nma5Window(t, 300*time.Millisecond)
		f := &pkinFake{body: nma5Body, after: "❯ ", takes: func(int) bool { return true }, busy: true}
		p, _ := pkinSendRig(t, f)
		pkinSend(p, nma5Body)

		all, bodyAt, enterAt := f.stream()
		if want := "\x13\x1b[200~" + nma5Body + "\x1b[201~\r"; all != want {
			t.Fatalf("PTY bytes %q, want %q", all, want)
		}
		gap := enterAt.Sub(bodyAt)
		if gap < bracketedPasteSubmitDelay.Get() || gap > bracketedPasteSubmitDelay.Get()+250*time.Millisecond {
			t.Fatalf("Enter went out %s after the body, want the %s wait (plus the belt's first poll)", gap, bracketedPasteSubmitDelay.Get())
		}
	})
}

// Criterion 2, from the real entry point: a busy agent tears every sample
// after the Enter while our text is in the box, then clears it. The body
// was in plain view for the whole wait before the Enter; that sighting
// completes the transition. Before ini-pkin this ended "could not confirm".
func TestPkin_ABusyAgentThatTakesTheEnterIsConfirmed(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		nma5Window(t, pkinBusyBound)
		f := &pkinFake{body: nma5Body, after: "❯ ", takes: func(int) bool { return true }, busy: true}
		p, _ := pkinSendRig(t, f)
		pkinDeliveredByEffect(t, f, pkinSend(p, nma5Body))
		if n := f.enters.Load(); n != 1 {
			t.Fatalf("sent %d Enters, want 1", n)
		}
		if f.frame.Load() == 0 {
			t.Fatal("no post-Enter sample was torn: the fixture did not produce the busy agent")
		}
	})
}

// Criterion 2: Claude's queued-message line in the box is delivery.
func TestPkin_ABusyAgentThatQueuesTheMessageIsConfirmed(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		nma5Window(t, pkinBusyBound)
		f := &pkinFake{body: nma5Body, after: "❯ Press up to edit queued messages", takes: func(int) bool { return true }, busy: true}
		p, _ := pkinSendRig(t, f)
		pkinDeliveredByEffect(t, f, pkinSend(p, nma5Body))
	})
}

// Criterion 3: a box that keeps our text after the Enter still gets one
// resend in the send's own time, and is then held, from the real entry point.
func TestPkin_TextLeftInTheBoxIsStillResentOnceThenHeld(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		nma5Window(t, 300*time.Millisecond)
		f := &pkinFake{body: nma5Body, after: "❯ ", takes: func(int) bool { return false }}
		p, events := pkinSendRig(t, f)
		v := pkinSend(p, nma5Body)
		if b := checkHeld(t, p, v, inTheBox); b.enters != 2 || b.claude.unsure != "Enter not taken twice" {
			t.Fatalf("record %+v, unsure %q", b, b.claude.unsure)
		}
		if got := repaintReports(events); len(got) != 0 {
			t.Fatalf("reported %+v while initech still goes on with it", got)
		}
		if n := f.enters.Load(); n != 2 {
			t.Fatalf("sent %d Enters, want 2 (the Enter and one resend)", n)
		}
	})
}

// A changed composer can hold an operator's draft. The send must
// withhold Enter and the watch must never report that change as delivery.
func TestPkin_ABoxThatOnlyChangedIsNeverConfirmed(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		f := &pkinFake{body: nma5Body, shows: "❯ lunch?", after: "❯ ", takes: func(int) bool { return true }}
		p, events := pkinSendRig(t, f)
		v := pkinSend(p, nma5Body)
		if v.Outcome != DeliveryHeld || v.Receipt == "" || f.enters.Load() != 0 {
			t.Fatalf("foreign text: verdict %+v, Enters %d", v, f.enters.Load())
		}
		if ev := nextSubmitReport(events); !strings.HasPrefix(ev.Detail, withheldVerdictReason) {
			t.Fatalf("missing withheld report: %+v", ev)
		}
		ageBox(p, emptyBoxHoldBound)
		lookAtBox(p, 1)
		toldFailed(t, events, "holds text initech cannot prove is yours; peek before you send it again")
		if f.enters.Load() != 0 {
			t.Fatalf("foreign text: %d Enters", f.enters.Load())
		}
	})
}

// ── the sighting and the carried watch, cell by cell ─────────────────

func pkinSight(t *testing.T, screen, body string) bool {
	t.Helper()
	p, _, _ := proofPane(t)
	nma5Paint(p, screen)
	s := startPreEnterSighting(p, newPendingSubmit(body, "bracketed", ""))
	time.Sleep(3 * composerEchoPoll)
	seen, _ := s.wait()
	return seen
}

func TestPkinSighting_FiresOnOurBodyInTheBox(t *testing.T) {
	if !pkinSight(t, "❯ "+nma5Body, nma5Body) {
		t.Fatal("our body in plain view during the wait: not sighted")
	}
	if !pkinSight(t, "❯ ok?", "ok?") {
		t.Fatal("a short body whole in the box: not sighted")
	}
	if !pkinSight(t, "❯ [Pasted text #1 +59 lines]", longBody(60)) {
		t.Fatal("Claude's placeholder with our exact count: not sighted")
	}
}

// Criterion 4: only our text is a sighting. A box that changed to other
// text, a placeholder of another count, a picker, an empty body and a
// screen with no composer all leave it unseen.
func TestPkinSighting_NeverFiresWithoutOurText(t *testing.T) {
	for name, c := range map[string]struct{ screen, body string }{
		"box changed to other text":    {"❯ half-typed note from the operator about lunch", nma5Body},
		"placeholder of another count": {"❯ [Pasted text #1 +12 lines]", longBody(60)},
		"picker swallowed the paste":   {"Do you want to proceed?\r\n❯ 1. Yes\r\n  2. No", nma5Body},
		"empty body":                   {"❯ ", ""},
		"no composer":                  {"Loading conversation...", nma5Body},
	} {
		if pkinSight(t, c.screen, c.body) {
			t.Errorf("%s: sighted", name)
		}
	}
}

// Criterion 2: with the body seen before the Enter, the first stable sample
// showing a composer without it confirms: an empty box, Claude's queued
// line, or the operator's restored draft.
func TestPkinWatch_ACarriedSightingConfirmsOnTheFirstClearedSample(t *testing.T) {
	nma5Window(t, 300*time.Millisecond)
	for name, box := range map[string]string{
		"empty box":      "❯ ",
		"queued line":    "❯ Press up to edit queued messages",
		"restored draft": "❯ half-typed note from the operator about lunch",
	} {
		p, _, _ := proofPane(t)
		nma5Paint(p, box)
		ps := newPendingSubmit(nma5Body, "bracketed", "")
		ps.seenInBox = true
		start := time.Now()
		if got := confirmSubmit(p, ps, start); got != submitTaken {
			t.Errorf("%s: outcome %d, want taken", name, got)
		}
		if el := time.Since(start); el >= composerEchoPoll {
			t.Errorf("%s: confirmed after %s, want the first sample", name, el)
		}
		// The twin: the same box with no sighting stays unknown.
		if got := confirmSubmit(p, newPendingSubmit(nma5Body, "bracketed", ""), time.Now()); got != submitUnknown {
			t.Errorf("%s, never seen: outcome %d, want unknown", name, got)
		}
	}
}

// Criterion 3 at the cell: a carried sighting never overrides a box that
// still holds our body, and no composer at all stays unknown.
func TestPkinWatch_ACarriedSightingNeverConfirmsAHeldOrMissingBox(t *testing.T) {
	nma5Window(t, 200*time.Millisecond)
	p, _, _ := proofPane(t)
	nma5Paint(p, "❯ "+nma5Body)
	ps := newPendingSubmit(nma5Body, "bracketed", "")
	ps.seenInBox = true
	if got := confirmSubmit(p, ps, time.Now()); got != submitNotTaken {
		t.Fatalf("our body still in the box: outcome %d, want not taken", got)
	}
	nma5Paint(p, "Loading conversation...")
	if got := confirmSubmit(p, ps, time.Now()); got != submitUnknown {
		t.Fatalf("no composer: outcome %d, want unknown", got)
	}
}

// A dialog that opened during the wait takes the Enter, and our body sits
// under it, still unsent. The picker's ❯ row is not a composer: a carried
// sighting must not read it as "the box cleared".
func TestPkinWatch_ADialogAfterTheSightingIsNotTheBoxClearing(t *testing.T) {
	nma5Window(t, 200*time.Millisecond)
	p, _, _ := proofPane(t)
	p.emu.Write([]byte("\x1b[2J\x1b[20;1HDo you want to proceed?\r\n❯ 1. Yes\r\n  2. No"))
	ps := newPendingSubmit(nma5Body, "bracketed", "")
	ps.seenInBox = true
	if got := confirmSubmit(p, ps, time.Now()); got == submitTaken {
		t.Fatal("a permission dialog on screen after the sighting: confirmed as taken")
	}
}

// A wait that gives up on an overstaying sampler reads nothing the sampler is
// still writing (ini-hkxn): the sampler has counted one sample and is blocked
// in its second; the wait, out of window, returns no sighting and an empty
// census, and the sampler then finishes on its own. Events only: the sample
// hook says when the sampler is in its second sample, and holds it there.
func TestPkinSighting_AWaitThatGivesUpReadsNoCensus(t *testing.T) {
	nma5Window(t, 0)
	p, _, _ := proofPane(t)
	nma5Paint(p, "❯ ")
	second, release := make(chan struct{}), make(chan struct{})
	calls := 0
	hook := func(*Pane) {
		calls++
		if calls == 2 {
			close(second)
			<-release
		}
	}
	submitSampleMidpoint.Store(&hook)
	t.Cleanup(func() { submitSampleMidpoint.Store(nil) })
	s := startPreEnterSighting(p, newPendingSubmit(nma5Body, "bracketed", ""))
	<-second
	seen, census := s.wait()
	close(release)
	<-s.done
	if seen || census.before != 0 || census.stable != 0 {
		t.Fatalf("a wait out of window returned seen=%v census=%+v; want nothing read from a running sampler", seen, census)
	}
}
