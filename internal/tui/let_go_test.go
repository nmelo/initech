package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// letGoLoops are the three that type a waiting message.
var letGoLoops = map[string]func(s *boxSeat, m QueuedMessage){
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
}

// atLetGo types a message of eng1 with deliver and runs then at the moment it
// is let go, beside the write of the held file, which takes three seconds.
func (s *boxSeat) atLetGo(t *testing.T, deliver func(*boxSeat, QueuedMessage), then func()) {
	t.Helper()
	m := newMessage(boxNote, "eng1", true)
	s.p.beginSend(m)
	s.p.endSend(m, SendVerdict{Outcome: DeliveryHeld, Receipt: m.Receipt})
	inHand, sent, done := false, false, make(chan struct{})
	s.p.mu.Lock()
	s.p.heldHook = func(p *Pane) {
		p.mu.Lock()
		has := p.heldTyping != nil || p.redelivering != nil || len(p.heldInHand) > 0
		now := inHand && !has && !sent && len(p.messageQueue) == 0
		inHand, sent = has, sent || now
		p.mu.Unlock()
		if now {
			go func() {
				defer close(done)
				then()
			}()
			time.Sleep(3 * time.Second)
		}
	}
	s.p.mu.Unlock()
	deliver(s, waitingFrom(m, time.Now()))
	synctest.Wait()
	s.p.mu.Lock()
	came := sent
	s.p.mu.Unlock()
	if !came {
		t.Fatal("the moment never came")
	}
	<-done
}

// A message is known to be in before the one who typed it lets it go. The held
// file is written at that moment, and on a loaded Mac that takes a while: the
// same words sent again then were typed a second time.
func TestLetGo_TheSameWordsAtThatMomentAreNotTyped(t *testing.T) {
	for name, deliver := range letGoLoops {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.atLetGo(t, deliver, func() { s.resend(boxNote, "eng1", true, false) })
				if s.got(boxNote) != 1 {
					t.Fatalf("the agent has it %d times", s.got(boxNote))
				}
			})
		})
	}
}

// The same words of another sender are a message of their own while the first
// one is in hand, also when a dialog opens just then: each goes in once.
func TestLetGo_AnotherSendersSameWordsAreHisOwn(t *testing.T) {
	for _, dialog := range []bool{false, true} {
		for _, state := range []string{"a drain", "do-not-disturb"} {
			t.Run(fmt.Sprintf("%s, dialog %t", state, dialog), func(t *testing.T) {
				eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
					first := waitingFrom(newMessage(boxNote, "eng1", true), time.Now())
					s.p.beginRedelivery(first) // typed and in; its end is being written
					set := func(on bool) {
						s.p.mu.Lock()
						s.p.dialogOpen, s.p.dnd = on && dialog, on && state != "a drain"
						s.p.mu.Unlock()
					}
					set(true)
					v := s.p.SendTextVerdictFrom(boxNote, true, sendOrigin{From: "eng2"})
					if !s.p.redeliveryKept() {
						t.Fatalf("the first one was handed back to the queue: %+v", v)
					}
					if v.Receipt == first.Receipt || strings.Contains(v.Reason, first.Receipt) {
						t.Fatalf("answered with the other's receipt: %+v", v)
					}
					s.p.endRedelivery()
					set(false)
					s.p.drainModalQueue()
					s.ticks(20 * time.Second)
					if s.got(boxNote) != 1 || s.p.QueueLen() != 0 {
						t.Fatalf("eng2's own is in %d times, %d waiting", s.got(boxNote), s.p.QueueLen())
					}
				})
			})
		}
	}
	for name, deliver := range letGoLoops {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.atLetGo(t, deliver, func() { s.resend(boxNote, "eng2", true, false) })
				s.ticks(20 * time.Second)
				if s.got(boxNote) != 2 {
					t.Fatalf("two senders, the agent has it %d times", s.got(boxNote))
				}
			})
		})
	}
}

// The same through the tick that runs once a second, at a captured question.
func TestHeldMail_TheTickEndsMailAtADialogThatStays(t *testing.T) {
	screens := realQuestions(t)
	screens["claude"] = strings.Split(realPermissionDialog, "\n")
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.f.paint(strings.Join(screens[s.family], "\n"))
		s.p.writes.Add(1)
		// The second waits for a free box: at a question its five minutes do not run.
		free := waitingFrom(newMessage("for a free box", "eng2", true), time.Now())
		free.HeldForAgent = true
		s.p.requeueFront(free)
		s.p.requeueFront(waitingFrom(newMessage("held while it started", "owner", true), time.Now()))
		app := newTestTUI(s.p)
		tick := func(d time.Duration) {
			for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(time.Second) {
				app.modalMaintenance(time.Now())
			}
		}
		tick(heldMessageDeadline - time.Second)
		if n := s.p.QueueLen(); n != 2 {
			t.Fatalf("%d waiting before the ten minutes, want 2", n)
		}
		tick(5 * time.Second)
		if n, told := s.p.QueueLen(), s.told(); n != 0 || len(told) != 2 || len(s.turns) != 0 {
			t.Fatalf("after ten minutes: %d waiting, told %+v, typed %q", n, told, s.turns)
		}
	})
}

// quotedQuestion has the words of a question and stands in an agent's answer.
var quotedQuestion = []string{"The tool asked:", "Would you like to run the following command?", "1. Yes, proceed", "2. No, and tell it what to do", "Press enter to confirm or esc to cancel", ""}

// realQuestions are captured ones, by engine.
func realQuestions(t *testing.T) map[string][]string {
	return map[string][]string{
		"codex": l67zCodexShapes(t)[0].rows, "agy": l67zAgyShapes(t)[0].rows,
		"grok": strings.Split(agentCapture(t, "local-grok-w100h24-approve"), "\n"),
	}
}

// Nor do the same words let him pass the mail that already waits behind the box.
func TestLetGo_AnotherSendersSameWordsWaitTheirTurn(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		if s.family != "claude" {
			return // holdBehindBox is Claude's
		}
		earlier := waitingFrom(newMessage("an earlier one", "eng3", true), time.Now())
		earlier.behindBox = true
		s.p.requeueFront(earlier)
		s.p.beginRedelivery(waitingFrom(newMessage(boxNote, "eng1", true), time.Now()))
		v := s.p.SendTextVerdictFrom(boxNote, true, sendOrigin{From: "eng2"})
		if s.got(boxNote) != 0 || s.p.QueueLen() != 2 {
			t.Fatalf("%+v: typed %d times, %d waiting", v, s.got(boxNote), s.p.QueueLen())
		}
	})
}

// A question an agent quotes while it works is no dialog: its mail waits for the
// turn. The real one ends the mail after ten minutes.
func TestHeldMail_AQuotedQuestionStartsNoClock(t *testing.T) {
	real := realQuestions(t)
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		if s.family == "claude" {
			return // it has no reader; TestHeldMail_ADialogThatStaysEndsAllMail
		}
		start := time.Now()
		s.working = true
		quoted := append(slices.Clone(quotedQuestion), strings.Split(s.screen(), "\n")...)
		if f := s.p.agentFrameFrom(quoted); !screenShowsModal(quoted) || !f.busy || f.dialog {
			t.Fatalf("the screen is no working agent with a quoted question: %+v", f)
		}
		m := waitingFrom(newMessage("after the turn", "owner", true), start)
		m.HeldForAgent, m.After = true, true
		s.p.requeueFront(m)
		after := func(rows []string, from, to time.Duration) (ended int) {
			for at := from; at <= to; at += time.Minute {
				s.p.noteBoxWait(rows, start.Add(at))
				s.p.noteDialogWait(rows, start.Add(at))
				ended += s.p.resolveHeldMail(start.Add(at))
			}
			return ended
		}
		if n := after(quoted, 0, time.Hour); n != 0 {
			t.Fatal("a quoted question ended the mail")
		}
		if n := after(real[s.family], 61*time.Minute, 70*time.Minute); n != 0 {
			t.Fatal("the real one ended it early")
		}
		if n := after(real[s.family], 71*time.Minute, 71*time.Minute); n != 1 {
			t.Fatalf("ten minutes of the real one: %d ended", n)
		}
	})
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

// A queue behind a text that still stands in the box is left alone. Taken out
// and put back, a message would read as being typed in the held file, and its
// sender would hear after a crash that it may have arrived.
func TestHeldMail_ADrainBehindAStandingTextTakesNothingInHand(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		if s.family != "claude" {
			return // the others' queue has its own loop (drainAgentQueue)
		}
		s.set(func() { s.ignores = 99 })
		s.send(boxNote)
		if !s.p.boxWaits.Load() {
			t.Fatal("no text stands in the box")
		}
		s.p.requeueFront(waitingFrom(newMessage("the next one", "eng2", true), time.Now()))
		taken := false
		s.p.mu.Lock()
		s.p.heldHook = func(p *Pane) {
			p.mu.Lock()
			taken = taken || p.redelivering != nil
			p.mu.Unlock()
		}
		s.p.mu.Unlock()
		s.p.drainModalQueue()
		s.p.mu.Lock()
		defer s.p.mu.Unlock()
		if taken || len(s.p.messageQueue) != 1 {
			t.Fatalf("taken in hand: %v, %d waiting", taken, len(s.p.messageQueue))
		}
	})
}
