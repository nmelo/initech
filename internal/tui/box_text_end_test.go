package tui

import (
	"fmt"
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
	// A correction goes wherever the failure went, to super for the app.
	if strings.HasPrefix(want, "did go in") != (got[0].End == endCorrected) {
		t.Fatalf("%q is told as end %d", got[0].ToSender, got[0].End)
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
	p.boxText = &boxText{msg: QueuedMessage{Message: made(Message{Text: "x", From: "owner", Receipt: "R1"})}, kept: true}
	p.releaseTerminal()
	if p.boxText != nil || p.book().state("", "R1").State != ReceiptUnconfirmed {
		t.Fatalf("record %v, receipt %+v", p.boxText, p.book().state("", "R1"))
	}
}

// Who hears of a late end, by sender. A failed one reaches somebody, once: an
// agent here itself, super for anyone with no pane here, the app and a
// terminal above all, since nothing else will ever tell them. Never the pane
// that failed. A good one is news for an agent of this rig only.
func TestAgentEvent_WhoHearsOfALateEnd(t *testing.T) {
	const line = "your message to eng2 (receipt R1): x"
	for _, tc := range []struct {
		name, from, pane, failed, good string
	}{
		{"an agent here", "eng1", "eng2", "eng1|initech|[from initech] " + line, "eng1|initech|[from initech] " + line},
		{"an agent that is gone", "eng9", "eng2", "super|initech|[from initech] for eng9: " + line, ""},
		{"the app or this window", operatorSender, "eng2", "super|initech|[from initech] for the operator: " + line, ""},
		{"a terminal or a script", outsideSender, "eng2", "super|initech|[from initech] for a sender outside the rig: " + line, ""},
		{"no name", "", "eng2", "super|initech|[from initech] for an unnamed sender: " + line, ""},
		{"initech itself", initechSender, "eng2", "super|initech|[from initech] for initech: " + line, ""},
		{"an agent to itself", "eng1", "eng1", "super|initech|[from initech] for eng1: " + line, ""},
		{"the app to super", operatorSender, "super", "", ""},
		{"super to super", "super", "super", "", ""},
	} {
		for end, want := range map[lateEnd]string{endFailed: tc.failed, endCorrected: tc.failed, endGood: tc.good} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, end), func(t *testing.T) {
				r := recordInitechLines(t)
				tui := newTestTUI(testPane("eng1"), testPane("eng2"), testPane("super"))
				tui.handleAgentEvent(AgentEvent{Type: EventMessageSent, Pane: tc.pane, From: tc.from, ToSender: line, Detail: line, End: end})
				if want != "" {
					select {
					case <-r.seen:
					case <-time.After(5 * time.Second): // only a failing run gets here
						t.Fatal("nobody is told")
					}
				}
				if got := strings.Join(r.all(), "\n"); got != want {
					t.Fatalf("lines %q, want %q", got, want)
				}
				// Super's own pane failed: the operator's notice is what is left.
				if notice := len(tui.notifications) > 0; notice != (end != endGood && tc.failed == "") {
					t.Fatalf("notice %v", notice)
				}
			})
		}
	}
}

// A line that reports an end can itself fail to go in. It makes no other line.
func TestBoxText_AFailedLineAboutAnEndMakesNoOther(t *testing.T) {
	for text, quiet := range map[string]bool{
		"[from initech] your message to eng1 (receipt R1): went in at 09:41":         true,
		"[from initech] for eng9: your message to eng1 (receipt R1): not submitted":  true,
		"[from initech, watch w1] FIRED: your message to eng1 (receipt R1) is there": false,
	} {
		t.Run(text, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				s := newBoxSeat(t, "codex")
				s.ignores = 99
				s.p.SendTextVerdictFrom(text, true, sendOrigin{From: initechSender})
				s.ticks(2 * time.Minute)
				got := s.told()
				if len(got) != 1 || (got[0].End == endQuiet) != quiet {
					t.Fatalf("events %+v, want one, quiet %v", got, quiet)
				}
				r := recordInitechLines(t)
				tui := newTestTUI(testPane("eng2"), testPane("super"))
				tui.handleAgentEvent(got[0])
				if !quiet {
					<-r.seen
				}
				if n := len(r.all()); (n == 0) != quiet || (len(tui.notifications) > 0) != quiet {
					t.Fatalf("%d lines, %d notices, want quiet %v", n, len(tui.notifications), quiet)
				}
			})
		})
	}
}

// Mail the app sent that was held and then given up is a failed end too.
func TestHeldMail_AGivenUpMessageFromTheAppReachesSuper(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.set(func() { s.box = "a person's words" })
		s.p.SendTextVerdictFrom(boxNote, true, sendOrigin{From: operatorSender})
		now := time.Now()
		s.p.mu.Lock()
		s.p.boxWaitSince = now
		s.p.mu.Unlock()
		s.p.endEmptyBoxHolds(now.Add(emptyBoxHoldBound))
		if got := s.told(); len(got) != 1 || got[0].End != endFailed {
			t.Fatalf("events %+v, want one failed end", got)
		}
	})
}

// Told "not submitted", the sender presses the key himself: the text goes in,
// and one line takes the first one back.
func TestBoxText_ItsOwnKeyAfterTheEndIsCorrectedOnce(t *testing.T) {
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
		oneLine(t, s, v, "did go in, at ")
		if s.got(boxNote) != 1 || s.p.boxText != nil {
			t.Fatalf("got it %d times, record %v", s.got(boxNote), s.p.boxText)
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

// A line about an end can also wait as held mail and be given up there.
func TestHeldMail_AGivenUpLineAboutAnEndMakesNoOther(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.set(func() { s.box = "a person's words" })
		s.p.SendTextVerdictFrom("[from initech] your message to eng1 (receipt R1): went in at 09:41", true, sendOrigin{From: initechSender})
		now := time.Now()
		s.p.mu.Lock()
		s.p.boxWaitSince = now
		s.p.mu.Unlock()
		s.p.endEmptyBoxHolds(now.Add(emptyBoxHoldBound))
		if got := s.told(); len(got) != 1 || got[0].End != endQuiet {
			t.Fatalf("events %+v, want one that makes no line", got)
		}
	})
}

// The watch tells of its own line from the receipt. The box says nothing more.
func TestBoxText_AFailedWatchLineIsLeftToTheWatch(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 99
		s.p.receipts = newReceiptBook()
		s.p.mu.Lock()
		s.p.messageQueue = []QueuedMessage{{Message: made(Message{Text: "[from initech, watch w1] FIRED: look", Enter: true, From: initechSender, Receipt: "R1", WatchIDs: []string{"w1"}}), Since: time.Now()}}
		s.p.mu.Unlock()
		s.p.drainAgentQueue()
		s.ticks(2 * time.Minute)
		if got := s.told(); len(got) != 0 {
			t.Fatalf("told beside the watch: %+v", got)
		}
		if r := s.p.book().state("", "R1"); r.State != ReceiptUnconfirmed {
			t.Fatalf("the watch reads %+v from the receipt", r)
		}
	})
}
