package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// An agent that has drawn nothing since the first Enter may not have read it. A
// command can open a menu, and a second Enter behind it would choose from it. So
// a command gets one Enter until the agent draws, and other words two.
func TestSecondEnter_NoneBehindACommandNobodyRead(t *testing.T) {
	for text, want := range map[string]int{"/model": 1, boxNote: 2} {
		t.Run(text, func(t *testing.T) {
			eachSeat(t, []string{"codex", "claude"}, func(t *testing.T, s *boxSeat) {
				s.set(func() { s.frozen = true })
				time.Sleep(time.Second) // what drew before is before the Enter
				s.send(text)
				for range 30 { // the record's looks, on a screen that stands still
					time.Sleep(time.Second)
					s.p.tendBoxText()
				}
				s.mu.Lock()
				pending := s.pending
				s.mu.Unlock()
				if pending != want {
					t.Fatalf("%d Enters wait for the frozen agent, want %d", pending, want)
				}
				s.wake()
				s.ticks(20 * time.Second)
				if s.got(text) != 1 {
					t.Fatalf("in %d times", s.got(text))
				}
			})
		})
	}
}

// Once the agent has drawn, a command that still stands in the box gets its
// second Enter from the send itself, also when it draws only after a second.
func TestSecondEnter_ACommandInAnAgentThatDraws(t *testing.T) {
	for _, first := range []time.Duration{300 * time.Millisecond, 1500 * time.Millisecond} {
		t.Run(first.String(), func(t *testing.T) {
			eachSeat(t, []string{"codex", "claude"}, func(t *testing.T, s *boxSeat) {
				s.set(func() { s.ignores = 1 })
				time.Sleep(time.Second) // what drew before is before the Enter
				go func() {
					for s.f.enters.Load() == 0 {
						time.Sleep(10 * time.Millisecond)
					}
					time.Sleep(first)
					for range 20 {
						s.draw()
						time.Sleep(300 * time.Millisecond)
					}
				}()
				s.send("/model")
				if n := s.f.enters.Load(); n != 2 {
					t.Fatalf("%d Enters by the end of the send, want 2", n)
				}
				s.ticks(20 * time.Second)
				if s.got("/model") != 1 || s.f.enters.Load() != 2 {
					t.Fatalf("in %d times with %d Enters", s.got("/model"), s.f.enters.Load())
				}
			})
		})
	}
}

// Claude's second Enter goes out only on the screen that was read: not behind a
// key of a person, and not while bytes wait that nobody has read yet.
func TestSecondEnter_ClaudeOnlyOnTheScreenThatWasRead(t *testing.T) {
	for name, tc := range map[string]struct {
		between func(p *Pane)
		enters  int32
		unsure  string
	}{
		"nothing between": {func(*Pane) {}, 2, "Enter not taken twice"},
		"a person's key":  {func(p *Pane) { p.operatorKeys.Store(7) }, 1, ""},
		"bytes unread":    {func(p *Pane) { p.outputPending.Store(true) }, 1, "the screen moved until"},
		"a new screen":    {func(p *Pane) { p.writes.Add(1) }, 1, "the screen moved until"},
	} {
		t.Run(name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, submits, _ := proofPane(t)
				nma5Paint(p, "❯ "+nma5Body)
				n := nma5Enters(t, submits, func(int) {})
				ps := newPendingSubmit(nma5Body, "bracketed", "")
				start := time.Now()
				setSampleMidpoint(t, p, func() {
					if time.Since(start) > submitConfirmWindow { // the look before the second key
						tc.between(p)
					}
				})
				sendSubmitKey(p.emu, p.submitKey)
				v := confirmAndRetrySubmit(p, ps)
				synctest.Wait()
				if n.Load() != tc.enters || v.Outcome == DeliveryDelivered {
					t.Fatalf("%d Enters, want %d; %+v", n.Load(), tc.enters, v)
				}
				if !strings.HasPrefix(ps.unsure, tc.unsure) {
					t.Errorf("kept as %q, want %q", ps.unsure, tc.unsure)
				}
			})
		})
	}
}
