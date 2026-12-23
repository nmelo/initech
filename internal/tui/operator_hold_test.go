package tui

import (
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/gdamore/tcell/v2"
)

// A key the operator types while a message is being typed into the
// same pane (between its first byte and its Enter) is held, and reaches the
// child after the Enter, in arrival order. Driven through the whole send
// (sendPaneTextLocked) against the fake Claude, in a synctest bubble.

const holdBody = "status: the build is green, about 8."

// holdRig is a send rig whose fake Claude runs during, once the send's paste
// ends and before it paints the body, standing for the operator typing between
// the paste and the submit.
func holdRig(t *testing.T, during func(p *Pane)) (*Pane, *pkinFake) {
	t.Helper()
	f := &pkinFake{body: holdBody, after: "❯ ", takes: func(int) bool { return true }}
	var once sync.Once
	f.pasted = func() { once.Do(func() { during(f.p) }) }
	p, _ := pkinSendRig(t, f)
	return p, f
}

// holdOutside is everything the child read outside a bracketed paste.
func holdOutside(f *pkinFake) string {
	all, _, _ := f.stream()
	return outsidePaste(all)
}

func holdKey(r rune) *tcell.EventKey { return tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone) }

// AC1, AC2: a key typed between the paste and the Enter is not submitted
// with the body; it reaches the box after the Enter.
func TestOperatorKeyBetweenPasteAndEnter_LandsAfterTheEnter(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(p *Pane) { p.SendKey(holdKey('y')) })
		if v := pkinSend(p, holdBody); v.Outcome != DeliveryDelivered {
			t.Fatalf("verdict %+v", v)
		}
		synctest.Wait()
		if got := holdOutside(f); got != "\x13\ry" {
			t.Fatalf("outside the paste the child read %q, want the stash key, the Enter, then the operator's y", got)
		}
	})
}

// A raw send has no confirmation sample. Stop responseLoop between its
// read of the encoded Enter and its write to the child queue.
func TestOperatorHoldRawEnterPrecedesStreamKey(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, r := paneWithMemPipe(t)
		p.emu = vt.NewSafeEmulator(80, 24)
		p.noBracketedPaste = true
		rec := recordPipe(t, r)
		done := make(chan SendVerdict, 1)
		go func() { done <- pkinSend(p, holdBody) }()
		synctest.Wait()
		if got := rec.take(); got != holdBody {
			t.Errorf("raw paste = %q", got)
		}
		p.streamInput([]byte("k"))
		var b [16]byte
		n, err := p.emu.Read(b[:])
		if err != nil || string(b[:n]) != "\r" {
			t.Fatalf("encoded Enter = %q, %v", b[:n], err)
		}
		synctest.Wait()
		p.writeInput(b[:n])
		go p.responseLoop()
		v := <-done
		synctest.Wait()
		_ = p.emu.InputPipe().(*io.PipeWriter).Close()
		if got := rec.take(); got != "\rk" || v.Outcome != DeliveryUnchecked {
			t.Fatalf("after raw body = %q, verdict %+v", got, v)
		}
	})
}

// Read the Enter as responseLoop does, with a stream key and a paste
// arriving after the watch was claimed but before Enter was queued.
func TestOperatorHoldLateEnterPrecedesKeyAndPaste(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, r := paneWithMemPipe(t)
		p.emu = vt.NewSafeEmulator(80, 24)
		p.receipts = newReceiptBook()
		rec := recordPipe(t, r)
		ps := newPendingSubmit(holdBody, "bracketed", "")
		ps.deadline = time.Now().Add(withheldSubmitWindow)
		p.pendingSubmit = ps
		done := make(chan bool, 1)
		go func() {
			p.sendMu.Lock()
			defer p.sendMu.Unlock()
			done <- p.deliverWithheldSubmit(ps, "repaint")
		}()
		synctest.Wait()
		if xl9Pending(p) != nil {
			t.Fatal("the submit was not claimed")
		}
		p.streamInput([]byte("k"))
		p.FlushPaste([]byte("paste"))
		// Pause between the two halves of responseLoop. Without the
		// encoder handoff the replay overtakes this already-read Enter.
		var b [16]byte
		n, err := p.emu.Read(b[:])
		if err != nil || string(b[:n]) != "\r" {
			t.Fatalf("encoded Enter = %q, %v", b[:n], err)
		}
		synctest.Wait()
		p.writeInput(b[:n])
		go p.responseLoop()
		ok := <-done
		synctest.Wait()
		_ = p.emu.InputPipe().(*io.PipeWriter).Close()
		if got := rec.take(); !ok || got != "\rk"+string(bracketedBody("paste")) {
			t.Fatalf("claimed Enter, stream and paste reached the child as %q, delivered %v", got, ok)
		}
	})
}

// A byte comparison alone misses ESC b being parsed as Alt+b. Keep the
// reader blocked until replay finishes so adjacent writes can coalesce.
func TestOperatorHoldEscapeStaysSeparate(t *testing.T) {
	for _, next := range []string{"b", "\r"} {
		sendBubble(t, func(t *testing.T) {
			p, r := paneWithMemPipe(t)
			p.writeInput([]byte("!"))
			synctest.Wait()
			release := p.holdOperatorInput()
			p.streamInput([]byte("\x1b"))
			p.streamInput([]byte(next))
			p.streamInput([]byte("\x1bb")) // An intentional Alt+b stays one chord.
			p.streamInput(bracketedBody("paste"))
			release()
			// Advance only the bubble clock past any gap incorrectly
			// timed from enqueue instead of the child's read.
			<-time.After(250 * time.Millisecond)
			read := func(want string) {
				t.Helper()
				buf := make([]byte, len(want))
				if _, err := io.ReadFull(r, buf); err != nil || string(buf) != want {
					t.Fatalf("got %q, %v, want %q", buf, err, want)
				}
			}
			read("!\x1b")
			at := time.Now()
			read(next)
			if gap := time.Since(at); gap != 120*time.Millisecond {
				t.Errorf("Esc followed by %q after %s, want 120ms after the child took Esc", next, gap)
			}
			at = time.Now()
			read("\x1bb" + string(bracketedBody("paste")))
			if time.Since(at) != 0 {
				t.Fatal("a chord or paste was split")
			}
		})
	}
}

func TestOperatorHoldCloseDuringEscapeGapStopsReplay(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, r := paneWithMemPipe(t)
		p.writeInput([]byte("!")) // Keep the two replayed keys in one item.
		synctest.Wait()
		release := p.holdOperatorInput()
		p.streamInput([]byte("\x1b"))
		p.streamInput([]byte("b"))
		release()
		var prefix [2]byte
		if _, err := io.ReadFull(r, prefix[:]); err != nil || string(prefix[:]) != "!\x1b" {
			t.Fatalf("before close = %q, %v", prefix, err)
		}
		p.markClosing()
		rec := recordPipe(t, r)
		<-time.After(250 * time.Millisecond) // Past the gap on the bubble clock.
		if got := rec.take(); got != "" {
			t.Fatalf("replay wrote %q after close", got)
		}
	})
}

func TestOperatorHoldUnheldEscapeGoesStraightThrough(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, r := paneWithMemPipe(t)
		rec := recordPipe(t, r)
		p.streamInput([]byte("\x1b"))
		p.streamInput([]byte("b"))
		synctest.Wait()
		if got := rec.take(); got != "\x1bb" {
			t.Fatalf("without a replay the child got %q immediately, want Esc and b", got)
		}
	})
}

func TestOperatorHoldLocalAndAppEscapeStaysSeparate(t *testing.T) {
	for _, path := range []string{"window", "app"} {
		t.Run(path, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, f := holdRig(t, func(*Pane) {})
				seen := make(chan struct{})
				f.key = func(b string) {
					if strings.HasSuffix(b, "b") {
						close(seen)
					}
				}
				release := p.holdOperatorInput()
				if path == "window" {
					p.SendKey(tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
				} else {
					go func() {
						if v := keystrokePane(p, "esc", sendOrigin{From: operatorSender}); v.Outcome != DeliveryDelivered {
							t.Errorf("Esc verdict %+v", v)
						}
					}()
					synctest.Wait()
				}
				p.SendKey(holdKey('b'))
				release()
				<-seen
				synctest.Wait()
				if got := holdOutside(f); got != "\x1bb" || len(f.writes) != 2 || f.writes[1].at.Sub(f.writes[0].at) != 120*time.Millisecond {
					t.Fatalf("Esc and b must reach the child 120ms apart, got %q in %d writes", got, len(f.writes))
				}
			})
		})
	}
}

func TestOperatorHoldLetsTerminalRepliesThrough(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(*Pane) {})
		release := p.holdOperatorInput()
		p.SendKey(holdKey('x'))
		p.emu.Write([]byte("\x1b[H\x1b[6n")) // home, then request the cursor position
		synctest.Wait()
		if got := holdOutside(f); got != "\x1b[1;1R" {
			t.Errorf("while holding x, child got %q, want just the cursor reply", got)
		}
		release()
		synctest.Wait()
		if got := holdOutside(f); got != "\x1b[1;1Rx" {
			t.Errorf("after release, child got %q", got)
		}
	})
}

func TestOperatorHoldReportsWaitWithoutCountingAsTyping(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(*Pane) {})
		release := p.holdOperatorInput()
		const click, wheel, focus = "\x1b[<0;3;2M", "\x1b[<64;3;2M", "\x1b[I"
		for _, report := range []string{click, wheel, focus} {
			p.streamInput([]byte(report))
		}
		synctest.Wait()
		if got := holdOutside(f); got != "" {
			t.Errorf("reports during send = %q", got)
		}
		release()
		synctest.Wait()
		if got := holdOutside(f); got != click+wheel+focus {
			t.Errorf("reports after release = %q", got)
		}
		if _, typed := p.sinceOperatorKey(time.Now()); typed {
			t.Error("a mouse or focus report started a typing pause")
		}
	})
}

// The stream has no event boundaries. A report and the following key can
// arrive in the same read. Only a read made entirely of reports is exempt.
func TestOperatorHoldStreamKeyAfterReport(t *testing.T) {
	for _, reports := range []string{"\x1b[<0;3;2M", "\x1b[M !!", "\x1b[I\x1b[<64;3;2m\x1b[O"} {
		sendBubble(t, func(t *testing.T) {
			p, f := holdRig(t, func(*Pane) {})
			release := p.holdOperatorInput()
			p.streamInput([]byte(reports))
			if _, typed := p.sinceOperatorKey(time.Now()); typed {
				t.Errorf("reports %q counted as typing", reports)
			}
			p.streamInput([]byte(reports + "k"))
			if _, typed := p.sinceOperatorKey(time.Now()); !typed {
				t.Errorf("key after %q did not start the pause", reports)
			}
			release()
			synctest.Wait()
			if got := holdOutside(f); got != reports+reports+"k" || p.operatorKeys.Load() != 1 {
				t.Errorf("child got %q, edits = %d, want only k counted", got, p.operatorKeys.Load())
			}
		})
	}
}

// The first clear frame can confirm the submit before the draft returns.
// Model a restore in the next few frames, on the bubble's clock.
func TestOperatorHoldFollowsRestoredDraft(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(p *Pane) {
			p.SendKey(holdKey('d'))
			p.SendKey(holdKey('e'))
		})
		var mu sync.Mutex
		box, stash := "abc", ""
		f.paint("❯ " + box)
		restored := make(chan struct{})
		f.key = func(b string) {
			mu.Lock()
			defer mu.Unlock()
			switch b {
			case "\x13":
				stash, box = box, ""
			case "\r":
				time.AfterFunc(120*time.Millisecond, func() {
					mu.Lock()
					defer mu.Unlock()
					box = stash
					f.paint("❯ " + box)
					close(restored)
				})
				return
			default:
				box += b
			}
			f.paint("❯ " + box)
		}
		if v := pkinSend(p, holdBody); v.Outcome != DeliveryDelivered {
			t.Fatalf("verdict %+v", v)
		}
		<-restored
		synctest.Wait()
		if got, ok := composerTail(p); !ok || got != "abcde" {
			t.Fatalf("box after restore = %q, want abcde", got)
		}
	})
}

// holdAfterEnter is what the child read after the send's first Enter (the
// whole stream, pastes included), and whether there was an Enter.
func holdAfterEnter(f *pkinFake) (string, bool) {
	all, _, _ := f.stream()
	end := strings.Index(all, "\x1b[201~")
	if end < 0 {
		return "", false
	}
	rest := all[end+len("\x1b[201~"):]
	i := strings.Index(rest, "\r")
	if i < 0 {
		return "", false
	}
	return rest[i+1:], true
}

// Each operator input path is held while the send types and reaches
// the child after its Enter. Window 1's key and paste, Shift+Enter, a mouse
// click, another window's stream.
func TestOperatorInputEachPath_IsHeldUntilTheEnter(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(p *Pane)
		input func(p *Pane)
		want  string
	}{
		{"window 1 key", nil, func(p *Pane) { p.SendKey(holdKey('y')) }, "y"},
		{"shift+enter", nil, func(p *Pane) { p.SendKey(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModShift)) }, "\x1b[13;2u"},
		{"window 1 paste", nil, func(p *Pane) { p.FlushPaste([]byte("pasted")) }, "\x1b[200~pasted\x1b[201~"},
		{"paste markers", nil, func(p *Pane) { p.SendPaste(true); p.SendPaste(false) }, "\x1b[200~\x1b[201~"},
		{"mouse click", func(p *Pane) { p.emu.Write([]byte("\x1b[?1000h")) },
			func(p *Pane) { p.ForwardMouse(uv.MouseClickEvent(uv.Mouse{X: 2, Y: 1, Button: uv.MouseLeft})) }, "\x1b[M"},
		{"another window's stream", nil, func(p *Pane) { p.streamInput([]byte("zz")) }, "zz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, f := holdRig(t, tc.input)
				if tc.setup != nil {
					tc.setup(p)
				}
				if v := pkinSend(p, holdBody); v.Outcome != DeliveryDelivered {
					t.Fatalf("verdict %+v", v)
				}
				synctest.Wait()
				after, ok := holdAfterEnter(f)
				if !ok || !strings.HasPrefix(after, tc.want) {
					all, _, _ := f.stream()
					t.Fatalf("after the Enter the child read %q (Enter seen %v), want it to start %q; whole stream %q", after, ok, tc.want, all)
				}
				if n := p.heldOperatorInput(); n != 0 {
					t.Errorf("%d pieces still held after the send", n)
				}
			})
		})
	}
}

// A real app key follows the keystroke command path. A viewer paste arrives
// on the control stream. Both wait for their verdict off the UI goroutine.
func TestOperatorInputAppAndViewerKeepTheirPlace(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(*Pane) {})
		release := p.holdOperatorInput()
		p.SendKey(holdKey('a'))
		key := make(chan SendVerdict, 1)
		go func() { key <- keystrokePane(p, "y", sendOrigin{From: operatorSender}) }()
		synctest.Wait()
		p.streamInput([]byte("b"))
		paste := make(chan struct{})
		go func() {
			p.SendOperatorText("viewer", false)
			close(paste)
		}()
		synctest.Wait()
		p.SendKey(holdKey('c'))
		if got, _, _ := f.stream(); got != "" {
			t.Errorf("input during the send = %q", got)
		}
		if n := p.operatorKeys.Load(); n != 0 {
			t.Errorf("%d held keys counted as composer edits", n)
		}
		if _, typed := p.sinceOperatorKey(time.Now()); !typed {
			t.Error("held keys did not start the typing pause")
		}
		release()
		if n := p.operatorKeys.Load(); n != 5 {
			t.Errorf("replayed edits = %d, want 5", n)
		}
		if v := <-key; v.Outcome != DeliveryDelivered {
			t.Errorf("app key verdict %+v", v)
		}
		<-paste
		synctest.Wait()
		if got, _, _ := f.stream(); got != "ayb\x1b[200~viewer\x1b[201~c" {
			t.Fatalf("app key and viewer paste out of order: %q", got)
		}
	})
}

func TestHeldOperatorInput_IsReleasedInArrivalOrder(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(p *Pane) {
			p.SendKey(holdKey('a'))
			p.SendKey(tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone))
			p.FlushPaste([]byte("P"))
			buf := []byte("s")
			p.streamInput(buf)
			buf[0] = 'x' // the daemon reuses its read buffer
			p.SendKey(tcell.NewEventKey(tcell.KeyCtrlC, 0, tcell.ModNone))
			p.SendKey(tcell.NewEventKey(tcell.KeyCtrlZ, 0, tcell.ModCtrl))
			p.SendKey(holdKey('b'))
			p.SendKey(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
		})
		entered := make(chan struct{})
		f.takes = func(n int) bool {
			if n == 2 {
				close(entered)
			}
			return true
		}
		if v := pkinSend(p, holdBody); v.Outcome != DeliveryDelivered {
			t.Fatalf("verdict %+v", v)
		}
		<-entered
		synctest.Wait()
		after, _ := holdAfterEnter(f)
		if want := "a\x1b\x1b[200~P\x1b[201~s\x03b\r"; after != want {
			t.Fatalf("after the Enter the child read %q, want %q", after, want)
		}
	})
}

// Fail just the body write. Closing the entire queue would also throw
// away the released keys, making this test exercise a dead pane.
type failBodyPty struct{ *memPty }

func (w failBodyPty) Write(b []byte) (int, error) {
	if strings.Contains(string(b), holdBody) {
		return 0, io.ErrShortWrite
	}
	return w.memPty.Write(b)
}

func TestASendThatFailsMidWay_ReleasesTheHeldKeysInOrder(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		f := &pkinFake{body: holdBody, pasted: func() {}}
		f.key = func(b string) {
			if b == "\x13" {
				f.p.SendKey(holdKey('a'))
				f.p.SendKey(holdKey('b'))
			}
		}
		p, _ := pkinSendRigOn(t, f, 120, 40, func(t *testing.T) (*Pane, io.ReadCloser) {
			r, w := memPipe(t)
			return &Pane{ptmx: failBodyPty{w}}, r
		})
		if v := pkinSend(p, holdBody); v.Outcome != DeliveryDeferred {
			t.Fatalf("body write failure returned %+v", v)
		}
		synctest.Wait()
		if got, _, _ := f.stream(); got != "\x13ab" {
			t.Fatalf("child read %q, want the stash key, then a and b", got)
		}
	})
}

func TestOperatorInputReleasedWhenEchoExpires(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(p *Pane) { p.SendKey(holdKey('k')) })
		p.receipts = newReceiptBook()
		f.shows = "❯ " // no echo, so Enter must be withheld
		v := pkinSend(p, holdBody)
		if v.Outcome != DeliveryUnconfirmed || p.book().state(p.name, v.Receipt).State != ReceiptHeld {
			t.Fatalf("no echo returned %+v", v)
		}
		synctest.Wait()
		if got := holdOutside(f); got != "\x13k" {
			t.Fatalf("child read %q, want the stash and released k without an Enter", got)
		}
		_, pasted, _ := f.stream()
		if gap := f.writes[len(f.writes)-1].at.Sub(pasted); gap < composerEchoWindow {
			t.Errorf("key reached child after %v, before echo expiry", gap)
		}
		// Even an exact repaint can be stale once the child has our key.
		f.paint("❯ " + holdBody)
		p.maybeRetryWithheldSubmit()
		synctest.Wait()
		if got := p.book().state(p.name, v.Receipt); got.State != ReceiptDropped || holdOutside(f) != "\x13k" {
			t.Fatalf("late repaint after a key: receipt %+v, child read %q", got, holdOutside(f))
		}
	})
}

// The second message is already waiting before the operator types. It
// must check the quiet gap when it gets its turn, even on an idle pane.
func TestAKeyHeldDuringASend_StillHoldsTheNextMessage(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		withTypingHold(t, 4*time.Second, 30*time.Second)
		pasted, resume := make(chan struct{}), make(chan struct{})
		p, f := holdRig(t, func(*Pane) {
			close(pasted)
			<-resume
		})
		first := make(chan SendVerdict, 1)
		go func() { first <- p.SendTextVerdict(holdBody, true) }()
		<-pasted
		// Stop the second caller at the turn boundary. A broken hold
		// would otherwise block on sendMu, which is not a durable
		// synctest wait, before the test could inject its key.
		next := startHold(p)
		synctest.Wait()
		typed := time.Now()
		p.SendKey(holdKey('y'))
		close(resume)
		if v := <-first; v.Outcome != DeliveryDelivered {
			t.Fatalf("first send returned %+v", v)
		}
		endTurn := <-next
		defer endTurn()
		if v := pkinSend(p, holdBody); v.Outcome != DeliveryDelivered {
			t.Fatalf("second send returned %+v", v)
		}
		synctest.Wait()
		if got := holdOutside(f); got != "\x13\ry\x13\r" {
			t.Fatalf("outside pastes = %q, want y between the two sends", got)
		}
		var lastStash time.Time
		for _, w := range f.writes {
			if w.b == "\x13" {
				lastStash = w.at
			}
		}
		if gap := lastStash.Sub(typed); gap != 4*time.Second {
			t.Fatalf("second send started after %v, want four seconds from the key", gap)
		}
	})
}

// The agent send (Codex) holds the operator's input the same way.
func TestAgentSend_HoldsTheOperatorKeyUntilTheEnter(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const msg = "Reply with exactly Amber Receipt. Use no tools."
		idle := agentCapture(t, "local-codex-0170-idle")
		app, p, f := agentCaptureRig(t, "codex", idle)
		f.body = msg
		f.shows = strings.Replace(idle, "› Ask Codex to do anything", "› "+msg, 1)
		f.after = "› " + msg + "\n\n" + idle
		var once sync.Once
		f.pasted = func() { once.Do(func() { f.p.SendKey(holdKey('y')) }) }
		if v := v69Send(t, app, p.Name(), msg, true); v.Delivery != DeliveryDelivered {
			t.Fatalf("verdict %+v", v)
		}
		synctest.Wait()
		if got := holdOutside(f); got != "\ry" {
			t.Fatalf("outside the paste the child read %q, want the Enter, then y", got)
		}
	})
}

// Feed it nothing: with no send in flight, a key reaches the child at once,
// and nothing is held; after a send ends, the next key goes straight in.
func TestWithNoSendInFlight_AKeyGoesInAtOnce(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(p *Pane) {})
		other, _ := holdRig(t, func(*Pane) {})
		release := other.holdOperatorInput()
		p.SendKey(holdKey('k'))
		synctest.Wait()
		release()
		if got := holdOutside(f); got != "k" || p.heldOperatorInput() != 0 {
			t.Fatalf("the child read %q, %d held; want k at once", got, p.heldOperatorInput())
		}
		pkinSend(p, holdBody)
		p.SendKey(holdKey('m'))
		synctest.Wait()
		if got := holdOutside(f); got != "k\x13\rm" || p.heldOperatorInput() != 0 {
			t.Fatalf("after a send the child read %q, %d held; want m straight in", got, p.heldOperatorInput())
		}
	})
}

func (p *Pane) heldOperatorInput() int {
	p.opHold.mu.Lock()
	defer p.opHold.mu.Unlock()
	return len(p.opHold.held)
}

// The app gets the normal refusal if the screen changes during the send.
func TestOperatorHoldAppKeyChecksTrustAtRelease(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(*Pane) {})
		release := p.holdOperatorInput()
		done := make(chan SendVerdict, 1)
		go func() { done <- keystrokePane(p, "enter", sendOrigin{From: operatorSender}) }()
		synctest.Wait()
		r0q14Paint(t, p, lvxwFixture(t, "haiku316_trust_w100.txt"))
		release()
		if v := <-done; v.Outcome != DeliveryNotDelivered || v.Reason != r0q14EnterOnNo {
			t.Errorf("app Enter on the trust prompt: %+v", v)
		}
		synctest.Wait()
		if got := holdOutside(f); got != "" {
			t.Errorf("trust prompt received %q", got)
		}
		if p.operatorKeys.Load() != 0 {
			t.Error("a refused key counted as a composer edit")
		}
	})
}

// Let the reader run only after the send returns. Replay must not create
// a wedge just because a burst contains more events than the queue has slots.
func TestOperatorHoldBurstFitsTheInputQueue(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, r := paneWithMemPipe(t)
		release := p.holdOperatorInput()
		want := strings.Repeat("ab", inputQueueCap)
		for i := range want {
			p.streamInput([]byte(want[i : i+1]))
		}
		release()
		var out strings.Builder
		go func() { _, _ = io.Copy(&out, r) }()
		synctest.Wait()
		if out.String() != want {
			t.Errorf("got %d bytes, want %d in arrival order", out.Len(), len(want))
		}
	})
}

// The first Enter is ignored. Keys arriving during confirmation must stay
// behind the retry, even though they arrived after a submit was attempted.
func TestOperatorHoldThroughSubmitRetry(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(*Pane) {})
		f.takes = func(attempt int) bool {
			if attempt == 1 {
				p.SendKey(holdKey('x'))
				return false
			}
			p.streamInput([]byte("y"))
			return true
		}
		if v := pkinSend(p, holdBody); v.Outcome != DeliveryDelivered {
			t.Fatalf("verdict %+v", v)
		}
		synctest.Wait()
		if got := holdOutside(f); got != "\x13\r\rxy" {
			t.Fatalf("outside paste = %q, want both keys after both Enters", got)
		}
	})
}

// Resume mail and a released agent queue take sendMu without deliverClean.
// Both must observe the same pause as the next send from a waiting caller.
func TestOperatorHoldPausesQueuedMail(t *testing.T) {
	for _, kind := range []string{"resume", "agent"} {
		t.Run(kind, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				withTypingHold(t, 4*time.Second, 30*time.Second)
				var p *Pane
				var f *pkinFake
				m := QueuedMessage{Message: made(Message{Text: holdBody, Enter: true})}
				if kind == "agent" {
					idle := agentCapture(t, "local-codex-0170-idle")
					_, p, f = agentCaptureRig(t, "codex", idle)
					f.shows = strings.Replace(idle, "› Ask Codex to do anything", "› "+holdBody, 1)
					f.after = "› " + holdBody + "\n\n" + idle
					p.messageQueue = []QueuedMessage{m}
				} else {
					p, f = holdRig(t, func(*Pane) {})
				}
				release := p.holdOperatorInput()
				typed := time.Now()
				p.SendKey(holdKey('y'))
				release()
				synctest.Wait()
				if kind == "agent" {
					p.drainAgentQueue()
				} else if v := (&TUI{}).injectText(p, m); v.Outcome != DeliveryDelivered {
					t.Fatalf("resume verdict %+v", v)
				}
				synctest.Wait()
				if got, _, _ := f.stream(); !strings.HasPrefix(got, "y") || !strings.Contains(got, holdBody) {
					t.Fatalf("wanted key followed by queued message, got %q", got)
				}
				if gap := f.writes[1].at.Sub(typed); gap != 4*time.Second {
					t.Fatalf("queued mail started after %s, want four seconds", gap)
				}
			})
		})
	}
}

func TestOperatorHoldAllowsWithdrawalDuringPause(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		withTypingHold(t, 4*time.Second, 30*time.Second)
		_, p, f := agentCaptureRig(t, "codex", agentCapture(t, "local-codex-0170-idle"))
		p.receipts = newReceiptBook()
		m := QueuedMessage{Message: made(Message{Text: holdBody, Enter: true, Receipt: "waiting", From: "sender"})}
		p.messageQueue = []QueuedMessage{m}
		p.noteReceipt(m, ReceiptHeld)
		p.SendKey(holdKey('k'))
		done := make(chan struct{})
		go func() {
			defer close(done)
			p.drainAgentQueue()
		}()
		synctest.Wait()
		if p.HeldMessages() != 1 {
			t.Error("the drain did not pause for typing")
		}
		if p.sendMu.TryLock() {
			p.sendMu.Unlock()
		} else {
			t.Error("the drain took the send lock during the typing pause")
		}
		start := time.Now()
		answer, err := p.withdrawReceipt(m.Receipt, m.From)
		if err != nil || answer != "withdrawn: waiting" || time.Since(start) != 0 {
			t.Errorf("withdrawal after %v: %q, %v", time.Since(start), answer, err)
		}
		<-done
		if got, _, _ := f.stream(); got != "k" || p.HeldMessages() != 0 {
			t.Fatalf("after withdrawal: child read %q, %d held", got, p.HeldMessages())
		}
	})
}

func TestOperatorHoldKeepsDialogLatchedUntilReplay(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, _ := holdRig(t, func(*Pane) {})
		for _, input := range []func(){
			func() { p.SendKey(holdKey('y')) },
			func() { p.SendKey(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModShift)) },
			func() { p.ForwardMouse(uv.MouseClickEvent{Button: uv.MouseLeft}) },
		} {
			p.latchDialogOpen("dialog")
			release := p.holdOperatorInput()
			input()
			if !p.dialogLatched() {
				t.Error("held input cleared the dialog before it reached the pane")
			}
			release()
			if p.dialogLatched() {
				t.Error("operator action left the dialog latched")
			}
		}
	})
}
