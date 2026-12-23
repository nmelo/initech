package tui

import (
	"strings"
	"testing"
	"time"
)

// told is every line the pane owes a sender, in order.
func (s *boxSeat) told() []AgentEvent {
	var out []AgentEvent
	for {
		select {
		case ev := <-s.events:
			if ev.ToSender != "" {
				out = append(out, ev)
			}
		default:
			return out
		}
	}
}

func oneLine(t *testing.T, s *boxSeat, v SendVerdict, want string) {
	t.Helper()
	_, id := SplitReceipt(v.Reason)
	got := s.told()
	if len(got) != 1 || got[0].From != "owner" || !strings.Contains(got[0].ToSender, want) || !strings.Contains(got[0].ToSender, id) {
		t.Fatalf("the sender is told %+v, want one line with %q and receipt %s", got, want, id)
	}
}

// "Held ... tells you" is a promise: the end reaches the sender, once.
func TestBoxText_TheSenderIsToldTheEndOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(s *boxSeat)
		want    string
	}{
		"went in":         {func(s *boxSeat) { s.late = 3 * time.Second }, "went in at "},
		"every Enter off": {func(s *boxSeat) { s.ignores = 99 }, "not submitted: your text is in eng2's box"},
		"not provable":    {func(s *boxSeat) { s.extra = " and mine" }, "cannot prove is yours"},
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				tc.prepare(s)
				v := s.send(boxNote)
				s.ticks(12 * time.Minute)
				oneLine(t, s, v, tc.want)
			})
		})
	}
}

// What the send itself answers is not said again as a line.
func TestBoxText_AnAnswerIsNotToldTwice(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		if v := s.send(boxNote); v.Outcome != DeliveryDelivered {
			t.Fatalf("answer %+v", v)
		}
		s.ticks(time.Minute)
		if got := s.told(); len(got) != 0 {
			t.Fatalf("told again: %+v", got)
		}
	})
}

// Nobody looks at a closed pane again, so the close is the end.
func TestBoxText_AClosedPaneTellsTheSender(t *testing.T) {
	for name, tc := range map[string]struct {
		seen bool
		want string
	}{
		"last seen in the box, no Enter": {true, "not submitted: eng2 ended with your text in its box"},
		"never seen":                     {false, "may or may not have arrived"},
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.late = 1500 * time.Millisecond
				v := s.send(boxNote)
				if tc.seen {
					time.Sleep(time.Second)
					s.p.tendBoxText()
				}
				s.p.sendMu.Lock()
				s.p.endClosedBoxText()
				s.p.sendMu.Unlock()
				oneLine(t, s, v, tc.want)
				if s.p.boxText != nil {
					t.Fatal("the record outlived its pane")
				}
			})
		})
	}
}

// Every way to close a pane goes through releaseTerminal.
func TestBoxText_ClosingThePaneEndsTheRecord(t *testing.T) {
	r, w := memPipe(t)
	defer r.Close()
	p := &Pane{name: "seat", agentType: "codex", ptmx: w, alive: true, eventCh: make(chan AgentEvent, 8)}
	p.boxText = &boxText{msg: QueuedMessage{Text: "x", From: "owner", Receipt: "R1"}, kept: true}
	p.releaseTerminal()
	if p.boxText != nil || p.book().state("", "R1").State != ReceiptUnconfirmed {
		t.Fatalf("record %v, receipt %+v", p.boxText, p.book().state("", "R1"))
	}
}

// A good end is news for an agent of this rig only. A failed one always
// reaches somebody: super, for a sender with no pane here.
func TestAgentEvent_AGoodEndForAMissingSenderIsNotSaid(t *testing.T) {
	for _, good := range []bool{true, false} {
		app := &TUI{}
		if got := app.owesSender(AgentEvent{From: "gone", ToSender: "x", GoodEnd: good}); got == good {
			t.Errorf("good end %v: told %v", good, got)
		}
	}
	app := &TUI{panes: []PaneView{&Pane{name: "eng1"}}}
	if !app.owesSender(AgentEvent{From: "eng1", ToSender: "x", GoodEnd: true}) {
		t.Error("an agent of this rig is not told that its message went in")
	}
}

// Told "not submitted", the sender presses the key himself: the text goes in,
// and he is not sent a second line about it.
func TestBoxText_ItsOwnKeyAfterTheEndSaysNothingMore(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 3
		v := s.send(boxNote)
		s.ticks(2 * time.Minute)
		oneLine(t, s, v, "not submitted: your text is in eng2's box")
		app := &TUI{panes: []PaneView{s.p}, keystrokeIdentify: keyCaller("owner")}
		if r := keyCall(t, app, IPCRequest{Target: s.p.name, Keys: []string{"enter"}}); !r.OK {
			t.Fatalf("the sender's key: %+v", r)
		}
		s.ticks(time.Minute)
		if got := s.told(); len(got) != 0 || s.got(boxNote) != 1 || s.p.boxText != nil {
			t.Fatalf("told %+v, got it %d times, record %v", got, s.got(boxNote), s.p.boxText)
		}
	})
}

// A person typed during the send itself: its answer says so, and no line
// repeats it.
func TestBoxText_AKeyDuringTheSendIsAnsweredOnly(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.extra = "!"
		take := s.f.pasted
		s.f.pasted = func() { s.p.operatorKeys.Add(1); take() }
		if v := s.send(boxNote); v.Outcome != DeliveryUnconfirmed || !strings.Contains(v.Reason, "someone typed") {
			t.Fatalf("answer %+v", v)
		}
		s.ticks(time.Minute)
		if got := s.told(); len(got) != 0 {
			t.Fatalf("told again: %+v", got)
		}
	})
}
