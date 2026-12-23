package tui

import (
	"strings"
	"testing"
	"time"
)

// swapped is the seat after its pane was replaced, as a wake does it: the new
// pane is another object, with the mail that waited.
func (s *boxSeat) swapped(t *testing.T) *boxSeat {
	t.Helper()
	n := newBoxSeat(t, s.family)
	n.p.receipts = s.p.book()
	app := &TUI{panes: []PaneView{s.p}}
	s.p.sendMu.Lock()
	s.p.endClosedBoxText() // what every close of a pane does
	s.p.sendMu.Unlock()
	app.replacePane(0, n.p)
	giveQueueToRestartedPane(n.p, s.p.DrainQueue())
	return n
}

// Mail that woke an agent stands late in the new pane's box. Its sender sends
// the same words again.
func TestSwap_AResendFindsMailThatWokeTheAgent(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.box = "a person's words" })
		first := s.resend(boxNote, "eng1", true, false)
		n := s.swapped(t)
		if again := n.resend(boxNote, "eng1", true, false); receiptOf(again.Reason) != receiptOf(first.Reason) || n.p.QueueLen() != 1 {
			t.Fatalf("while it waits: %+v, %d waiting", again, n.p.QueueLen())
		}
		n.set(func() { n.late = 5 * time.Second })
		n.p.drainAgentQueue()
		again := n.resend(boxNote, "eng1", true, false)
		if receiptOf(again.Reason) != receiptOf(first.Reason) {
			t.Errorf("in the box: first %q, again %q", first.Reason, again.Reason)
		}
		n.ticks(time.Minute)
		if n.got(boxNote) != 1 {
			t.Fatalf("the agent has it %d times", n.got(boxNote))
		}
	})
}

// What went in before the wake is remembered after it, and so is what may have
// arrived.
func TestSwap_AnEndIsRememberedAcrossAWake(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.unheard(boxNote, "eng1", true, false)
		n := s.swapped(t)
		if v := n.resend(boxNote, "eng1", true, false); !strings.Contains(v.Reason, "already submitted") || n.got(boxNote) != 0 {
			t.Fatalf("it went in: %+v", v)
		}
	})
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 99
		s.unheard(boxNote, "eng1", true, false) // an Enter is out when the pane ends
		n := s.swapped(t)
		if v := n.resend(boxNote, "eng1", true, false); v.Outcome != DeliveryUnconfirmed || n.got(boxNote) != 0 {
			t.Fatalf("it may have arrived: %+v", v)
		}
		n.resend(boxNote, "eng1", true, false)
		if n.got(boxNote) != 1 {
			t.Fatal("refused more than once")
		}
	})
}

// A new conversation knows nothing of what went into the old one. What waits
// or stands in the box stays, and so does what may have arrived.
func TestSwap_ANewConversationForgetsWhatWentIn(t *testing.T) {
	for name, renew := range map[string]func(t *testing.T, s *boxSeat) *boxSeat{
		"a restart": func(t *testing.T, s *boxSeat) *boxSeat {
			n := s.swapped(t)
			n.p.forgetWentIn()
			return n
		},
		"a clear": func(_ *testing.T, s *boxSeat) *boxSeat {
			if s.family == "grok" {
				s.p.forgetWentIn() // Grok refuses a pasted slash
				return s
			}
			s.resend("/clear", "super", true, false)
			s.ticks(5 * time.Second)
			s.set(func() { s.turns = nil }) // the screen of a new conversation
			return s
		},
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.unheard(boxNote, "eng1", true, false)
				n := renew(t, s)
				before := n.got(boxNote)
				if v := n.resend(boxNote, "eng1", true, false); v.Outcome != DeliveryDelivered || n.got(boxNote) != before+1 {
					t.Fatalf("the task for the new conversation: %+v", v)
				}
			})
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.set(func() { s.box = "a person's words" })
				first := s.resend(boxNote, "eng1", true, false)
				s.p.forgetWentIn()
				if again := s.resend(boxNote, "eng1", true, false); receiptOf(again.Reason) != receiptOf(first.Reason) {
					t.Fatalf("what waits was forgotten: %+v", again)
				}
			})
		})
	}
}

// Two panes, one memory, one lock: the old pane's last send and the new one's
// first are of the same agent.
func TestSwap_TheOldPanesRunningSendIsStillJoined(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		m := newMessage(boxNote, "eng1", true)
		s.p.beginSend(m)
		n := s.swapped(t)
		if v := n.resend(boxNote, "eng1", true, false); receiptOf(v.Reason) != m.Receipt {
			t.Fatalf("answer %+v", v)
		}
	})
}

func TestSwap_WhichWakesBeginANewConversation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		claude   bool
		command  []string
		codexNew bool
		want     bool
	}{
		{"Claude continues", true, []string{"claude", "--continue"}, false, false},
		{"Claude, short flag", true, []string{"claude", "-c"}, false, false},
		{"Claude resumes a session", true, []string{"claude", "--resume", "x"}, false, false},
		{"Claude starts anew", true, []string{"claude", "--model", "m"}, false, true},
		{"Claude, command not known", true, nil, false, false},
		{"Codex found its conversation", false, []string{"codex"}, false, false},
		{"Codex found none", false, []string{"codex"}, true, true},
		{"it cannot be told", false, []string{"grok"}, false, false},
	} {
		if got := wakesAnew(tc.claude, tc.command, tc.codexNew); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A send on its way when the conversation is cleared is one for the new one.
func TestSwap_AClearForgetsNoSendOnItsWay(t *testing.T) {
	p := &Pane{name: "eng2", receipts: newReceiptBook()}
	m := newMessage(boxNote, "eng1", true)
	p.beginSend(m)
	p.forgetWentIn()
	if v, joined := p.beginSend(newMessage(boxNote, "eng1", true)); !joined || v.Receipt != m.Receipt {
		t.Fatalf("joined %v, answer %+v", joined, v)
	}
}
