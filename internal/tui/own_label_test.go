package tui

import (
	"strings"
	"testing"
	"time"
)

// foldedNote is long enough that Claude shows a label for it, with a number.
var foldedNote = "[from " + initechSender + "] " + strings.Repeat("Mend the fence behind the shed\n", 11) + "and paint it green"

// undrawnSeat is a Claude four seconds old that has drawn no box and folds what
// it is given.
func undrawnSeat(s *boxSeat) {
	s.startedAgo(4 * time.Second)
	s.set(func() { s.odd, s.folds, s.late = true, true, 6*time.Second })
}

// The start note again, long enough to be folded: its Enter is lost, the box comes
// up empty, and then the label stands in it. It goes in once, and the later mail
// behind it.
func TestOwnLabel_AFoldedNoteBeforeTheBoxIsDrawn(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		undrawnSeat(s)
		s.p.SendTextVerdictFrom(foldedNote, true, sendOrigin{From: initechSender})
		if n := s.f.enters.Load(); n != 1 {
			t.Fatalf("%d Enters into the undrawn box, want the lost one", n)
		}
		s.set(func() { s.odd, s.late = false, 0 })
		s.send("Then feed the hens again")
		s.ticks(8 * time.Second)          // the label stands in the box by now
		s.set(func() { s.folds = false }) // the later mail is short
		s.ticks(time.Minute)
		if s.got(foldedNote) != 1 || !strings.HasSuffix(s.sent(), "|Then feed the hens again") || s.f.enters.Load() != 3 {
			t.Fatalf("the note is in %d times, %d Enters, the agent has %q", s.got(foldedNote), s.f.enters.Load(), s.sent())
		}
		if got := s.told(); len(got) != 0 {
			t.Errorf("told %+v", got)
		}
	})
}

// Every label that is not surely ours is left alone: no Enter after the lost one.
func TestOwnLabel_AnyOtherIsLeftAlone(t *testing.T) {
	ours := "[Pasted text #1 +11 lines]"
	empty := func(s *boxSeat) { s.ticks(4 * time.Second) } // the box is read empty, more than twice
	for name, tc := range map[string]struct {
		before func(s *boxSeat) // the pane when we type
		text   string           // ours when empty
		then   func(s *boxSeat) // after the box is drawn, before the label
		label  string
	}{
		"another count":            {then: empty, label: "[Pasted text #1 +12 lines]"},
		"no number":                {text: strings.Repeat("Mend the fence. ", 60), then: empty, label: "[Pasted text #1]"},
		"in the first box we read": {then: func(*boxSeat) {}, label: ours},
		"after one empty read":     {then: func(s *boxSeat) { s.p.tendBoxText() }, label: ours},
		"a person typed before it": {before: func(s *boxSeat) { s.p.operatorKeys.Add(1) }, then: empty, label: ours},
		"half a box before it": {before: func(s *boxSeat) {
			half := func(string) { s.f.paint("  Welcome\n\n" + strings.Repeat("─", 100) + "\n❯ ") }
			s.f.key = half // it stays after the key that puts a draft away
			half("")
		}, then: empty, label: ours},
		"a Claude older than a minute": {before: func(s *boxSeat) { s.startedAgo(2 * time.Minute) }, then: empty, label: ours},
	} {
		t.Run(name, func(t *testing.T) {
			claudeSeat(t, func(t *testing.T, s *boxSeat) {
				undrawnSeat(s)
				s.late = time.Hour // ours never shows: the label is somebody else's
				if tc.before != nil {
					tc.before(s)
				}
				text := tc.text
				if text == "" {
					text = foldedNote
				}
				s.p.SendTextVerdictFrom(text, true, sendOrigin{From: initechSender})
				lost := s.f.enters.Load()
				if s.p.boxText == nil {
					t.Fatal("no record of the text")
				}
				s.set(func() { s.odd = false })
				tc.then(s)
				s.set(func() { s.box = tc.label })
				s.ticks(6 * time.Minute)
				if n := s.f.enters.Load(); n != lost {
					t.Fatalf("%d Enters on it", n-lost)
				}
			})
		})
	}
}

// A new pane has to show its own empty box.
func TestOwnLabel_ANewPaneStartsAnew(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		undrawnSeat(s)
		s.late = time.Hour
		s.p.SendTextVerdictFrom(foldedNote, true, sendOrigin{From: initechSender})
		s.set(func() { s.odd = false })
		s.ticks(4 * time.Second)
		b := s.p.boxText
		if b == nil || !b.emptied {
			t.Fatalf("the empty box was not noted: %+v", b)
		}
		n := newBoxSeat(t, "claude")
		s.p.moveBoxText(n.p)
		if n.p.boxText != b || b.emptied {
			t.Fatalf("carried %v, emptied %v", n.p.boxText == b, b.emptied)
		}
		n.set(func() { n.box = "[Pasted text #1 +11 lines]" })
		n.ticks(6 * time.Minute)
		if e := n.f.enters.Load(); e != 0 {
			t.Fatalf("%d Enters in the new pane", e)
		}
	})
}
