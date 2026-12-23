package tui

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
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

// No news is good news: a failed end reaches the sender, once, a good one is
// on the receipt.
func TestBoxText_TheSenderIsToldAFailedEndOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(s *boxSeat)
		want    string
	}{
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

func TestBoxText_AGoodEndIsSilent(t *testing.T) {
	for name, prepare := range map[string]func(s *boxSeat){
		"drawn late":          func(s *boxSeat) { s.late = 3 * time.Second },
		"an Enter ignored":    func(s *boxSeat) { s.ignores = 2 },
		"held for a busy box": func(s *boxSeat) { s.set(func() { s.box = "a person's words" }) },
		"held for do-not-disturb": func(s *boxSeat) {
			s.p.mu.Lock()
			s.p.dnd, s.p.dndSince = true, time.Now()
			s.p.mu.Unlock()
		},
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				if s.family == "claude" && name == "held for a busy box" {
					return // it stashes them and goes in
				}
				prepare(s)
				v := s.send(boxNote)
				if v.Outcome != DeliveryHeld || !strings.Contains(v.Reason, "only if it fails; do not send it again (receipt ") {
					t.Errorf("answer %+v", v)
				}
				s.ticks(20 * time.Second)
				s.p.mu.Lock()
				s.p.dnd = false
				s.p.mu.Unlock()
				if name == "held for a busy box" {
					s.set(func() { s.box = "" })
				}
				s.p.drainModalQueue()
				s.ticks(20 * time.Second)
				if state, _ := s.end(v); state != ReceiptTyped || s.got(boxNote) != 1 {
					t.Fatalf("receipt %s, the agent has it %d times", state, s.got(boxNote))
				}
				if got := s.told(); len(got) != 0 {
					t.Fatalf("told of a good end: %+v", got)
				}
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
// A Claude text waits for the successor (TestShortPaneW6kr_ARestartCarriesTheMessageToTheNewPane).
func TestBoxText_AClosedPaneTellsTheSender(t *testing.T) {
	for name, tc := range map[string]struct {
		seen bool
		want string
	}{
		"last seen in the box, no Enter": {true, "not submitted: eng2 ended with your text in its box"},
		"never seen":                     {false, "may or may not have arrived"},
	} {
		t.Run(name, func(t *testing.T) {
			eachWaitingEngine(t, func(t *testing.T, s *boxSeat) {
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
// that failed. A good one has no event.
func TestAgentEvent_WhoHearsOfALateEnd(t *testing.T) {
	const line = "your message to eng2 (receipt R1): x"
	for _, tc := range []struct {
		name, from, pane, failed string
	}{
		{"an agent here", "eng1", "eng2", "eng1|initech|[from initech] " + line},
		{"an agent that is gone", "eng9", "eng2", "super|initech|[from initech] for eng9: " + line},
		{"the app or this window", operatorSender, "eng2", "super|initech|[from initech] for the operator: " + line},
		{"a terminal or a script", outsideSender, "eng2", "super|initech|[from initech] for a sender outside the rig: " + line},
		{"no name", "", "eng2", "super|initech|[from initech] for an unnamed sender: " + line},
		{"initech itself", initechSender, "eng2", "super|initech|[from initech] for initech: " + line},
		{"an agent to itself", "eng1", "eng1", "super|initech|[from initech] for eng1: " + line},
		{"the app to super", operatorSender, "super", ""},
		{"super to super", "super", "super", ""},
	} {
		want := tc.failed
		for _, end := range []lateEnd{endFailed, endCorrected} {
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
				if notice := len(tui.notifications) > 0; notice != (tc.failed == "") {
					t.Fatalf("notice %v", notice)
				}
			})
		}
	}
}

// Silence means "it went in", so a line about a failure may not get lost. One
// that cannot reach its reader goes to super once, in its own words. One that
// cannot reach super is a notice, and nobody gets a line about a line.
func TestBoxText_AFailedLineAboutAnEndGoesOnToSuper(t *testing.T) {
	const line = "your message to eng1 (receipt R1): not submitted"
	for _, tc := range []struct{ name, text, pane, want string }{
		{"meant for an agent", "[from initech] " + line, "eng2", "super|initech|[from initech] for eng2: " + line},
		{"held mail given up", "[from initech] the message to eng1 held since 09:41 was not delivered: x", "eng2", "super|initech|[from initech] for eng2: the message to eng1 held since 09:41 was not delivered: x"},
		{"refused when typed", "[from initech] not delivered to eng1: x", "eng2", "super|initech|[from initech] for eng2: not delivered to eng1: x"},
		{"meant for super", "[from initech] for eng9: " + line, "super", ""},
		{"another line of initech's", "[from initech] something else", "eng2", "super|initech|[from initech] for initech: your message to eng2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				s := newBoxSeat(t, "codex")
				s.p.name = tc.pane
				s.ignores = 99
				s.p.SendTextVerdictFrom(tc.text, true, sendOrigin{From: initechSender})
				s.ticks(2 * time.Minute)
				got := s.told()
				if len(got) != 1 {
					t.Fatalf("events %+v, want one", got)
				}
				r := recordInitechLines(t)
				tui := newTestTUI(testPane("eng2"), testPane("super"))
				tui.handleAgentEvent(got[0])
				synctest.Wait()
				if all := strings.Join(r.all(), "\n"); !strings.HasPrefix(all, tc.want) || (all == "") != (tc.want == "") || len(r.all()) > 1 {
					t.Fatalf("lines %q, want %q", all, tc.want)
				}
				if (len(tui.notifications) > 0) != (tc.want == "") {
					t.Fatalf("%d notices", len(tui.notifications))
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
func TestHeldMail_AGivenUpLineAboutAnEndGoesOnToSuper(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.set(func() { s.box = "a person's words" })
		s.p.SendTextVerdictFrom("[from initech] your message to eng1 (receipt R1): not submitted", true, sendOrigin{From: initechSender})
		now := time.Now()
		s.p.mu.Lock()
		s.p.boxWaitSince = now
		s.p.mu.Unlock()
		s.p.endEmptyBoxHolds(now.Add(emptyBoxHoldBound))
		if got := s.told(); len(got) != 1 || got[0].End != endPassedOn || got[0].ToSender != "your message to eng1 (receipt R1): not submitted" {
			t.Fatalf("events %+v, want the line itself passed on", got)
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
		s.p.drainModalQueue()
		s.ticks(2 * time.Minute)
		if got := s.told(); len(got) != 0 {
			t.Fatalf("told beside the watch: %+v", got)
		}
		if r := s.p.book().state("", "R1"); r.State != ReceiptUnconfirmed {
			t.Fatalf("the watch reads %+v from the receipt", r)
		}
	})
}

// The key can come before initech has looked at the box once. The judge read
// the text there, so when it is gone it went in, and nobody hears a doubt.
func TestBoxText_AKeyBeforeTheFirstLookEndsWell(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late = 3 * time.Second
		v := s.send(boxNote)
		time.Sleep(4 * time.Second) // drawn, and not looked at
		app := &TUI{panes: []PaneView{s.p}, keystrokeIdentify: keyCaller("owner")}
		if r := keyCall(t, app, IPCRequest{Target: s.p.name, Keys: []string{"enter"}}); !r.OK {
			t.Fatalf("the sender's key: %+v", r)
		}
		s.ticks(10 * time.Second)
		if state, _ := s.end(v); state != ReceiptTyped || s.p.boxText != nil || s.got(boxNote) != 1 || len(s.told()) != 0 {
			t.Fatalf("receipt %s, record %v, the agent has it %d times", state, s.p.boxText, s.got(boxNote))
		}
	})
}
