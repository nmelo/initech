package tui

import (
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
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
	eachWaitingEngine(t, func(t *testing.T, s *boxSeat) {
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
	eachWaitingEngine(t, func(t *testing.T, s *boxSeat) {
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

// Both panes share the memory after a wake. Only the one the agent has now writes
// what went in to the held file, so it stands there once.
func TestSwap_OnlyTheNewPaneWritesWhatWentIn(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.unheard(boxNote, "eng1", true, false)
		if e := s.p.heldSnapshot(); len(e) != 1 || e[0].WentIn == nil {
			t.Fatalf("before the wake: %+v", e)
		}
		n := s.swapped(t)
		if e := n.p.heldSnapshot(); len(e) != 1 || e[0].WentIn == nil || e[0].Text != boxNote {
			t.Errorf("the new pane: %+v", e)
		}
		if e := s.p.heldSnapshot(); len(e) != 0 {
			t.Errorf("the replaced pane still writes %+v", e)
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
			eachWaitingEngine(t, func(t *testing.T, s *boxSeat) {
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
		command  []string
		codexNew bool
		want     bool
	}{
		{"Claude continues", []string{"claude", "--continue"}, false, false},
		{"Claude, short flag", []string{"claude", "-c"}, false, false},
		{"Claude, short flags in one word", []string{"/opt/bin/claude", "-cp"}, false, false},
		{"Claude resumes a session", []string{"claude", "--resume", "x"}, false, false},
		{"Claude resumes, in one word", []string{"claude", "--resume=x"}, false, false},
		{"Claude starts anew", []string{"claude", "--model", "m"}, false, true},
		{"a wrapper may add the flag", []string{"sh", "-l", "start-claude"}, false, false},
		{"no command", nil, false, false},
		{"Codex found its conversation", []string{"codex"}, false, false},
		{"Codex found none", []string{"codex"}, true, true},
		{"it cannot be told", []string{"grok"}, false, false},
	} {
		if got := wakesAnew(tc.command, tc.codexNew); got != tc.want {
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

// wentInBefore enters a message of eng1's that went in, and one of eng3's that
// may have arrived, and says after a swap which of the two p still knows.
func wentInBefore(p *Pane) (known func(*Pane) (wentIn, unknown bool)) {
	in, may := newMessage(boxNote, "eng1", true), newMessage(boxNote, "eng3", true)
	p.beginSend(in)
	p.endSend(in, SendVerdict{Outcome: DeliveryDelivered})
	p.beginSend(may)
	p.endSend(may, SendVerdict{Outcome: DeliveryUnconfirmed})
	return func(np *Pane) (bool, bool) {
		mail := np.mailbox()
		mail.mu.Lock()
		defer mail.mu.Unlock()
		return mail.by["eng1"] == in, mail.by["eng3"] == may
	}
}

// The real restart, by command and by key, and the real start.
func TestSwap_TheRealRestartAndStartForgetWhatWentIn(t *testing.T) {
	for name, renew := range map[string]func(t *testing.T, tui *TUI) IPCResponse{
		"restart": f6kgIPCRestart,
		"start": func(t *testing.T, tui *TUI) IPCResponse {
			tui.panes[0].(*Pane).Close()
			return i35wIPC(t, func(c net.Conn) { tui.handleIPCStart(c, IPCRequest{Target: "eng2"}) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			old := f6kgCatPane(t)
			known := wentInBefore(old)
			tui := f6kgTUI(old)
			if resp := renew(t, tui); !resp.OK {
				t.Fatalf("%+v", resp)
			}
			if in, may := known(f6kgNew(t, tui, old)); in || !may {
				t.Fatalf("knows what went in: %v (want no), what may have arrived: %v (want yes)", in, may)
			}
		})
	}
}

// A restart whose new pane cannot start leaves the old one its memory.
func TestSwap_AFailedRestartKeepsTheMemory(t *testing.T) {
	old := f6kgCatPane(t)
	known := wentInBefore(old)
	tui := f6kgTUI(old)
	tui.paneConfigBuilder = func(string) (PaneConfig, error) {
		return PaneConfig{Name: "eng2", Command: []string{"/bin/cat"}, Dir: filepath.Join(t.TempDir(), "gone")}, nil
	}
	if resp := f6kgIPCRestart(t, tui); resp.OK {
		t.Fatal("this test needs a restart that fails")
	}
	if in, may := known(old); !in || !may {
		t.Fatalf("knows what went in: %v, what may have arrived: %v, want both", in, may)
	}
}

// The real wake: one that may continue its conversation remembers, a claude
// that starts anew and a Codex that found none do not.
func TestSwap_TheRealWakeForgetsOnlyForANewConversation(t *testing.T) {
	for _, tc := range []struct {
		name, agent string
		command     []string
		remembers   bool
	}{
		{"claude continues", "claude-code", []string{"claude", "--continue"}, true},
		{"claude anew", "claude-code", []string{"claude"}, false},
		{"a wrapper", "claude-code", []string{"sh"}, true},
		{"Codex found none", "codex", []string{"codex"}, false}, // no folder to look in
		{"Grok", "generic", []string{"grok"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				old := NewParkedPane(PaneConfig{Name: "seat", AgentType: tc.agent, Command: tc.command}, 24, 80)
				old.startedAt = time.Now()
				known := wentInBefore(old)
				app := newTestTUI(old, testPane("super"))
				app.agentEvents = make(chan AgentEvent, 16)
				original := initechSend
				defer func() { initechSend = original }()
				initechSend = func(*Pane, string, sendOrigin) SendVerdict { return SendVerdict{Outcome: DeliveryDelivered} }
				var np *Pane
				app.paneSpawner = func(cfg PaneConfig, r, c int) (*Pane, error) {
					np = NewParkedPane(cfg, r, c)
					reader, w := io.Pipe()
					go func() { _, _ = w.Write([]byte("\r\n› Ask Codex to do anything\r\n\r\n")) }()
					np.alive, np.suspended, np.ptmx = true, false, &wakeEcho{spawnPty: &spawnPty{r: reader, w: w}, p: np}
					return np, nil
				}
				if err := app.resumePane(old, "test"); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				defer np.Close()
				if in, may := known(np); in != tc.remembers || !may {
					t.Fatalf("knows what went in: %v (want %v), what may have arrived: %v (want yes)", in, tc.remembers, may)
				}
			})
		})
	}
}

// Mail that waited through a clear is typed after it, and is still known in
// the box. What may have arrived is refused once, clear or not.
func TestSwap_AClearForgetsNothingThatIsNotIn(t *testing.T) {
	eachWaitingEngine(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.box = "a person's words" })
		s.resend(boxNote, "eng1", true, false)
		s.p.forgetWentIn()
		s.set(func() { s.box, s.late = "", 5*time.Second })
		s.p.drainAgentQueue()
		s.resend(boxNote, "eng1", true, false)
		s.ticks(time.Minute)
		if s.got(boxNote) != 1 {
			t.Fatalf("it waited: the agent has it %d times", s.got(boxNote))
		}
	})
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late = 3 * time.Second
		s.resend(boxNote, "eng1", true, false)
		s.p.noteOperatorKey()
		s.ticks(5 * time.Second)
		s.p.forgetWentIn()
		s.set(func() { s.late, s.box = 0, "" })
		if v := s.resend(boxNote, "eng1", true, false); v.Outcome != DeliveryUnconfirmed || s.got(boxNote) != 0 {
			t.Fatalf("it may have arrived: %+v", v)
		}
	})
}
