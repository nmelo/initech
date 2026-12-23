package tui

import (
	"testing"
	"testing/synctest"
	"time"
)

// A message is known to be in before the one who typed it lets it go. The held
// file is written at that moment, and on a loaded Mac that takes a while: the
// same words sent again then were typed a second time.
func TestLetGo_TheSameWordsAtThatMomentAreNotTyped(t *testing.T) {
	for name, deliver := range map[string]func(s *boxSeat, m QueuedMessage){
		"a wake": func(s *boxSeat, m QueuedMessage) {
			s.p.typeInHand([]QueuedMessage{m})
			newTestTUI(s.p).typeWakeMail(s.p, []QueuedMessage{m})
		},
		"the queue": func(s *boxSeat, m QueuedMessage) {
			s.p.requeueFront(m)
			s.p.drainModalQueue()
		},
		"a late wake's mail": func(s *boxSeat, m QueuedMessage) {
			stale := testPane(s.p.name)
			stale.messageQueue = []QueuedMessage{m}
			if err := newTestTUI(s.p).resumePane(stale, "eng1"); err != nil {
				panic(err)
			}
			time.Sleep(20 * time.Second) // the other engines take it from their queue
		},
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				m := newMessage(boxNote, "eng1", true)
				s.p.beginSend(m)
				s.p.endSend(m, SendVerdict{Outcome: DeliveryHeld, Receipt: m.Receipt})
				inHand, again, done := false, false, make(chan struct{})
				s.p.mu.Lock()
				s.p.heldHook = func(p *Pane) {
					p.mu.Lock()
					has := p.heldTyping != nil || p.redelivering != nil || len(p.heldInHand) > 0
					now := inHand && !has && !again && len(p.messageQueue) == 0
					inHand, again = has, again || now
					p.mu.Unlock()
					if now {
						go func() {
							defer close(done)
							s.resend(boxNote, "eng1", true, false)
						}()
						time.Sleep(3 * time.Second) // the write to a slow disk
					}
				}
				s.p.mu.Unlock()
				deliver(s, waitingFrom(m, time.Now()))
				synctest.Wait()
				s.p.mu.Lock()
				sent := again
				s.p.mu.Unlock()
				if !sent {
					t.Fatal("the moment never came")
				}
				<-done
				if s.got(boxNote) != 1 {
					t.Fatalf("the agent has it %d times", s.got(boxNote))
				}
			})
		})
	}
}

// A dialog that stays ends all mail of the agent after ten minutes, whatever it
// waited for first, and each sender hears.
func TestHeldMail_ADialogThatStaysEndsAllMail(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		start := time.Now()
		add := func(text string, at time.Time, change func(*QueuedMessage)) {
			m := waitingFrom(newMessage(text, "owner", true), at)
			change(&m)
			s.p.mu.Lock()
			s.p.messageQueue = append(s.p.messageQueue, m)
			s.p.mu.Unlock()
		}
		up := func(open bool, after time.Duration) {
			s.p.mu.Lock()
			s.p.dialogOpen = open
			s.p.mu.Unlock()
			s.p.noteDialogWait(nil, start.Add(after))
		}
		ends := func(after time.Duration) int { return s.p.resolveHeldMail(start.Add(after)) }
		add("held while it started", start.Add(-time.Hour), func(*QueuedMessage) {})
		add("behind a text", start.Add(-time.Hour), func(m *QueuedMessage) { m.behindBox = true })
		add("after the turn", start.Add(-time.Hour), func(m *QueuedMessage) { m.HeldForAgent, m.After = true, true })
		up(true, 0)
		up(false, 5*time.Minute) // it closed: the next one counts anew
		up(true, 6*time.Minute)
		add("came later", start.Add(8*time.Minute), func(*QueuedMessage) {})
		if n := ends(16*time.Minute - time.Second); n != 0 {
			t.Fatalf("%d ended early", n)
		}
		up(true, 16*time.Minute)
		if n := ends(16 * time.Minute); n != 3 {
			t.Fatalf("%d ended after ten minutes of this dialog, want 3", n)
		}
		if got := s.told(); len(got) != 3 {
			t.Fatalf("told %+v", got)
		}
		if n := ends(18 * time.Minute); n != 1 {
			t.Fatalf("the later one: %d ended, want 1", n)
		}
		// Do-not-disturb holds the mail, not the dialog.
		add("in do-not-disturb", start, func(m *QueuedMessage) { m.DND = true })
		s.p.mu.Lock()
		s.p.dnd = true
		s.p.mu.Unlock()
		up(true, 19*time.Minute)
		if n := ends(time.Hour); n != 0 || !s.p.dialogSince.IsZero() {
			t.Fatalf("%d ended in do-not-disturb", n)
		}
	})
}
