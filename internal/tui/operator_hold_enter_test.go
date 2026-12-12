package tui

import (
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/x/vt"
	"github.com/gdamore/tcell/v2"
)

// Codex can read a rapid "yes\r" as a paste ending in a newline. Observe
// both the bytes and their arrival times on the child's side of a real send.
func TestOperatorHoldCodexEnterAfterText(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		idle := agentCapture(t, "local-codex-0170-idle")
		entered := make(chan struct{})
		f := &pkinFake{
			body:   holdBody,
			screen: func(s string) string { return "\x1b[2J\x1b[H" + strings.ReplaceAll(s, "\n", "\r\n") },
			shows:  strings.Replace(idle, "› Ask Codex to do anything", "› "+holdBody, 1),
			after:  "› " + holdBody + "\n\n" + idle,
			takes: func(n int) bool {
				if n == 2 {
					close(entered)
				}
				return true
			},
		}
		// Install before starting the rig so it uses the real responseLoop.
		f.pasted = func() {
			for _, r := range "yes" {
				f.p.SendKey(holdKey(r))
			}
			f.p.SendKey(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone))
		}
		p, _ := pkinSendRigSized(t, f, 220, 48)
		p.agentType, p.noBracketedPaste = "codex", true
		f.paint(idle)
		app := &TUI{panes: []PaneView{p}}
		if v := v69Send(t, app, p.Name(), holdBody, true); v.Delivery != DeliveryDelivered {
			t.Fatalf("verdict %+v", v)
		}
		<-entered
		synctest.Wait()
		if got := holdOutside(f); got != "\ryes\r" {
			t.Fatalf("child got %q outside the paste, want the send Enter then yes and Enter", got)
		}
		checkCodexEnterGap(t, f)
	})
}

// The app waits for each key's verdict. Its Enter can never be merged
// with the preceding text, but the two writes can still land together.
func TestOperatorHoldCodexAppEnterAfterText(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := holdRig(t, func(*Pane) {})
		p.agentType = "codex"
		release := p.holdOperatorInput()
		p.streamInput([]byte("yes"))
		done := make(chan SendVerdict, 1)
		go func() {
			done <- keystrokePane(p, "enter", sendOrigin{From: operatorSender})
		}()
		synctest.Wait()
		release()
		if v := <-done; v.Outcome != DeliveryDelivered {
			t.Fatalf("app verdict %+v", v)
		}
		synctest.Wait()
		if got := holdOutside(f); got != "yes\r" {
			t.Fatalf("child got %q from the app", got)
		}
		checkCodexEnterGap(t, f)
	})
}

func checkCodexEnterGap(t *testing.T, f *pkinFake) {
	t.Helper()
	n := len(f.writes)
	if n < 2 || f.writes[n-1].b != "\r" {
		t.Fatalf("Enter merged into text: %+v", f.writes)
	}
	if gap := f.writes[n-1].at.Sub(f.writes[n-2].at); gap != 350*time.Millisecond {
		t.Fatalf("child got Enter %s after text, want 350ms", gap)
	}
}

// Force coalescing behind a blocked PTY. A stream read can already hold
// several keys. No time spent in the queue counts toward the gap.
func TestOperatorHoldCodexStreamEnter(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys []string
	}{
		{"separate", []string{"y", "e", "s", "\r"}},
		{"one read", []string{"yes\r"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, r := paneWithMemPipe(t)
				p.agentType = "codex"
				p.writeInput([]byte("!"))
				synctest.Wait()
				release := p.holdOperatorInput()
				for _, key := range tc.keys {
					p.streamInput([]byte(key))
				}
				release()
				<-time.After(time.Second) // Advance only the bubble clock.
				var prefix [4]byte
				if _, err := io.ReadFull(r, prefix[:]); err != nil || string(prefix[:]) != "!yes" {
					t.Fatalf("prefix %q, %v", prefix, err)
				}
				at := time.Now()
				var key [1]byte
				if _, err := io.ReadFull(r, key[:]); err != nil || key[0] != '\r' {
					t.Fatalf("Enter %q, %v", key, err)
				}
				if gap := time.Since(at); gap != 350*time.Millisecond {
					t.Fatalf("Enter %s after the child took yes, want 350ms", gap)
				}
			})
		})
	}
}

func TestOperatorHoldCodexCloseBeforeEnter(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, r := paneWithMemPipe(t)
		p.agentType = "codex"
		rec := recordPipe(t, r)
		release := p.holdOperatorInput()
		p.streamInput([]byte("yes\rZ"))
		release()
		synctest.Wait()
		p.markClosing()
		<-time.After(time.Second)
		synctest.Wait()
		if got := rec.take(); got != "yes" {
			t.Fatalf("closed during the gap, child got %q, want only yes", got)
		}
	})
}

// Codex gets raw paste bytes by default. An embedded CR belongs to the
// paste, while the separate Enter after the paste must still submit.
func TestOperatorHoldCodexRawPasteThenEnter(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, r := paneWithMemPipe(t)
		p.agentType, p.noBracketedPaste = "codex", true
		rec := recordPipe(t, r)
		release := p.holdOperatorInput()
		p.FlushPaste([]byte("a\rb"))
		p.streamInput([]byte("\r"))
		release()
		synctest.Wait()
		if got := rec.take(); got != "a\rb" {
			t.Errorf("immediate bytes %q, want only the whole paste", got)
		}
		<-time.After(350 * time.Millisecond)
		synctest.Wait()
		if got := rec.take(); got != "\r" {
			t.Errorf("after the gap got %q, want the separate Enter", got)
		}
	})
}

// A held app call can still be writing when Enter arrives from a
// window. That starts another batch within the same replay.
func TestOperatorHoldCodexEnterInNextBatch(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, r := paneWithMemPipe(t)
		p.agentType = "codex"
		p.emu = vt.NewSafeEmulator(80, 24)
		release := p.holdOperatorInput()
		key := make(chan SendVerdict, 1)
		go func() { key <- keystrokePane(p, "y", sendOrigin{From: operatorSender}) }()
		synctest.Wait()
		go release()
		synctest.Wait() // The app key is blocked at the child.
		p.streamInput([]byte("\r"))
		var b [1]byte
		if _, err := io.ReadFull(r, b[:]); err != nil || b[0] != 'y' {
			t.Fatalf("app key %q, %v", b, err)
		}
		at := time.Now()
		if v := <-key; v.Outcome != DeliveryDelivered {
			t.Fatalf("app verdict %+v", v)
		}
		if _, err := io.ReadFull(r, b[:]); err != nil || b[0] != '\r' || time.Since(at) != 350*time.Millisecond {
			t.Fatalf("next batch %q, %v after %s", b, err, time.Since(at))
		}
	})
}

func TestOperatorHoldEnterImmediateControls(t *testing.T) {
	for _, tc := range []struct {
		name, agent string
		held        bool
		keys        []string
	}{
		{"unheld", "codex", false, []string{"yes", "\r"}},
		{"Claude", "claude", true, []string{"yes", "\r"}},
		{"arrow and focus", "codex", true, []string{"\x1b[A", "\r", "\x1b[I\r"}},
		{"no text", "codex", true, []string{"\r", "\r"}},
		{"paste", "codex", true, []string{string(bracketedBody("a\rb"))}},
		{"modified", "codex", true, []string{"yes", "\x1b[13;2u", "\x1b\r"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, r := paneWithMemPipe(t)
				p.agentType = tc.agent
				defer p.markClosing()
				rec := recordPipe(t, r)
				release := func() {}
				if tc.held {
					release = p.holdOperatorInput()
				}
				for _, key := range tc.keys {
					p.streamInput([]byte(key))
				}
				release()
				synctest.Wait()
				if got, want := rec.take(), strings.Join(tc.keys, ""); got != want {
					t.Fatalf("immediate bytes %q, want %q", got, want)
				}
			})
		})
	}
}

// A send can finish between the last letter and Enter. The child still
// sees the letters as a burst, even if Enter was never held.
func TestOperatorHoldCodexEnterJustAfterRelease(t *testing.T) {
	for _, age := range []time.Duration{100 * time.Millisecond, 400 * time.Millisecond} {
		t.Run(age.String(), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, r := paneWithMemPipe(t)
				p.agentType, p.noBracketedPaste = "codex", true
				defer p.markClosing()
				release := p.holdOperatorInput()
				p.streamInput([]byte("yes"))
				release()
				<-time.After(time.Second) // The writer is still blocked at the child.
				read := func(want string) {
					t.Helper()
					got := make([]byte, len(want))
					if _, err := io.ReadFull(r, got); err != nil || string(got) != want {
						t.Fatalf("child got %q, %v, want %q", got, err, want)
					}
				}
				read("yes")
				at := time.Now()
				<-time.After(age)
				p.streamInput([]byte("\r"))
				read("\r")
				if elapsed := time.Since(at); elapsed != max(age, 350*time.Millisecond) {
					t.Errorf("Enter pressed at %s arrived %s after replay", age, elapsed)
				}
				at = time.Now()
				p.streamInput([]byte("x\r"))
				read("x\r")
				if time.Since(at) != 0 {
					t.Error("ordinary typing restarted the replay delay")
				}
			})
		})
	}
}

func TestOperatorHoldCodexOnlyEnterWaitsAfterRelease(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, r := paneWithMemPipe(t)
		p.agentType, p.noBracketedPaste = "codex", true
		defer p.markClosing()
		rec := recordPipe(t, r)
		release := p.holdOperatorInput()
		p.streamInput([]byte("yes"))
		release()
		synctest.Wait()
		<-time.After(100 * time.Millisecond)
		p.FlushPaste([]byte("a\rb"))
		p.streamInput([]byte("\x1b\r"))
		p.streamInput([]byte("z\r"))
		synctest.Wait()
		if got := rec.take(); got != "yesa\rb\x1b\rz" {
			t.Errorf("at 100 ms child got %q, want letters and paste only", got)
		}
		<-time.After(250 * time.Millisecond)
		synctest.Wait()
		if got := rec.take(); got != "\r" {
			t.Errorf("at 350 ms child got %q, want only Enter", got)
		}
	})
}

// A second replay can coalesce a raw paste with an earlier key while the
// first replay's deadline is live. Its internal CR still belongs to the paste.
func TestOperatorHoldCodexMergedPasteAfterRelease(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, r := paneWithMemPipe(t)
		p.agentType, p.noBracketedPaste = "codex", true
		defer p.markClosing()
		release := p.holdOperatorInput()
		p.streamInput([]byte("yes"))
		release()
		synctest.Wait() // Keep the first write blocked.
		release = p.holdOperatorInput()
		p.streamInput([]byte("z"))
		p.FlushPaste([]byte("a\rb"))
		release()
		rec := recordPipe(t, r)
		synctest.Wait()
		if got := rec.take(); got != "yesza\rb" {
			t.Errorf("immediately got %q, want the whole paste", got)
		}
	})
}
