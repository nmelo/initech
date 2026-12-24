package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var startNote = "[from " + initechSender + "] " + BackgroundSessionNotice("claude-code", []string{"claude", "--continue"})

// resumed draws the box of a Claude that had drawn nothing when we typed, with a
// conversation above it that already holds words, sent yesterday.
func (s *boxSeat) resumed(words string) {
	s.write(JournalEntry{Type: "user", Content: words, Timestamp: time.Now().Add(-24 * time.Hour)})
	s.set(func() { s.odd, s.late, s.turns = false, 0, append([]string{words}, s.turns...) })
}

// SEEN ON A REAL SEAT: a Claude that resumes its conversation shows the start note
// of yesterday. The one of today stood in the box, unsent, and was called
// delivered. It goes in, once, and the later mail behind it.
func TestResumedHistory_AnOldNoteIsNotOurTurn(t *testing.T) {
	for name, early := range map[string]bool{"drawn after the send's first second": false, "drawn within it": true} {
		t.Run(name, func(t *testing.T) {
			claudeSeat(t, func(t *testing.T, s *boxSeat) {
				s.startedAgo(4 * time.Second)
				s.set(func() { s.odd, s.late = true, 6*time.Second })
				if early {
					go func() {
						for s.f.enters.Load() == 0 {
							time.Sleep(10 * time.Millisecond)
						}
						time.Sleep(200 * time.Millisecond)
						s.resumed(startNote)
					}()
				}
				if v := s.p.SendTextVerdictFrom(startNote, true, sendOrigin{From: initechSender}); v.Outcome != DeliveryHeld {
					t.Fatalf("answered %+v while the note is not in", v)
				}
				if !early {
					s.resumed(startNote)
				}
				s.send("Then feed the hens again")
				s.ticks(3 * time.Second)
				if s.p.boxText == nil || s.p.QueueLen() != 1 {
					t.Fatalf("the old note ended it: record %v, %d waiting", s.p.boxText, s.p.QueueLen())
				}
				s.ticks(time.Minute)
				if got := s.sent(); got != startNote+"|"+startNote+"|Then feed the hens again" {
					t.Fatalf("the conversation is %q", got)
				}
			})
		})
	}
}

// Yesterday's note stands above, today's went in with its first Enter: the
// conversation file says so, nobody hears anything and the later mail goes on.
func TestResumedHistory_ANoteThatWentInEndsWell(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.startedAgo(4 * time.Second)
		s.set(func() { s.odd = true })
		s.p.SendTextVerdictFrom(startNote, true, sendOrigin{From: initechSender})
		s.resumed(startNote)
		s.send("Then feed the hens again")
		s.ticks(20 * time.Second)
		if got := s.sent(); got != startNote+"|"+startNote+"|Then feed the hens again" || s.f.enters.Load() != 2 || len(s.told()) != 0 {
			t.Fatalf("the conversation is %q after %d Enters", got, s.f.enters.Load())
		}
	})
}

// Ours is lost and only an older one, or something like it, is there: never
// "delivered". Its sender hears that it may or may not have arrived.
func TestResumedHistory_NothingElseProvesIt(t *testing.T) {
	now := func(e JournalEntry) JournalEntry { e.Timestamp = time.Now(); return e }
	for name, entry := range map[string]func() JournalEntry{
		"no entry": func() JournalEntry { return now(JournalEntry{Type: "system"}) },
		"an older entry": func() JournalEntry {
			return JournalEntry{Type: "user", Content: boxNote, Timestamp: time.Now().Add(-time.Hour)}
		},
		"an entry of no time": func() JournalEntry { return JournalEntry{Type: "user", Content: boxNote} },
		"a subagent's":        func() JournalEntry { return now(JournalEntry{Type: "user", Content: boxNote, Sidechain: true}) },
		"the agent's own":     func() JournalEntry { return now(JournalEntry{Type: "assistant", Content: boxNote}) },
		"a summary":           func() JournalEntry { return now(JournalEntry{Type: "user", Content: boxNote, CompactSummary: true}) },
		"other words":         func() JournalEntry { return now(JournalEntry{Type: "user", Content: "Mend the fence behind the barn"}) },
	} {
		t.Run(name, func(t *testing.T) {
			claudeSeat(t, func(t *testing.T, s *boxSeat) {
				s.startedAgo(4 * time.Second)
				s.set(func() { s.odd, s.late = true, time.Hour })
				v := s.send(boxNote)
				s.resumed(boxNote)
				s.write(entry())
				s.ticks(6 * time.Minute)
				told := s.told()
				if state, _ := s.end(v); state == ReceiptTyped || len(told) != 1 || !strings.Contains(told[0].ToSender, "may or may not have arrived") {
					t.Fatalf("ended as %s, told %+v", state, told)
				}
			})
		})
	}
}

// As long as our text stands in the box it is not in, whatever the file says: here
// somebody else sent the same words. No Enter follows, it could be the second one.
func TestResumedHistory_NotWhileItStandsInTheBox(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.startedAgo(4 * time.Second)
		s.set(func() { s.odd, s.ignores = true, 1 })
		v := s.send(boxNote)
		s.resumed(boxNote)
		s.write(JournalEntry{Type: "user", Content: boxNote, Timestamp: time.Now()})
		s.ticks(6 * time.Minute)
		if state, why := s.end(v); state != ReceiptUnconfirmed || !strings.Contains(why, "not submitted: your text is in") || s.f.enters.Load() != 1 || len(s.told()) != 1 {
			t.Fatalf("ended as %s %q after %d Enters", state, why, s.f.enters.Load())
		}
	})
}

// historyOnly is a resumed conversation drawn before the box: its last turn starts
// with the prompt sign of the box and holds the old note.
var historyOnly = "❯ " + startNote + "\n\n⏺ Noted."

// The history comes up before the box does. Read as the box, the old note was taken
// for ours, and the empty box behind it for the proof that ours had gone in.
func TestResumedHistory_DrawnBeforeTheBox(t *testing.T) {
	const nothing, another = "Resuming the conversation", "❯ Then feed the hens again\n\n⏺ Done."
	for name, tc := range map[string]struct {
		history, box time.Duration
		typedOn      string
	}{
		"before the Enter, the box within the second": {20 * time.Millisecond, 600 * time.Millisecond, nothing},
		"after the Enter, the box within the second":  {400 * time.Millisecond, 700 * time.Millisecond, nothing},
		"before the Enter, the box after the second":  {20 * time.Millisecond, 2 * time.Second, nothing},
		"half painted when we type":                   {20 * time.Millisecond, 2 * time.Second, historyOnly},
		"half painted, the old note not yet":          {20 * time.Millisecond, 700 * time.Millisecond, another},
		"half painted, the old note after the Enter":  {400 * time.Millisecond, 700 * time.Millisecond, another},
	} {
		t.Run(name, func(t *testing.T) {
			claudeSeat(t, func(t *testing.T, s *boxSeat) {
				s.startedAgo(4 * time.Second)
				s.set(func() { s.only, s.late = tc.typedOn, 6*time.Second })
				s.write(JournalEntry{Type: "user", Content: startNote, Timestamp: time.Now().Add(-24 * time.Hour)})
				pasted := s.f.pasted
				s.f.pasted = func() {
					pasted()
					go func() {
						time.Sleep(tc.history)
						s.set(func() { s.only = historyOnly })
						time.Sleep(tc.box - tc.history)
						s.set(func() { s.only, s.turns = "", []string{startNote} })
					}()
				}
				if v := s.p.SendTextVerdictFrom(startNote, true, sendOrigin{From: initechSender}); v.Outcome != DeliveryHeld {
					t.Fatalf("answered %+v while the note is not in", v)
				}
				s.ticks(3 * time.Second)
				if s.p.boxText == nil {
					t.Fatal("the old note ended it")
				}
				s.f.pasted = pasted
				s.ticks(time.Minute)
				if got := s.sent(); got != startNote+"|"+startNote {
					t.Fatalf("the conversation is %q", got)
				}
			})
		})
	}
}

// A long message is kept only in part in the entry initech reads.
func TestResumedHistory_ALongMessageThatWentIn(t *testing.T) {
	long := strings.Repeat("Mend the fence behind the shed. ", 200)
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.startedAgo(4 * time.Second)
		s.set(func() { s.odd, s.noFile = true, true })
		s.send(long)
		s.resumed("Then feed the hens again")
		s.write(JournalEntry{Type: "user", Content: truncateContent(long), Timestamp: time.Now()})
		s.ticks(5 * time.Second)
		if s.p.boxText != nil || len(s.told()) != 0 {
			t.Fatalf("the entry of %d bytes ends nothing", len(long))
		}
	})
}

// On every engine, with a box read before: an old turn that scrolls into view ends
// nothing while our text stands in the box.
func TestResumedHistory_AnOldTurnComesIntoView(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 2
		s.send(boxNote)
		s.set(func() { s.turns = []string{boxNote} })
		s.ticks(3 * time.Second)
		if s.p.boxText == nil {
			t.Fatal("ended while the text stands in the box")
		}
		s.set(func() { s.turns = nil })
		s.ticks(time.Minute)
		if s.got(boxNote) != 1 {
			t.Fatalf("in %d times", s.got(boxNote))
		}
	})
}

// What counts as our text in an entry: it may stand in a longer turn, unless it is
// so short that it stands in many.
func TestResumedHistory_WhatAnEntryProves(t *testing.T) {
	long := strings.Repeat("é", writtenPrefix) // two bytes each: the bound falls inside one
	for name, tc := range map[string]struct {
		text, entry string
		want        bool
	}{
		"the same":                    {boxNote, boxNote, true},
		"wrapped otherwise":           {boxNote, "Mend the fence\nbehind the shed", true},
		"in a longer turn":            {boxNote, "First this.\n" + boxNote + "\nThen rest.", true},
		"only a part of it":           {boxNote, "Mend the fence", false},
		"a short one":                 {"feed them", "feed them", true},
		"a short one in a longer":     {"feed them", "please feed them now", false},
		"nothing":                     {" ", "anything", false},
		"longer than the entry keeps": {"x" + long, truncateContent("x" + long + long), true},
	} {
		p := &Pane{}
		ps := newPendingSubmit(tc.text, "bracketed", "")
		p.journal = []JournalEntry{{Type: "user", Content: tc.entry, Timestamp: ps.madeAt.Add(time.Second)}}
		if got := ps.writtenBy(p); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// A text carried to a new pane was typed below a box that had been read, but the
// new pane shows a history of its own.
func TestResumedHistory_InTheNewPaneOfARestart(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 99
		s.send(boxNote)
		n := s.swapped(t)
		synctest.Wait()
		n.write(JournalEntry{Type: "user", Content: boxNote, Timestamp: time.Now().Add(-24 * time.Hour)})
		n.set(func() { n.turns, n.box = []string{boxNote}, boxNote })
		n.ticks(3 * time.Second)
		if n.p.boxText == nil {
			t.Fatal("the old message ended it")
		}
		n.ticks(time.Minute)
		if n.got(boxNote) != 2 || n.f.enters.Load() != 1 {
			t.Fatalf("in %d times with %d Enters in the new pane", n.got(boxNote)-1, n.f.enters.Load())
		}
	})
}
