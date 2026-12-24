package tui

import (
	"strings"
	"testing"
	"time"
)

// cutHead is the row above a working Codex's box in a pane too narrow for the
// timer.
const cutHead = "• Mending the fence and painting the g…"

// A narrow pane cuts the timer of a working Codex, so nothing tells work from
// rest. A send is held, not refused, and goes in by itself after the turn, also
// a long one. Nothing is typed before.
func TestNarrowCodex_ASendWaitsForTheTurnsEnd(t *testing.T) {
	for _, urgent := range []bool{false, true} {
		sendBubble(t, func(t *testing.T) {
			s := newBoxSeat(t, "codex")
			s.set(func() { s.head = cutHead })
			v := s.p.SendTextVerdictFrom(boxNote, true, sendOrigin{From: "super", Waiting: true, Urgent: urgent})
			if v.Outcome != DeliveryHeld || !strings.Contains(v.Reason, "its input box cannot be read just now") {
				t.Fatalf("urgent %v: %+v", urgent, v)
			}
			app := newTestTUI(s.p)
			run := func(d time.Duration) {
				for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(time.Second) {
					s.draw() // a working Codex moves its screen all the time
					app.modalMaintenance(time.Now())
				}
			}
			run(30 * time.Minute)
			if all, _, _ := s.f.stream(); strings.Contains(all, boxNote) || s.p.QueueLen() != 1 || len(s.told()) != 0 {
				t.Fatalf("urgent %v: during the turn: %d waiting, typed %q", urgent, s.p.QueueLen(), all)
			}
			s.set(func() { s.head = "" })
			run(10 * time.Second)
			if s.got(boxNote) != 1 || s.p.QueueLen() != 0 || len(s.told()) != 0 {
				t.Fatalf("urgent %v: after the turn: in %d times, %d waiting", urgent, s.got(boxNote), s.p.QueueLen())
			}
		})
	}
}

// The same row at rest is the end of an answer. It proves no free box, so nothing
// is typed, but the mail does not wait for good either: its sender hears.
func TestNarrowCodex_AnAnswerThatEndsInDotsKeepsNoMailForGood(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.set(func() { s.head = "• The rest is up to you, as always…" })
		if v := s.p.SendTextVerdictFrom(boxNote, true, sendOrigin{From: "eng1", Waiting: true}); v.Outcome != DeliveryHeld {
			t.Fatalf("%+v", v)
		}
		app := newTestTUI(s.p)
		run := func(d time.Duration) {
			for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(time.Second) {
				app.modalMaintenance(time.Now())
			}
		}
		run(emptyBoxHoldBound)
		if s.p.QueueLen() != 1 {
			t.Fatal("ended before its time")
		}
		run(codexStillAfter + 5*time.Second)
		if told := s.told(); s.got(boxNote) != 0 || s.p.QueueLen() != 0 || len(told) != 1 {
			t.Fatalf("in %d times, %d waiting, told %+v", s.got(boxNote), s.p.QueueLen(), told)
		}
	})
}

// What a working Codex quotes above a cut timer is no question, so its waiting
// mail is not ended as if a dialog stayed open.
func TestNarrowCodex_AQuotedQuestionAboveACutTimer(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.set(func() { s.head = cutHead })
		rows := append(append([]string{}, quotedQuestion...), strings.Split(s.screen(), "\n")...)
		if f := s.p.agentFrameFrom(rows); !f.codexCut || !screenShowsModal(rows) {
			t.Fatalf("the fixture is no cut timer under a quoted question: %+v", f)
		}
		if s.p.asksOnScreen(rows) {
			t.Error("the quoted question is taken for an open one")
		}
		s.p.noteBoxWait(rows, time.Now())
		s.p.noteDialogWait(rows, time.Now())
		if !s.p.boxWaitSince.IsZero() || !s.p.dialogSince.IsZero() {
			t.Error("a clock runs that would end its mail during the turn")
		}
	})
}

// agy at work shows its task panel in place of the box. A send waits for it the
// same way.
func TestNarrowCodex_AWorkingAgyWithNoBoxHoldsTheSend(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "agy")
		s.f.paint("  Mending the fence\n\n  1 task(s) running")
		s.p.writes.Add(1)
		if f := s.p.readAgentFrame(); !f.busy || f.box || f.dialog {
			t.Fatalf("the fixture is no working agy without a box: %+v", f)
		}
		v := s.p.SendTextVerdictFrom(boxNote, true, sendOrigin{From: "eng1", Waiting: true})
		if all, _, _ := s.f.stream(); v.Outcome != DeliveryHeld || strings.Contains(all, boxNote) {
			t.Fatalf("%+v, typed %q", v, all)
		}
		app := newTestTUI(s.p)
		for range 10 {
			s.draw() // the box is back
			app.modalMaintenance(time.Now())
			time.Sleep(time.Second)
		}
		if s.got(boxNote) != 1 || s.p.QueueLen() != 0 {
			t.Fatalf("in %d times, %d waiting", s.got(boxNote), s.p.QueueLen())
		}
	})
}
