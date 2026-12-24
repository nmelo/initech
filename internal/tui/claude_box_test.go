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
		drains := func(off bool) {
			s.p.mu.Lock()
			defer s.p.mu.Unlock()
			s.p.modalDraining = off
		}
		drains(true) // the first is gone, and the second not typed yet
		s.ticks(20 * time.Second)
		if s.p.boxText != nil || s.p.QueueLen() != 1 {
			t.Fatalf("record %v, %d waiting", s.p.boxText, s.p.QueueLen())
		}
		if v := s.send("Last, lock the gate"); v.Outcome != DeliveryHeld {
			t.Errorf("the third is answered %+v", v)
		}
		drains(false)
		s.p.drainModalQueue()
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
		if got := s.told(); len(got) != 0 || s.p.boxText == nil {
			t.Fatalf("it still stands in the box: told %+v, record %v", got, s.p.boxText)
		}
		app := &TUI{panes: []PaneView{s.p}, keystrokeIdentify: keyCaller("owner")}
		if r := keyCall(t, app, IPCRequest{Target: s.p.name, Keys: []string{"enter"}}); !r.OK {
			t.Fatalf("the sender's key: %+v", r)
		}
		s.ticks(5 * time.Second)
		if s.got("go on") != 1 {
			t.Fatalf("the agent has it %d times", s.got("go on"))
		}
	})
	claudeSeat(t, func(t *testing.T, s *boxSeat) { // no box was read at all
		s.f.pasted, s.f.key = nil, nil // nothing paints the box again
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

// A box initech cannot read must not stop an agent's mail: each message is
// typed with one Enter, and the next one follows ten seconds later. With no
// conversation file to say so, each sender hears that it may have arrived.
func TestClaudeBox_ABoxInAnUnknownShapeDoesNotStopTheMail(t *testing.T) {
	for _, noFile := range []bool{true, false} {
		aBoxInAnUnknownShape(t, noFile)
	}
}

func aBoxInAnUnknownShape(t *testing.T, noFile bool) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.odd, s.noFile = true, noFile })
		s.startedAgo(time.Hour) // in its first minute the mail waits
		all := []string{boxNote, "Then feed the hens again", "Last, lock the garden gate"}
		for _, text := range all {
			if v := s.send(text); v.Outcome != DeliveryHeld {
				t.Errorf("%q is answered %+v", text, v)
			}
		}
		s.ticks(50 * time.Second)
		if got := s.sent(); got != strings.Join(all, "|") {
			t.Fatalf("within a minute the agent got %q", got)
		}
		if n := s.f.enters.Load(); n != 3 {
			t.Fatalf("%d Enters for three messages", n)
		}
		s.ticks(6 * time.Minute)
		if got := s.told(); noFile && len(got) != 3 || !noFile && len(got) != 0 {
			t.Fatalf("no file %v: told %+v", noFile, got)
		}
	})
}

// The twin: a Claude that is still starting draws its box after five seconds,
// with our text in it. The next message waits for that one.
func TestClaudeBox_ABoxThatComesLateKeepsTheMailWaiting(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.odd, s.ignores = true, 1 })
		s.send(boxNote)
		s.send("Then feed the hens again")
		s.ticks(5 * time.Second)
		if n := s.p.QueueLen(); n != 1 {
			t.Fatalf("%d waiting before the box is drawn, want 1", n)
		}
		s.set(func() { s.odd = false })
		s.ticks(4 * time.Second)
		if n := s.p.QueueLen(); n != 1 {
			t.Fatalf("%d waiting while our text stands in the box, want 1", n)
		}
		s.ticks(time.Minute)
		if got := s.sent(); got != boxNote+"|Then feed the hens again" {
			t.Fatalf("the agent got %q", got)
		}
	})
}

// With no Enter out the text does stand in the box, read or not.
func TestClaudeBox_WithNoEnterOutTheMailWaitsForTheBox(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.late = 3 * time.Second
		s.send(boxNote)
		s.send("Then feed the hens again")
		s.set(func() { s.odd = true })
		s.ticks(time.Minute)
		if n := s.p.QueueLen(); n != 1 || s.f.enters.Load() != 0 {
			t.Fatalf("%d waiting, %d Enters", n, s.f.enters.Load())
		}
	})
}

// People restart an agent exactly when something is stuck in it. A new pane
// whose box is empty is free within seconds, and the sender hears once.
func TestClaudeBox_AfterARestartAnEmptyBoxStopsNoMail(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 99
		first := s.send(boxNote)
		n := s.swapped(t)
		synctest.Wait()
		if v := n.send("Then feed the hens again"); v.Outcome != DeliveryHeld {
			t.Errorf("right after the restart: %+v", v)
		}
		n.ticks(30 * time.Second)
		if got := n.sent(); got != "Then feed the hens again" {
			t.Fatalf("within half a minute the new pane got %q", got)
		}
		oneLine(t, n, first, "may or may not have arrived")
	})
}

// Seen in the box and no Enter pressed: the draft can still come back with the
// session, so nobody is asked for a second copy.
func TestClaudeBox_ALostDraftIsNotAskedForAgain(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.late = 1600 * time.Millisecond
		first := s.send(boxNote)
		time.Sleep(time.Second)
		s.p.tendBoxText() // seen, and one look presses nothing
		n := s.swapped(t)
		synctest.Wait()
		n.ticks(30 * time.Second)
		oneLine(t, n, first, "eng2 ended with your text in its box; peek before you send it again")
	})
}

// The resumed session draws the kept draft after five seconds.
func TestClaudeBox_AKeptDraftIsSubmittedOnce(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 99
		s.send(boxNote)
		n := s.swapped(t)
		synctest.Wait()
		n.ticks(5 * time.Second)
		n.set(func() { n.box = boxNote })
		n.ticks(time.Minute)
		if n.got(boxNote) != 1 || n.f.enters.Load() != 1 || len(n.told()) != 0 {
			t.Fatalf("got it %d times with %d Enters", n.got(boxNote), n.f.enters.Load())
		}
	})
}

// A person's paste from a second window is typing. It never waits.
func TestClaudeBox_APersonsPasteNeverWaits(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.late = 3 * time.Second
		s.send(boxNote)
		s.send("Then feed the hens again")
		s.p.SendOperatorText("a person's own paste", false)
		if all, _, _ := s.f.stream(); !strings.Contains(all, "a person's own paste") || s.p.QueueLen() != 1 {
			t.Fatalf("the paste was not typed, %d waiting", s.p.QueueLen())
		}
	})
}

func (s *boxSeat) startedAgo(d time.Duration) {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	s.p.startedAt, s.p.startupSettled = time.Now().Add(-d), true
}

// SEEN LIVE: a waking Claude shows no box, ignores the blind Enter and draws
// the text later. Nothing may take the first message's place meanwhile.
func TestClaudeBox_AWakingClaudeKeepsItsFirstMessage(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.startedAgo(10 * time.Second)
		s.set(func() { s.odd, s.ignores = true, 1 })
		s.send(boxNote)
		s.send("Then feed the hens again")
		s.ticks(20 * time.Second)
		if n := s.p.QueueLen(); n != 1 {
			t.Fatalf("%d waiting with no box drawn yet, want 1", n)
		}
		s.set(func() { s.odd = false })
		s.ticks(time.Minute)
		if got := s.sent(); got != boxNote+"|Then feed the hens again" {
			t.Fatalf("the agent got %q", got)
		}
	})
}

// A screen that cannot be read is no screen without a box.
func TestClaudeBox_ALockedScreenLetsNoMailPass(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.startedAgo(time.Hour)
		s.set(func() { s.ignores = 99 })
		s.send(boxNote)
		s.p.sendMu.Lock()
		defer s.p.sendMu.Unlock()
		b := s.p.boxText
		s.p.emu.Lock()
		f := b.frame(s.p)
		s.p.emu.Unlock()
		if f.screen != nil {
			t.Fatal("the fixture read a locked screen")
		}
		for i := range 12 {
			s.p.noteBlind(b, f, time.Now().Add(time.Duration(i+1)*time.Second))
		}
		if !s.p.boxWaits.Load() {
			t.Fatal("ten seconds without a reading let the mail pass a text that stands in the box")
		}
	})
}

// SEEN on a real seat: the message that woke the agent and one that came while
// it started were typed by two loops, and the later one went in first.
func TestClaudeBox_TheMailThatWokeItGoesFirst(t *testing.T) {
	for name, late := range map[string]time.Duration{"drawn at once": 0, "drawn late": 4 * time.Second} {
		t.Run(name, func(t *testing.T) {
			claudeSeat(t, func(t *testing.T, s *boxSeat) {
				queued := func(text string) QueuedMessage {
					return waitingFrom(newMessage(text, "eng1", true), time.Now())
				}
				woke := []QueuedMessage{queued(boxNote), queued("Then feed the hens again")}
				s.p.typeInHand(woke)
				s.p.mu.Lock()
				s.p.messageQueue = []QueuedMessage{queued("Last, lock the garden gate")}
				s.p.mu.Unlock()
				s.p.drainModalQueue() // the tick, or the hold while it started
				if got := s.sent(); got != "" {
					t.Fatalf("the later message went in first: %q", got)
				}
				s.late = late
				newTestTUI(s.p).typeWakeMail(s.p, woke)
				s.ticks(5 * time.Second)
				s.set(func() { s.late = 0 })
				s.ticks(time.Minute)
				if got := s.sent(); got != boxNote+"|Then feed the hens again|Last, lock the garden gate" {
					t.Fatalf("the agent got %q", got)
				}
			})
		})
	}
}

const (
	wokeOne = boxNote
	wokeTwo = "Then feed the hens again"
	started = "Third, sweep the whole yard"
	direct  = "Last, lock the garden gate"
)

// wakeMail puts two messages into the wake's hand and one behind them, held
// while the agent started.
func (s *boxSeat) wakeMail() []QueuedMessage {
	queued := func(text string) QueuedMessage { return waitingFrom(newMessage(text, "eng1", true), time.Now()) }
	woke := []QueuedMessage{queued(wokeOne), queued(wokeTwo)}
	s.p.typeInHand(woke)
	s.p.mu.Lock()
	s.p.messageQueue = []QueuedMessage{queued(started)}
	s.p.mu.Unlock()
	return woke
}

func (s *boxSeat) waiting() string {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	var out []string
	for _, m := range s.p.messageQueue {
		out = append(out, m.Text)
	}
	return strings.Join(out, "|")
}

// A send that comes while the wake waits for quiet, or between two of its
// messages, does not go in before them.
func TestClaudeBox_ADirectSendDoesNotOvertakeTheWake(t *testing.T) {
	for _, when := range []string{"before the first", "between two"} {
		t.Run(when, func(t *testing.T) {
			claudeSeat(t, func(t *testing.T, s *boxSeat) {
				woke, app := s.wakeMail(), newTestTUI(s.p)
				var v SendVerdict
				if when == "before the first" {
					v = s.send(direct)
				}
				done := make(chan struct{})
				go func() { app.typeWakeMail(s.p, woke); close(done) }()
				if when == "between two" {
					for s.got(wokeOne) == 0 {
						time.Sleep(10 * time.Millisecond)
					}
					time.Sleep(queueDrainInterval / 2) // its send is over, the next has not begun
					v = s.send(direct)
				}
				if v.Outcome != DeliveryHeld || !strings.Contains(v.Reason, "waiting for earlier messages") {
					t.Errorf("answer %+v", v)
				}
				<-done
				s.ticks(time.Minute)
				if got := s.sent(); got != strings.Join([]string{wokeOne, wokeTwo, started, direct}, "|") {
					t.Fatalf("the agent got %q", got)
				}
			})
		})
	}
}

// A dialog at the wake: its mail waits in front of what came later, and is
// given up after ten minutes like all mail at a dialog.
func TestClaudeBox_ADialogAtTheWakeKeepsTheOrder(t *testing.T) {
	latch := func(s *boxSeat, open bool) {
		s.p.mu.Lock()
		s.p.dialogOpen = open
		s.p.mu.Unlock()
	}
	inOrder := strings.Join([]string{wokeOne, wokeTwo, started}, "|")
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		woke := s.wakeMail()
		latch(s, true)
		newTestTUI(s.p).typeWakeMail(s.p, woke)
		synctest.Wait() // the drain it starts meets the dialog and ends
		if got := s.waiting(); got != inOrder || s.p.wakeMailInHand() {
			t.Fatalf("waiting %q, in hand %v", got, s.p.wakeMailInHand())
		}
		latch(s, false)
		s.p.startModalDrain() // one at a time, as every trigger in the product
		s.ticks(time.Minute)
		if got := s.sent(); got != inOrder {
			t.Fatalf("the agent got %q", got)
		}
	})
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		woke := s.wakeMail()
		time.Sleep(5 * time.Minute) // it slept that long: the wait at the dialog is counted from the dialog
		latch(s, true)
		newTestTUI(s.p).typeWakeMail(s.p, woke)
		if n := s.p.resolveHeldMail(time.Now().Add(heldMessageDeadline - time.Second)); n != 0 {
			t.Fatalf("%d given up early", n)
		}
		if n := s.p.resolveHeldMail(time.Now().Add(heldMessageDeadline)); n != 2 {
			t.Fatalf("%d given up after ten minutes, want the wake's two", n)
		}
	})
	claudeSeat(t, func(t *testing.T, s *boxSeat) { // the dialog opened inside the send
		woke := s.wakeMail()
		s.p.enqueue(woke[0])
		s.p.wakeMailToFront(woke, true)
		if got := s.waiting(); got != inOrder {
			t.Fatalf("waiting %q", got)
		}
	})
}

// The text has just left the box and nothing drains yet: a new send waits
// behind the rest of the wake's mail.
func TestClaudeBox_NoSendSlipsInBehindAWakesText(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		woke := s.wakeMail()
		s.p.mu.Lock()
		s.p.modalDraining = true
		s.p.mu.Unlock()
		s.late = 4 * time.Second
		newTestTUI(s.p).typeWakeMail(s.p, woke)
		s.ticks(20 * time.Second)
		s.set(func() { s.late = 0 })
		if s.got(wokeOne) != 1 || s.p.boxText != nil || s.waiting() != wokeTwo+"|"+started {
			t.Fatalf("got %q, record %v, waiting %q", s.sent(), s.p.boxText, s.waiting())
		}
		if v := s.send(direct); v.Outcome != DeliveryHeld {
			t.Errorf("answer %+v", v)
		}
		s.p.mu.Lock()
		s.p.modalDraining = false
		s.p.mu.Unlock()
		s.p.drainModalQueue()
		s.ticks(time.Minute)
		if got := s.sent(); got != strings.Join([]string{wokeOne, wokeTwo, started, direct}, "|") {
			t.Fatalf("the agent got %q", got)
		}
	})
}

// The wake types all of its messages itself, also when others already wait
// behind them: sent back to a full queue, the next one would be refused.
func TestClaudeBox_TheWakeTypesItsOwnMailPastWhatWaits(t *testing.T) {
	for name, n := range map[string]int{"one waits": 1, "the queue is full": maxMessageQueue} {
		t.Run(name, func(t *testing.T) {
			claudeSeat(t, func(t *testing.T, s *boxSeat) {
				woke := s.wakeMail()
				s.p.mu.Lock()
				s.p.modalDraining = true // nothing else types
				s.p.messageQueue = nil
				for range n {
					m := waitingFrom(newMessage(direct, "eng6", true), time.Now())
					m.behindBox = true
					s.p.messageQueue = append(s.p.messageQueue, m)
				}
				s.p.mu.Unlock()
				newTestTUI(s.p).typeWakeMail(s.p, woke)
				if got := s.sent(); got != wokeOne+"|"+wokeTwo || s.p.QueueLen() != n {
					t.Fatalf("the agent got %q, %d waiting, want %d", got, s.p.QueueLen(), n)
				}
			})
		})
	}
}

// Mail that waits through do-not-disturb does not hold the one send that may
// break it.
func TestBoxText_UrgentIsNotHeldBehindMailInDoNotDisturb(t *testing.T) {
	eachSeat(t, []string{"codex", "agy", "claude"}, func(t *testing.T, s *boxSeat) {
		m := waitingFrom(newMessage(boxNote, "eng1", true), time.Now())
		m.behindBox = true
		s.p.mu.Lock()
		s.p.messageQueue = []QueuedMessage{m}
		s.p.dnd, s.p.dndSince = true, time.Now()
		s.p.mu.Unlock()
		s.set(func() { s.working = s.family != "claude" }) // there it is asked of a steer
		if v := s.resend(direct, "eng1", true, false); v.Outcome != DeliveryHeld || s.got(direct) != 0 {
			t.Fatalf("an agent's send: %+v", v)
		}
		if v := s.resend(wokeTwo, superPaneName, true, true); s.got(wokeTwo) != 1 {
			t.Fatalf("super's urgent send: %+v", v)
		}
		if n := s.p.QueueLen(); n != 2 {
			t.Fatalf("%d waiting, want the two", n)
		}
	})
}

// SEEN on a real seat: the same words to a sleeping Claude and again while it
// woke went in twice. The wake holds them in its hand, not on the queue.
func TestClaudeBox_TheWordsThatWokeItAreNotTypedTwice(t *testing.T) {
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		m := newMessage(boxNote, "eng1", true)
		s.p.beginSend(m)
		s.p.endSend(m, SendVerdict{Outcome: DeliveryHeld, Receipt: m.Receipt})
		woke := []QueuedMessage{waitingFrom(m, time.Now())}
		s.p.typeInHand(woke)
		again, joined := s.p.queueNew(boxNote, true, sendOrigin{From: "eng1"}, func(o sendOrigin) SendVerdict {
			return s.p.holdWhileStarting(boxNote, true, o)
		})
		if !joined || again.Receipt != m.Receipt {
			t.Errorf("while it starts: joined %v, %+v", joined, again)
		}
		if v := s.resend(boxNote, "eng1", true, false); v.Receipt != m.Receipt {
			t.Errorf("a direct send: %+v", v)
		}
		if other := s.resend(boxNote, "eng2", true, false); other.Receipt == m.Receipt || s.p.QueueLen() != 1 {
			t.Errorf("another sender's same words: %+v, %d waiting", other, s.p.QueueLen())
		}
		newTestTUI(s.p).typeWakeMail(s.p, woke)
		s.ticks(time.Minute)
		if s.got(boxNote) != 2 {
			t.Fatalf("the agent has it %d times, want eng1's once and eng2's once", s.got(boxNote))
		}
	})
}

// The automatic Enter compares without spaces, because a box can break a line at
// one. An Enter somebody asks for needs the text exactly: with one space changed
// it is another text.
func TestClaudeBox_AnEnterByHandNeedsEverySpace(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "claude")
		s.set(func() { s.ignores = 99 })
		s.send(boxNote)
		b := s.p.boxText
		if b == nil || !b.holdsByHand(s.p, b.frame(s.p)) {
			t.Fatal("our own text in the box is not known")
		}
		s.set(func() { s.box = strings.Replace(boxNote, " ", "  ", 1) })
		f := b.frame(s.p)
		if !b.claudeHolds(s.p, f) {
			t.Fatal("the fixture differs in more than a space")
		}
		if b.holdsByHand(s.p, f) {
			t.Fatal("a text with a changed space is taken for ours")
		}
	})
}

// SEEN LIVE: initech's start note went to a Claude four seconds old that had
// drawn no box. Its Enter was lost, the box came up empty, and the note stood in
// it a moment later, unsent, while later mail passed it.
func TestClaudeBox_AStartNoteBeforeTheBoxIsDrawn(t *testing.T) {
	note := "[from " + initechSender + "] " + BackgroundSessionNotice("claude-code", []string{"claude", "--continue"})
	claudeSeat(t, func(t *testing.T, s *boxSeat) {
		s.startedAgo(4 * time.Second)
		s.set(func() { s.odd, s.late = true, 6*time.Second })
		s.p.SendTextVerdictFrom(note, true, sendOrigin{From: initechSender})
		if n := s.f.enters.Load(); n != 1 {
			t.Fatalf("%d Enters into the undrawn box, want the lost one", n)
		}
		s.set(func() { s.odd, s.late = false, 0 })
		s.send("Then feed the hens again")
		s.ticks(3 * time.Second)
		if n := s.p.QueueLen(); n != 1 || s.sent() != "" {
			t.Fatalf("at the empty box: %d waiting, the agent has %q", n, s.sent())
		}
		s.ticks(time.Minute)
		if got := s.sent(); got != note+"|Then feed the hens again" {
			t.Fatalf("the agent got %q", got)
		}
		if n := s.f.enters.Load(); n != 3 {
			t.Errorf("%d Enters, want the lost one and one for each", n)
		}
	})
}
