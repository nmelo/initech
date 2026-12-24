package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// An idle agent that quoted a question asks nothing: the tick types its waiting
// mail, and the Agents overlay does not list it. At a real question the mail
// waits and the agent is listed.
func TestQuotedQuestion_TheTickTypesMailAndListsNobody(t *testing.T) {
	real := realQuestions(t)
	for _, quoted := range []bool{true, false} {
		name := map[bool]string{true: "quoted", false: "real"}[quoted]
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				if s.family == "claude" {
					return // no reader: its live region is known (modal_region_test.go)
				}
				screen := strings.Join(real[s.family], "\n")
				if quoted {
					screen = strings.Join(quotedQuestion, "\n") + "\n" + s.screen()
				}
				s.f.paint(screen)
				s.p.writes.Add(1)
				if rows := emuRowsBlocking(s.p.emu); !screenShowsModal(rows) && quoted {
					t.Fatalf("the fixture has no words of a question:\n%s", strings.Join(rows, "\n"))
				}
				s.p.mu.Lock()
				s.p.messageQueue = []QueuedMessage{waitingFrom(newMessage(boxNote, "owner", true), time.Now())}
				s.p.mu.Unlock()
				app := newTestTUI(s.p)
				for range 3 {
					app.modalMaintenance(time.Now())
					if s.p.attentionScreen() == quoted {
						t.Fatalf("listed as asking: %v", quoted)
					}
					time.Sleep(2 * time.Second)
					synctest.Wait()
				}
				if want := map[bool]int{true: 1, false: 0}[quoted]; s.got(boxNote) != want || s.p.QueueLen() != 1-want {
					t.Fatalf("typed %d times, %d waiting", s.got(boxNote), s.p.QueueLen())
				}
			})
		})
	}
}

// The latch of a declared dialog counts as seen only when the agent shows one.
func TestQuotedQuestion_ItCorroboratesNoLatch(t *testing.T) {
	real := realQuestions(t)
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		if s.family == "claude" {
			return
		}
		seen := func(screen string) bool {
			s.p.mu.Lock()
			s.p.dialogOpen, s.p.dialogCorroborated = true, false
			s.p.mu.Unlock()
			s.f.paint(screen)
			s.p.writes.Add(1)
			time.Sleep(2 * time.Second)
			newTestTUI(s.p).modalMaintenance(time.Now())
			s.p.mu.Lock()
			defer s.p.mu.Unlock()
			return s.p.dialogCorroborated
		}
		if seen(strings.Join(quotedQuestion, "\n") + "\n" + s.screen()) {
			t.Error("a quoted question counts as the dialog")
		}
		if !seen(strings.Join(real[s.family], "\n")) {
			t.Error("the real question does not count as the dialog")
		}
	})
}
