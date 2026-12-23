package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// What only Claude does: it stashes a draft and puts it back after the next
// turn, its unsent text can be passed by later mail, and a resumed session
// keeps it. Everything it shares with the other agents is in box_text_test.go.

func claudeSeat(t *testing.T, test func(t *testing.T, s *boxSeat)) {
	sendBubble(t, func(t *testing.T) { test(t, newBoxSeat(t, "claude")) })
}

// MEASURED on 3.6.1 (row 13): the same words again while the first was not
// drawn yet left a second copy in the box for good.
func TestClaudeBox_TheSameWordsLeaveNoSecondCopy(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.late = 4 * time.Second
		first := s.resend(boxNote, "eng1", true, false)
		again := s.resend(boxNote, "eng1", true, false)
		if receiptOf(first.Reason) == "" || receiptOf(first.Reason) != receiptOf(again.Reason) {
			t.Errorf("first %+v, again %+v", first, again)
		}
		s.ticks(time.Minute)
		all, _, _ := s.f.stream()
		if s.got(boxNote) != 1 || strings.Count(all, boxNote) != 1 || s.box != "" {
			t.Fatalf("the agent has it %d times, typed %d times, the box holds %q", s.got(boxNote), strings.Count(all, boxNote), s.box)
		}
	})
}

// A person's draft is no reason to wait: it is put away and comes back.
func TestClaudeBox_APersonsDraftIsPutBack(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.box = "a person writes here" })
		v := s.send(boxNote)
		s.ticks(time.Minute)
		if v.Outcome != DeliveryDelivered || s.got(boxNote) != 1 || s.box != "a person writes here" || len(s.turns) != 1 {
			t.Fatalf("answer %+v, turns %q, the box holds %q", v, s.turns, s.box)
		}
	})
}

// Once the first text is left and its sender told, later mail goes past it.
// The text comes back into the box, stays its sender's, and is never called
// submitted because the box was empty in between.
func TestClaudeBox_LaterMailPassesATextThatWasLeft(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 3
		first := s.send(boxNote)
		second := s.send("Then feed the hens")
		if second.Outcome != DeliveryHeld || !strings.Contains(second.Reason, "unsent message from owner") {
			t.Fatalf("the second is answered %+v", second)
		}
		s.ticks(45 * time.Second)
		oneLine(t, s, first, "not submitted: your text is in eng2's box")
		s.ticks(20 * time.Second)
		if got := s.sent(); got != "Then feed the hens" || s.box != boxNote {
			t.Fatalf("the agent got %q, the box holds %q", got, s.box)
		}
		s.p.sendMu.Lock()
		left := s.p.boxText
		s.p.sendMu.Unlock()
		if left == nil || !left.left || len(s.told()) != 0 {
			t.Fatalf("record %+v after mail went past it", left)
		}
		// The sender's own words again are his Enter on it.
		s.resend(boxNote, "owner", true, false)
		s.ticks(time.Minute)
		if got := s.sent(); got != "Then feed the hens|"+boxNote {
			t.Fatalf("the agent got %q", got)
		}
	})
}

// The box is empty while a later message is on its way, and Claude is slow to
// put the left text back.
func TestClaudeBox_AnEmptyBoxAfterALaterMessageProvesNothing(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 3
		first := s.send(boxNote)
		s.ticks(time.Minute)
		oneLine(t, s, first, "not submitted")
		s.send("Then feed the hens")
		s.set(func() { s.box = "" })
		s.ticks(5 * time.Second)
		s.set(func() { s.box = boxNote })
		s.ticks(20 * time.Second)
		if got := s.told(); len(got) != 0 || s.p.boxText == nil {
			t.Fatalf("told %+v, record %v", got, s.p.boxText)
		}
		s.set(func() { s.box = "" })
		s.ticks(time.Minute)
		if got := s.told(); len(got) != 0 || s.p.boxText != nil {
			t.Fatalf("told %+v, record %v: where it went is not known", got, s.p.boxText)
		}
	})
}

// Mail that waited behind a text goes in after it, in order, and a message
// that comes meanwhile does not go past it.
func TestClaudeBox_MailBehindATextKeepsItsOrder(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.late = 3 * time.Second
		s.send(boxNote)
		s.send("Then feed the hens")
		s.set(func() { s.late = 0 })
		for s.got(boxNote) == 0 {
			s.ticks(time.Second)
		}
		s.p.sendMu.Lock()
		s.p.tendBoxTextLocked()
		time.Sleep(2 * boxTendGap)
		s.p.tendBoxTextLocked()
		s.p.sendMu.Unlock()
		if v := s.send("Last, lock the gate"); v.Outcome != DeliveryHeld {
			t.Errorf("the third is answered %+v", v)
		}
		s.ticks(time.Minute)
		if got := s.sent(); got != boxNote+"|Then feed the hens|Last, lock the gate" {
			t.Fatalf("the agent got %q", got)
		}
	})
}

// Mail behind a text is not taken off the queue and put back every second.
func TestClaudeBox_NoDrainWhileInitechGoesOnWithAText(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.late = time.Hour
		s.f.pasted = func() { s.f.shows = s.screen() }
		s.send(boxNote)
		s.send("Then feed the hens")
		s.p.mu.Lock()
		at := s.p.messageQueue[0].Since
		s.p.mu.Unlock()
		var last time.Time
		for range 10 {
			maintainModal([]PaneView{s.p}, time.Now(), &last)
			s.p.maybeDrainModalQueue()
			synctest.Wait()
			s.p.mu.Lock()
			draining, n := s.p.modalDraining, len(s.p.messageQueue)
			s.p.mu.Unlock()
			if draining || n != 1 {
				t.Fatalf("draining %v, %d waiting", draining, n)
			}
			time.Sleep(time.Second)
		}
		if s.p.messageQueue[0].Since != at {
			t.Fatal("it waits anew")
		}
	})
}

// pm: under 12 characters the words can be a person's own, or Claude's next
// suggestion. initech never presses Enter on them later.
func TestClaudeBox_AShortTextGetsNoLaterEnter(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 2
		v := s.send("go on")
		if v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "your text is in eng2's box") {
			t.Fatalf("answer %+v", v)
		}
		s.ticks(6 * time.Minute)
		if n := s.f.enters.Load(); n != 2 {
			t.Fatalf("%d Enters, want the send's own two", n)
		}
		app := &TUI{panes: []PaneView{s.p}, keystrokeIdentify: keyCaller("owner")}
		if r := keyCall(t, app, IPCRequest{Target: s.p.name, Keys: []string{"enter"}}); !r.OK || s.got("go on") != 1 {
			t.Fatalf("the sender's key: %+v, the agent has it %d times", r, s.got("go on"))
		}
	})
	claudeSeat(t, func(t *testing.T, s *boxSeat) { // no box was read at all
		s.f.pasted = nil
		s.f.paint("Loading conversation...")
		s.f.shows = "Loading conversation..."
		if v := s.send("go on"); v.Outcome != DeliveryUnconfirmed || !strings.Contains(v.Reason, "may or may not have arrived") {
			t.Fatalf("answer %+v", v)
		}
	})
}

// The same words at a dialog wait as one message, on Claude too.
func TestClaudeBox_TheSameWordsAtADialogWaitOnce(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		latch := func(open bool) {
			s.p.mu.Lock()
			s.p.dialogOpen = open
			s.p.mu.Unlock()
		}
		latch(true)
		first := s.resend(boxNote, "eng1", true, false)
		again := s.resend(boxNote, "eng1", true, false)
		if s.p.QueueLen() != 1 || first.Receipt == "" || again.Receipt != first.Receipt || s.f.enters.Load() != 0 {
			t.Fatalf("first %+v, again %+v, %d waiting", first, again, s.p.QueueLen())
		}
		latch(false)
		s.p.drainModalQueue()
		if s.got(boxNote) != 1 {
			t.Fatalf("the agent has it %d times", s.got(boxNote))
		}
	})
}
