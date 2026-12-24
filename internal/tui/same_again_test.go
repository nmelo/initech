package tui

import (
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// resend is one more send by a sender whose process was checked, or not.
func (s *boxSeat) resend(text, from string, checked, urgent bool) SendVerdict {
	v := s.unheard(text, from, checked, urgent)
	s.p.noteAnswered(from, text)
	return v
}

// unheard is a send whose answer never reached the sender.
func (s *boxSeat) unheard(text, from string, checked, urgent bool) SendVerdict {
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
	eachWaitingEngine(t, func(t *testing.T, s *boxSeat) {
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
		"an agent":                  {"eng1", true, true},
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
	eachWaitingEngine(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.box = "a person's words" })
		s.resend(boxNote, "eng1", true, false)
		s.resend(boxNote, "eng2", true, false)
		if n := s.p.QueueLen(); n != 2 {
			t.Fatalf("%d waiting after two senders, want 2", n)
		}
		// eng1 sent something else since, which is no longer waiting.
		m := newMessage("Then feed the hens", "eng1", true)
		s.p.beginSend(m)
		s.p.endSend(m, SendVerdict{Outcome: DeliverySteered})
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

// The entry stands before the send waits for anything. Without it the test
// below would not fail but hang: its second send waits for a real lock.
func TestSameAgain_IsEnteredBeforeItWaits(t *testing.T) {
	p := &Pane{name: "eng2"}
	m := newMessage(boxNote, "eng1", true)
	if _, joined := p.beginSend(m); joined {
		t.Fatal("the first joined something")
	}
	if v, joined := p.beginSend(newMessage(boxNote, "eng1", true)); !joined || v.Receipt != m.Receipt {
		t.Fatalf("the same words while it is on its way: joined %v, answer %+v", joined, v)
	}
	if _, joined := p.beginSend(newMessage(boxNote, "eng3", true)); joined {
		t.Fatal("another sender's words joined")
	}
	p.endSend(m, SendVerdict{Outcome: DeliveryNotDelivered})
	if _, joined := p.beginSend(newMessage(boxNote, "eng1", true)); joined {
		t.Fatal("joined one that had ended")
	}
}

// The first send still waits, for the operator to pause or for its own second
// in the box, when its sender gives up on it and sends the same words again.
func TestSameAgain_JoinsASendStillOnItsWay(t *testing.T) {
	for name, wait := range map[string]time.Duration{"the operator types": time.Second, "its own second in the box": 300 * time.Millisecond, "the same instant": 0} {
		for _, checked := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
					if wait == time.Second {
						withTypingHold(t, 4*time.Second, 30*time.Second)
						s.p.noteTyping()
					} else {
						s.late = 700 * time.Millisecond
					}
					answers := make(chan SendVerdict, 2)
					go func() { answers <- s.unheard(boxNote, "eng1", checked, false) }()
					if wait > 0 {
						time.Sleep(wait)
					}
					go func() { answers <- s.unheard(boxNote, "eng1", checked, false) }()
					a, b := <-answers, <-answers
					s.ticks(time.Minute)
					if s.got(boxNote) != 1 {
						t.Fatalf("the agent has it %d times; answers %+v, %+v", s.got(boxNote), a, b)
					}
					if a.Outcome != DeliveryHeld || !strings.Contains(a.Reason, "on its way") {
						t.Fatalf("the one that joined is answered %+v", a)
					}
					// It hears only of a failure; its receipt knows the end.
					_, id := SplitReceipt(a.Reason)
					if got := s.told(); len(got) != 0 || s.p.book().state("", id).State != ReceiptTyped {
						t.Fatalf("told %+v, receipt %+v", got, s.p.book().state("", id))
					}
				})
			})
		}
	}
}

// "Delivered", said into a closed connection, was told to nobody.
func TestSameAgain_AnAnswerThatNeverArrivedIsNotTold(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		if v := s.unheard(boxNote, "eng1", true, false); v.Outcome != DeliveryDelivered {
			t.Fatalf("first answer %+v", v)
		}
		v := s.resend(boxNote, "eng1", true, false)
		if !strings.Contains(v.Reason, "already submitted at ") || s.got(boxNote) != 1 {
			t.Fatalf("answer %+v, the agent has it %d times", v, s.got(boxNote))
		}
	})
}

// The same over the socket: only a written answer counts.
func TestSameAgain_TheSocketDecidesWhetherHeWasTold(t *testing.T) {
	for _, gone := range []bool{true, false} {
		sendBubble(t, func(t *testing.T) {
			s := newBoxSeat(t, "codex")
			app := &TUI{panes: []PaneView{s.p}, keystrokeIdentify: keyCaller("eng1")}
			req := IPCRequest{Action: "send", Target: s.p.name, Text: boxNote, Enter: true, From: "eng1"}
			here, there := net.Pipe()
			if gone {
				there.Close()
			} else {
				go io.Copy(io.Discard, there)
			}
			app.handleIPCSend(here, req)
			here.Close()
			i35wIPC(t, func(c net.Conn) { app.handleIPCSend(c, req) })
			if want := map[bool]int{true: 1, false: 2}[gone]; s.got(boxNote) != want {
				t.Errorf("sender gone %v: the agent has it %d times, want %d", gone, s.got(boxNote), want)
			}
		})
	}
}

// An urgent resend that is refused leaves the waiting copy where it was.
func TestSameAgain_ARefusedUrgentResendLosesNothing(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.set(func() { s.box = "a person's words" })
		first := s.resend(boxNote, "eng1", true, false)
		s.resend("Then feed the hens", "eng2", true, false)
		s.set(func() { s.working = true })
		if v := s.resend(boxNote, "eng1", true, true); v.Outcome != DeliveryNotDelivered {
			t.Fatalf("the urgent one is answered %+v; this test needs a refusal", v)
		}
		s.set(func() { s.box, s.working = "", false })
		s.p.drainAgentQueue()
		s.ticks(time.Minute)
		_, id := SplitReceipt(first.Reason)
		if got := s.sent(); got != boxNote+"|Then feed the hens" || s.p.book().state("", id).State != ReceiptTyped {
			t.Fatalf("the agent got %q, receipt %+v", got, s.p.book().state("", id))
		}
	})
}

// Left behind a long dialog with no Enter, then sent by his own key: the
// receipt says so, and the same words again are not typed.
func TestSameAgain_AfterHisOwnKeyTheReceiptIsSubmitted(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.late = 1500 * time.Millisecond
		v := s.resend(boxNote, operatorSender, true, false)
		time.Sleep(time.Second)
		s.p.tendBoxText()
		s.set(func() { s.over = goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick) })
		s.ticks(11 * time.Minute)
		s.set(func() { s.over, s.late = nil, 0 })
		app := &TUI{panes: []PaneView{s.p}, keystrokeIdentify: keyCaller("owner")}
		keyCall(t, app, IPCRequest{Target: s.p.name, Keys: []string{"enter"}})
		s.ticks(10 * time.Second)
		if state, _ := s.end(v); state != ReceiptTyped {
			t.Errorf("receipt %s", state)
		}
		if again := s.resend(boxNote, operatorSender, true, false); !strings.Contains(again.Reason, "already submitted") || s.got(boxNote) != 1 {
			t.Fatalf("answer %+v, the agent has it %d times", again, s.got(boxNote))
		}
	})
}

// Claude refuses a short text that it cannot prove, with the answer. Nobody
// was given a receipt before, so the answer names none, and nothing waits.
func TestSend_ARefusalWithTheAnswerNamesNoReceipt(t *testing.T) {
	for _, from := range []string{"", "eng1"} {
		sendBubble(t, func(t *testing.T) {
			p, f, _ := delayedComposer(t, "abcdefghijk")
			v := p.SendTextVerdictFrom(f.body, true, sendOrigin{From: from})
			if v.Outcome != DeliveryNotDelivered || v.Receipt != "" {
				t.Errorf("from %q: answer %+v", from, v)
			}
		})
	}
}

// The second send took its look just before the first was entered, and stands
// at the send lock while the first is typed, ends and is answered. It was sent
// before anybody could know that, so it is no new message.
func TestSameAgain_SentBeforeTheAnswerItIsTheSameMessage(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		second := newMessage(boxNote, "eng1", true)
		time.Sleep(time.Second)
		if v := s.resend(boxNote, "eng1", true, false); v.Outcome != DeliveryDelivered {
			t.Fatalf("the first is answered %+v", v)
		}
		v, joined := s.p.joinTyped(second.Text, sendOrigin{From: "eng1", Msg: second, Verify: &senderCheck{func() bool { return true }}})
		if !joined || !strings.Contains(v.Reason, "already submitted") {
			t.Fatalf("the second: joined %v, answer %+v", joined, v)
		}
		// One sent after the answer is meant.
		s.resend(boxNote, "eng1", true, false)
		if s.got(boxNote) != 2 {
			t.Fatalf("the agent has it %d times", s.got(boxNote))
		}
	})
}

// The first holds the send lock for its whole look at the box. The second does
// not wait it out.
func TestSameAgain_IsAnsweredWhileTheFirstHoldsTheLock(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.p.sendMu.Lock()
		s.p.beginSend(newMessage(boxNote, "eng1", true))
		answer := make(chan SendVerdict, 1)
		go func() {
			v, _ := s.p.joinTyped(boxNote, sendOrigin{From: "eng1", Msg: newMessage(boxNote, "eng1", true)})
			answer <- v
		}()
		time.Sleep(time.Second)
		select {
		case v := <-answer:
			if !strings.Contains(v.Reason, "on its way") {
				t.Errorf("answer %+v", v)
			}
		default:
			t.Error("still waits for the lock")
		}
		s.p.sendMu.Unlock()
	})
}

// Out of doubt he sends it again within minutes. An hour later the same words
// are a new order.
func TestSameAgain_AlreadySubmittedHoldsForTenMinutes(t *testing.T) {
	for wait, joins := range map[time.Duration]bool{alreadyInFor - 30*time.Second: true, alreadyInFor + 30*time.Second: false} {
		t.Run(wait.String(), func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.late = 3 * time.Second
				s.resend(boxNote, "eng1", true, false)
				s.ticks(20 * time.Second)
				s.set(func() { s.late = 0 })
				time.Sleep(wait)
				v := s.resend(boxNote, "eng1", true, false)
				if strings.Contains(v.Reason, "already submitted at ") != joins || (s.got(boxNote) == 1) != joins {
					t.Fatalf("answer %+v, the agent has it %d times", v, s.got(boxNote))
				}
			})
		})
	}
}

// The sender's own Enter on a text that was left follows the rule every send
// and key follows in do-not-disturb, and a break of it is logged.
func TestSameAgain_LeftInTheBoxDoNotDisturbDecides(t *testing.T) {
	for name, tc := range map[string]struct {
		from   string
		urgent bool
		enters bool
		words  string
		broke  bool
	}{
		"an agent":           {"eng1", false, false, "is in do-not-disturb; send it again when that ends", false},
		"an agent, urgent":   {"eng1", true, false, dndOnlySuperReason, false},
		"super":              {superPaneName, false, false, "is in do-not-disturb; send it again when that ends", false},
		"super, urgent":      {superPaneName, true, true, "Enter is pressed on it now", true},
		"the operator (app)": {operatorSender, false, true, "Enter is pressed on it now", false},
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.ignores = 3
				s.resend(boxNote, tc.from, true, false)
				s.ticks(time.Minute)
				for len(s.events) > 0 {
					<-s.events
				}
				s.p.mu.Lock()
				s.p.dnd, s.p.dndSince = true, time.Now()
				s.p.mu.Unlock()
				v := s.resend(boxNote, tc.from, true, tc.urgent)
				synctest.Wait() // the agent has read the key
				want := int32(3)
				if tc.enters {
					want = 4
				}
				if n := s.f.enters.Load(); n != want || !strings.Contains(v.Reason, tc.words) {
					t.Fatalf("%d Enters, want %d; answer %+v", n, want, v)
				}
				broke := false
				for len(s.events) > 0 {
					ev := <-s.events
					broke = broke || strings.Contains(ev.Detail, "broke do-not-disturb")
				}
				if broke != tc.broke {
					t.Fatalf("the break is in the event log: %v, want %v", broke, tc.broke)
				}
			})
		})
	}
}

// Left in the box, then another message of his, then the first words again:
// still his Enter on the one that stands there, never a second copy.
func TestSameAgain_LeftInTheBoxAndAnotherSinceIsStillHisEnter(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 3
		s.resend(boxNote, "eng1", true, false)
		s.ticks(time.Minute)
		s.resend("Then feed the hens", "eng1", true, false)
		s.resend(boxNote, "eng1", true, false)
		s.ticks(2 * time.Minute)
		if s.got(boxNote) != 1 || s.got("Then feed the hens") != 1 {
			t.Fatalf("the agent got %q", s.sent())
		}
	})
}

// A third time, before the box has emptied: it is still the one text.
func TestSameAgain_AskedForTwiceItIsTypedOnce(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 3
		s.resend(boxNote, "eng1", true, false)
		s.ticks(time.Minute)
		s.resend("Then feed the hens", "eng1", true, false)
		s.ticks(20 * time.Second)
		s.set(func() { s.ignores = int(s.f.enters.Load()) + 1 })
		s.resend(boxNote, "eng1", true, false)
		v := s.resend(boxNote, "eng1", true, false)
		if all, _, _ := s.f.stream(); strings.Count(all, boxNote) != 1 || v.Outcome != DeliveryHeld {
			t.Fatalf("typed %d times, the last answer %+v", strings.Count(all, boxNote), v)
		}
		s.p.mu.Lock()
		second := slices.ContainsFunc(s.p.messageQueue, func(m QueuedMessage) bool { return m.Text == boxNote })
		s.p.mu.Unlock()
		if second {
			t.Fatal("a second copy waits: it would go in once the box is empty")
		}
		s.set(func() { s.turns, s.box = append(s.turns, boxNote), "" }) // the agent acts on the Enter after all
		s.ticks(20 * time.Second)
		if s.got(boxNote) != 1 {
			t.Fatalf("the agent has it %d times", s.got(boxNote))
		}
	})
}
