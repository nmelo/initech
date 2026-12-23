package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Mail that is given up tells its sender, once. A sender with no pane here,
// the app and a terminal among them, is told through super. A watch tells of
// its own line, and nothing goes into the pane that failed.
func TestHeldMail_GivenUpTellsItsSenderOnce(t *testing.T) {
	const said = "your message to eng2 (receipt R1) was not delivered, nothing was typed: a dialog stayed open past 10m0s"
	for _, tc := range []struct {
		name, from, pane string
		watch            []string
		want             string
	}{
		{"an agent here", "eng1", "eng2", nil, "eng1|initech|[from initech] " + said},
		{"an agent that is gone", "eng9", "eng2", nil, "super|initech|[from initech] for eng9: " + said},
		{"the app", operatorSender, "eng2", nil, "super|initech|[from initech] for the operator: " + said},
		{"a terminal", outsideSender, "eng2", nil, "super|initech|[from initech] for a sender outside the rig: " + said},
		{"no name", "", "eng2", nil, "super|initech|[from initech] for an unnamed sender: " + said},
		{"a watch's line", initechSender, "eng2", []string{"w1"}, ""},
		{"to super itself", "eng9", "super", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				r := recordInitechLines(t)
				events := make(chan AgentEvent, 4)
				p := testPane(tc.pane)
				p.eventCh, p.alive, p.receipts = events, true, newReceiptBook()
				now := time.Now()
				p.messageQueue = []QueuedMessage{{Message: &Message{Text: "Mend the fence", Enter: true, From: tc.from, Receipt: "R1", WatchIDs: tc.watch, Arrived: now}, HeldForDialog: true, Since: now}}
				if n := p.resolveHeldMail(now.Add(heldMessageDeadline)); n != 1 {
					t.Fatalf("given up %d", n)
				}
				others := []*Pane{p}
				for _, name := range []string{"eng1", "super"} {
					if name != tc.pane {
						others = append(others, testPane(name))
					}
				}
				tui := newTestTUI(others...)
				for len(events) > 0 {
					tui.handleAgentEvent(<-events)
				}
				if tc.want != "" {
					select {
					case <-r.seen:
					case <-time.After(5 * time.Second):
						t.Fatal("nobody is told")
					}
				}
				synctest.Wait() // a line that must not come would be here by now
				if got := strings.Join(r.all(), "\n"); got != tc.want {
					t.Fatalf("told %q, want %q", got, tc.want)
				}
			})
		})
	}
}
