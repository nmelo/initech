package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gopkg.in/yaml.v3"
)

// What a restart of initech itself knows of a text in an agent's box, and of
// one that went in unnoticed.

// onDisk gives the seat a held file of its own and returns what it holds.
func (s *boxSeat) onDisk(t *testing.T) func() []heldEntry {
	t.Helper()
	w := &heldWriter{path: filepath.Join(t.TempDir(), heldFileWindowOne), panes: map[*Pane][]heldEntry{}, ready: true}
	s.p.setHeldHook(w)
	return func() []heldEntry {
		entries, err := readHeldFile(w.path)
		if err != nil {
			t.Errorf("held file: %v", err)
		}
		return entries
	}
}

// expire is the maintenance tick, and its write beside it.
func (s *boxSeat) expire() {
	s.p.expireWentIn(time.Now())
	synctest.Wait()
}

// The file follows the text: not seen, seen with no Enter, an Enter out, gone.
// It has stopped saying "no Enter" when the agent gets the key.
func TestHeldFile_FollowsTheTextInTheBox(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		disk := s.onDisk(t)
		atEnter, take := 0, s.f.takes
		s.f.takes = func(n int) bool {
			atEnter++
			if e := disk(); len(e) != 1 || e[0].SeenUnsent || e[0].State != heldStateTyping {
				t.Errorf("when the agent gets the Enter the file says %+v", e)
			}
			return take(n)
		}
		s.late = 3 * time.Second
		v := s.send(boxNote)
		id := receiptOf(v.Reason)
		if e := disk(); len(e) != 1 || e[0].State != heldStateTyping || e[0].SeenUnsent || e[0].WentIn != nil || e[0].Receipt != id || e[0].Text != boxNote {
			t.Fatalf("not seen yet: %+v", e)
		}
		time.Sleep(3 * time.Second)
		s.p.tendBoxText()
		if e := disk(); len(e) != 1 || !e[0].SeenUnsent {
			t.Fatalf("seen, no Enter: %+v", e)
		}
		s.ticks(20 * time.Second)
		if e := disk(); atEnter != 1 || len(e) != 1 || e[0].WentIn == nil || e[0].State != heldStateTyping || e[0].Receipt != id {
			t.Fatalf("gone in after %d Enters: %+v", atEnter, e)
		}
		s.expire()
		if len(disk()) != 1 {
			t.Fatal("dropped before its ten minutes were over")
		}
		time.Sleep(alreadyInFor)
		s.expire()
		if e := disk(); len(e) != 0 {
			t.Fatalf("after ten minutes: %+v", e)
		}
	})
}

// A send that was answered at once is told, so nothing of it is kept.
func TestHeldFile_AnAnsweredSendIsNotKept(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		disk := s.onDisk(t)
		s.resend(boxNote, "eng1", true, false)
		s.p.heldChanged()
		if e := disk(); len(e) != 0 {
			t.Fatalf("kept %+v", e)
		}
	})
}

// Told "already submitted", or the agent removed: the entry goes at once.
func TestHeldFile_AToldOrRemovedMessageLeavesIt(t *testing.T) {
	for name, end := range map[string]func(s *boxSeat){
		"told":    func(s *boxSeat) { s.resend(boxNote, "eng1", true, false); s.expire() },
		"cleared": func(s *boxSeat) { s.p.forgetWentIn(); s.expire() },
		"removed": func(s *boxSeat) { s.p.endRemovedBoxText() },
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				disk := s.onDisk(t)
				s.late = 3 * time.Second
				s.resend(boxNote, "eng1", true, false)
				s.ticks(20 * time.Second)
				if len(disk()) != 1 {
					t.Fatal("nothing kept to begin with")
				}
				end(s)
				if e := disk(); len(e) != 0 {
					t.Fatalf("kept %+v", e)
				}
			})
		})
	}
}

// An entry that went in too long ago says nothing any more. It stands last in the
// file and must not hide an earlier message of the same sender.
func TestHeldFile_AnExpiredEntryHidesNothing(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		now := time.Now()
		long := now.Add(-alreadyInFor)
		entry := heldEntry{Receipt: "R1-" + s.family, Pane: s.p.name, Text: boxNote, Enter: true, Time: long, From: "eng1", State: heldStateTyping}
		late := entry
		late.Receipt, late.Text, late.WentIn = "R2-"+s.family, "a later one", &long
		requeueHeld([]heldEntry{entry, late}, func(string) *Pane { return s.p }, now)
		if v := s.resend(boxNote, "eng1", true, false); !strings.Contains(v.Reason, "may have arrived; peek first") || s.got(boxNote) != 0 {
			t.Fatalf("%+v, the agent has it %d times", v, s.got(boxNote))
		}
	})
}

// After a restart: who hears what, and what the same words do then.
func TestHeldFile_WhatARestartMakesOfIt(t *testing.T) {
	ago := func(d time.Duration) *time.Time { at := time.Now().Add(-d); return &at }
	for name, tc := range map[string]struct {
		entry func(e *heldEntry)
		line  string // to the sender, "" for none
		again string // in the answer to the same words, "" when they are typed
	}{
		"it went in":          {func(e *heldEntry) { e.WentIn = ago(2 * time.Minute) }, "", "already submitted at "},
		"long ago":            {func(e *heldEntry) { e.WentIn = ago(alreadyInFor) }, "", ""},
		"seen, no Enter":      {func(e *heldEntry) { e.SeenUnsent = true }, "was not submitted: initech restarted while it stood in the box; ", ""},
		"an Enter may be out": {func(*heldEntry) {}, "may or may not have arrived", "may have arrived; peek first"},
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				e := heldEntry{Receipt: "R-" + name + s.family, Pane: s.p.name, Text: boxNote, Enter: true, Time: time.Now().Add(-3 * time.Minute), From: "eng1", State: heldStateTyping}
				tc.entry(&e)
				lines := requeueHeld([]heldEntry{e}, func(string) *Pane { return s.p }, time.Now())
				if tc.line == "" && len(lines) != 0 || tc.line != "" && (len(lines) != 1 || lines[0].to != "eng1" || !strings.Contains(lines[0].text, tc.line)) {
					t.Fatalf("lines %+v, want %q", lines, tc.line)
				}
				if s.family == "claude" && e.SeenUnsent && !strings.HasSuffix(lines[0].text, "peek before you send it again") {
					t.Errorf("Claude can bring the draft back: %q", lines[0].text)
				}
				if s.got(boxNote) != 0 {
					t.Fatal("typed after the restart")
				}
				v := s.resend(boxNote, "eng1", true, false)
				if tc.again == "" && s.got(boxNote) != 1 || tc.again != "" && (!strings.Contains(v.Reason, tc.again) || s.got(boxNote) != 0) {
					t.Fatalf("the same words: %+v, the agent has them %d times", v, s.got(boxNote))
				}
				if tc.again != "" {
					if s.resend(boxNote, "eng1", true, false); s.got(boxNote) != 1 {
						t.Fatal("refused more than once")
					}
				}
			})
		})
	}
}

// A Claude that starts a new conversation knows nothing of what went in.
func TestHeldFile_ANewConversationIsNotToldItIsIn(t *testing.T) {
	for command, want := range map[string]int{"claude": 1, "claude --continue": 0} {
		t.Run(command, func(t *testing.T) {
			claudeSeat(t, func(t *testing.T, s *boxSeat) {
				s.p.cfg.Command = strings.Fields(command)
				at := time.Now().Add(-time.Minute)
				requeueHeld([]heldEntry{{Receipt: "R1", Pane: s.p.name, Text: boxNote, Enter: true, Time: at, From: "eng1", State: heldStateTyping, WentIn: &at}},
					func(string) *Pane { return s.p }, time.Now())
				if s.resend(boxNote, "eng1", true, false); s.got(boxNote) != want {
					t.Fatalf("typed %d times, want %d", s.got(boxNote), want)
				}
			})
		})
	}
}

// A newer message that waits is the sender's newest, not the older one that
// went in before it: its same words join it.
func TestHeldFile_TheNewestOfASenderCounts(t *testing.T) {
	eachWaitingEngine(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.box = "a person's words" })
		now := time.Now()
		in := now.Add(-time.Minute)
		requeueHeld([]heldEntry{
			{Receipt: "R1", Pane: s.p.name, Text: boxNote, Enter: true, Time: now.Add(-2 * time.Minute), From: "eng1", State: heldStateTyping, WentIn: &in},
			{Receipt: "R2", Pane: s.p.name, Text: "Then feed the hens", Enter: true, Time: now, From: "eng1", Kind: heldKindAgent, State: heldStateHeld},
		}, func(string) *Pane { return s.p }, now)
		if v := s.resend("Then feed the hens", "eng1", true, false); receiptOf(v.Reason) != "R2" || s.p.QueueLen() != 1 {
			t.Fatalf("answer %+v, %d waiting", v, s.p.QueueLen())
		}
	})
}

// An initech up to 3.6 reads the same file after a step back. It types every
// state but "typing", so no entry about a text in a box may have another one,
// and it must read the file with the two fields it does not know.
func TestHeldFile_AnOlderInitechTypesNothingOfIt(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		w := &heldWriter{path: filepath.Join(t.TempDir(), heldFileWindowOne), panes: map[*Pane][]heldEntry{}, ready: true}
		s.p.setHeldHook(w)
		path := w.path
		s.late = 3 * time.Second
		s.send(boxNote)
		for range 8 {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var old struct { // held_store.go of 3.6.1
				Version int `yaml:"version"`
				Held    []struct {
					Receipt  string     `yaml:"receipt,omitempty"`
					Pane     string     `yaml:"pane"`
					Text     string     `yaml:"text"`
					Enter    bool       `yaml:"enter"`
					Time     time.Time  `yaml:"time"`
					Kind     string     `yaml:"kind"`
					Released *time.Time `yaml:"released,omitempty"`
					From     string     `yaml:"from,omitempty"`
					State    string     `yaml:"state"`
					WatchIDs []string   `yaml:"watch_ids,omitempty"`
				} `yaml:"held"`
			}
			if err := yaml.Unmarshal(raw, &old); err != nil || old.Version != 1 || len(old.Held) != 1 || old.Held[0].State != "typing" {
				t.Fatalf("%v: an older initech reads %+v", err, old)
			}
			s.ticks(time.Second)
		}
		if !strings.Contains(string(mustRead(t, path)), "went_in:") {
			t.Fatal("the text never went in: the last state was not covered")
		}
	})
}

// An orderly quit closes every pane, and nobody hears a line any more. The file
// keeps the text, and the next start tells its sender.
func TestHeldFile_AnOrderlyQuitKeepsTheText(t *testing.T) {
	for name, quit := range map[string]func(s *boxSeat) func(){
		"the window": func(s *boxSeat) func() {
			app := newTestTUI(s.p)
			s.p.eventQuit = app.quitCh
			return func() { app.requestQuit(); app.closePanes() }
		},
		"the daemon": func(s *boxSeat) func() {
			d := &Daemon{panes: []*Pane{s.p}, reportQ: make(chan AgentEvent, 8)}
			d.adoptReports(s.p)
			return d.closePanes
		},
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				disk, leave := s.onDisk(t), quit(s)
				s.late = 3 * time.Second
				id := receiptOf(s.send(boxNote).Reason)
				time.Sleep(3 * time.Second)
				s.p.tendBoxText() // seen, no Enter
				leave()
				s.p.tendBoxText() // a look at that very moment ends nothing
				e := disk()
				if len(e) != 1 || e[0].Receipt != id || !e[0].SeenUnsent {
					t.Fatalf("after the quit the file has %+v", e)
				}
				n := newBoxSeat(t, s.family)
				lines := requeueHeld(e, func(string) *Pane { return n.p }, time.Now())
				if len(lines) != 1 || lines[0].to != "owner" || !strings.Contains(lines[0].text, "was not submitted") {
					t.Fatalf("the next start says %+v", lines)
				}
			})
		})
	}
}

// The twin: one agent is stopped and initech goes on. Its sender hears at once.
func TestHeldFile_AStoppedAgentsTextIsToldAtOnce(t *testing.T) {
	eachWaitingEngine(t, func(t *testing.T, s *boxSeat) {
		disk := s.onDisk(t)
		s.p.eventQuit = make(chan struct{})
		s.late = 3 * time.Second
		v := s.send(boxNote)
		s.p.Close()
		oneLine(t, s, v, "may or may not have arrived")
		if e := disk(); len(e) != 0 {
			t.Fatalf("kept %+v", e)
		}
	})
}

// An entry that was written between the end of a send and its answer goes with
// the next tick, and the tick itself never writes.
func TestHeldFile_AnEntryWrittenBeforeTheAnswerIsTakenBack(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		disk := s.onDisk(t)
		s.unheard(boxNote, "eng1", true, false)
		s.p.heldChanged()
		if e := disk(); len(e) != 1 || e[0].WentIn == nil {
			t.Fatalf("not told yet: %+v", e)
		}
		s.p.noteAnswered("eng1", boxNote)
		var beside []func()
		s.p.safeGo = func(f func()) { beside = append(beside, f) }
		s.p.expireWentIn(time.Now())
		if len(beside) != 1 || len(disk()) != 1 {
			t.Fatalf("%d writes handed over, the file has %d", len(beside), len(disk()))
		}
		beside[0]()
		if e := disk(); len(e) != 0 {
			t.Fatalf("kept %+v", e)
		}
	})
}
