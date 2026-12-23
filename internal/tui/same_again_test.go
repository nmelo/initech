package tui

import (
	"strings"
	"testing"
	"time"
)

// resend is one more send by a sender whose process was checked, or not.
func (s *boxSeat) resend(text, from string, checked, urgent bool) SendVerdict {
	return s.p.SendTextVerdictFrom(text, true, sendOrigin{From: from, Urgent: urgent, Verify: &senderCheck{func() bool { return checked }}})
}

func (s *boxSeat) sent() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.turns, "|")
}

// The same words again while the first stands in the box are the first.
func TestSameAgain_JoinsATextInTheBox(t *testing.T) {
	for _, checked := range []bool{true, false} {
		eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
			s.late = 3 * time.Second
			first := s.resend(boxNote, "eng1", checked, false)
			again := s.resend(boxNote, "eng1", checked, false)
			_, a := SplitReceipt(first.Reason)
			_, b := SplitReceipt(again.Reason)
			if again.Outcome != DeliveryHeld || a == "" || a != b {
				t.Errorf("first %+v, again %+v: want one receipt", first, again)
			}
			s.ticks(time.Minute)
			if s.got(boxNote) != 1 {
				t.Fatalf("the agent has it %d times", s.got(boxNote))
			}
		})
	}
}

func TestSameAgain_JoinsHeldMail(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.box = "a person's words" })
		first := s.resend(boxNote, "eng1", false, false)
		again := s.resend(boxNote, "eng1", false, false)
		_, a := SplitReceipt(first.Reason)
		_, b := SplitReceipt(again.Reason)
		if again.Outcome != DeliveryHeld || a == "" || a != b || s.p.QueueLen() != 1 {
			t.Fatalf("first %+v, again %+v, %d waiting", first, again, s.p.QueueLen())
		}
		// Urgent takes the waiting one's place; there is still one copy.
		s.resend(boxNote, "eng1", true, true)
		if s.p.QueueLen() != 1 {
			t.Fatalf("%d copies after an urgent resend", s.p.QueueLen())
		}
	})
}

// Only the sender's newest message is joined, and only his own.
func TestSameAgain_OtherMessagesStaySeparate(t *testing.T) {
	const b = "Then feed the hens"
	for name, tc := range map[string]struct {
		send func(s *boxSeat)
		want string
	}{
		"A, B, A": {func(s *boxSeat) {
			for _, text := range []string{boxNote, b, boxNote} {
				s.resend(text, "eng1", true, false)
			}
		}, boxNote + "|" + b + "|" + boxNote},
		"two senders, one text": {func(s *boxSeat) {
			s.resend(boxNote, "eng1", true, false)
			s.resend(boxNote, "eng2", true, false)
		}, boxNote + "|" + boxNote},
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.late = 3 * time.Second
				tc.send(s)
				s.set(func() { s.late = 0 })
				s.ticks(2 * time.Minute)
				if got := s.sent(); got != tc.want {
					t.Fatalf("the agent got %q", got)
				}
			})
		})
	}
}

// Answered "delivered", the sender knows. The same words again are meant.
func TestSameAgain_AfterDeliveredIsANewMessage(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.resend(boxNote, "eng1", true, false)
		s.resend(boxNote, "eng1", true, false)
		if s.got(boxNote) != 2 {
			t.Fatalf("the agent has it %d times", s.got(boxNote))
		}
	})
}

// It went in after "held", and nobody told the sender: the app never is.
func TestSameAgain_AlreadySubmittedIsSaidOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		from    string
		checked bool
		said    bool
	}{
		"the app":                   {operatorSender, true, true},
		"an agent, told by a line":  {"eng1", true, false},
		"a sender nobody can check": {operatorSender, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.late = 3 * time.Second
				s.resend(boxNote, tc.from, tc.checked, false)
				s.ticks(20 * time.Second)
				s.set(func() { s.late = 0 })
				v := s.resend(boxNote, tc.from, tc.checked, false)
				if said := strings.Contains(v.Reason, "already submitted at "); said != tc.said || (s.got(boxNote) == 1) != tc.said {
					t.Fatalf("answer %+v, the agent has it %d times", v, s.got(boxNote))
				}
				if tc.said {
					s.resend(boxNote, tc.from, tc.checked, false)
					if s.got(boxNote) != 2 {
						t.Fatalf("sent once more on purpose, the agent has it %d times", s.got(boxNote))
					}
				}
			})
		})
	}
}

// It may have arrived: refused once, with words to look; then it is meant.
func TestSameAgain_AfterUnknownIsRefusedOnce(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late = 3 * time.Second
		s.resend(boxNote, "eng1", true, false)
		s.p.noteOperatorKey() // a person typed after it
		s.ticks(5 * time.Second)
		s.set(func() { s.late, s.box = 0, "" })
		if v := s.resend(boxNote, "eng1", true, false); v.Outcome != DeliveryUnconfirmed || !strings.Contains(v.Reason, "peek") || s.got(boxNote) != 0 {
			t.Fatalf("answer %+v, the agent has it %d times", v, s.got(boxNote))
		}
		s.resend(boxNote, "eng1", true, false)
		if s.got(boxNote) != 1 {
			t.Fatalf("the second resend: the agent has it %d times", s.got(boxNote))
		}
	})
}

// Left in the box, the same words again are the sender's own Enter.
func TestSameAgain_LeftInTheBoxItIsTheSendersEnter(t *testing.T) {
	for _, checked := range []bool{true, false} {
		eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
			s.ignores = 3
			s.resend(boxNote, "eng1", checked, false)
			s.ticks(time.Minute)
			v := s.resend(boxNote, "eng1", checked, false)
			s.ticks(time.Minute)
			enters, got := s.f.enters.Load(), s.got(boxNote)
			if checked && (v.Outcome != DeliveryHeld || enters != 4 || got != 1) {
				t.Fatalf("answer %+v, %d Enters, the agent has it %d times", v, enters, got)
			}
			if !checked && (v.Outcome != DeliveryNotDelivered || enters != 3 || got != 0) {
				t.Fatalf("unchecked: answer %+v, %d Enters, the agent has it %d times", v, enters, got)
			}
		})
	}
}

// A person's words behind ours: the resend presses nothing.
func TestSameAgain_NoEnterOnAChangedBox(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 3
		s.resend(boxNote, "eng1", true, false)
		s.ticks(time.Minute)
		s.set(func() { s.box += " and mine" })
		s.resend(boxNote, "eng1", true, false)
		s.ticks(time.Minute)
		if n := s.f.enters.Load(); n != 3 {
			t.Fatalf("%d Enters", n)
		}
	})
}

// Waiting mail: another sender's same words, and an older message of one's
// own, are messages of their own.
func TestSameAgain_WaitingMailOfOthersIsNotJoined(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.box = "a person's words" })
		s.resend(boxNote, "eng1", true, false)
		s.resend(boxNote, "eng2", true, false)
		if n := s.p.QueueLen(); n != 2 {
			t.Fatalf("%d waiting after two senders, want 2", n)
		}
		// eng1 sent something else since, which is no longer waiting.
		s.p.noteSent("Then feed the hens", "eng1", SendVerdict{Outcome: DeliverySteered})
		s.resend(boxNote, "eng1", true, false)
		if n := s.p.QueueLen(); n != 3 {
			t.Fatalf("%d waiting after eng1's A, B, A, want 3", n)
		}
	})
}

// Left behind a dialog with no Enter at all, the sender's own is the only one.
func TestSameAgain_NoAutomaticEnterFollowsTheSenders(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.late, s.ignores = 1500*time.Millisecond, 99
		s.resend(boxNote, "eng1", true, false)
		time.Sleep(time.Second)
		s.p.tendBoxText()
		s.set(func() { s.over = goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick) })
		s.ticks(11 * time.Minute)
		s.set(func() { s.over = nil })
		s.resend(boxNote, "eng1", true, false)
		s.ticks(2 * time.Minute)
		if n := s.f.enters.Load(); n != 1 {
			t.Fatalf("%d Enters, want the sender's alone", n)
		}
	})
}
