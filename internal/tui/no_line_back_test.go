package tui

import (
	"net"
	"strings"
	"testing"
	"time"
)

// heldShapes are the places that write an answer which says "held". Claude at a
// dialog is "deferred", which promises no line.
var heldShapes = map[string]struct {
	seat    func(s *boxSeat)
	twice   bool // the same words were sent before
	running bool // and that send is still on its way
	but     string
}{
	"at a dialog":          {seat: func(s *boxSeat) { s.p.dialogOpen = true }, but: "claude"},
	"behind an older text": {seat: func(s *boxSeat) { s.ignores = 99; s.send("Then feed the hens again") }},
	"in do-not-disturb":    {seat: func(s *boxSeat) { s.p.dnd = true }},
	"in the box":           {seat: func(s *boxSeat) { s.ignores = 99 }},
	"typed, not seen":      {seat: func(s *boxSeat) { s.late = 3 * time.Second }},
	"in the box, again":    {seat: func(s *boxSeat) { s.ignores = 99 }, twice: true},
	"already waits":        {seat: func(s *boxSeat) { s.p.dnd = true }, twice: true},
	"on its way":           {seat: func(s *boxSeat) { s.ignores = 99 }, twice: true, running: true},
}

// A sender on another machine, and any sender of a serve daemon, hears nothing of a
// late end. Its answer says so instead of promising a line, and is the same
// otherwise. A sender with a window of its own keeps the promise.
func TestNoLineBack_EveryHeldAnswerOfAServe(t *testing.T) {
	for name, tc := range heldShapes {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				if s.family == tc.but {
					return
				}
				answer := func(send func(*Pane, string, bool, sendOrigin) ControlResp, s *boxSeat) (words, id string) {
					ask := func() ControlResp { return send(s.p, boxNote, true, sendOrigin{From: "eng9"}) }
					tc.seat(s)
					switch {
					case tc.running:
						done := make(chan struct{})
						go func() { defer close(done); ask() }()
						defer func() { <-done }()
						time.Sleep(200 * time.Millisecond)
					case tc.twice:
						ask()
					}
					r := ask()
					if !r.OK || r.Delivery != DeliveryHeld {
						t.Fatalf("answered %+v, want held", r)
					}
					return SplitReceipt(r.Data)
				}
				here, _ := answer(verdictSend, newBoxSeat(t, s.family))
				away, id := answer(servedSend, s)
				if tc.running != strings.Contains(here, "is on its way") || (name == "already waits") != strings.Contains(here, "already waits") {
					t.Fatalf("another answer than meant: %q", here)
				}
				before, _, waits := strings.Cut(here, ". "+hearsOnly)
				if !waits {
					var typed bool
					if before, _, typed = strings.Cut(here, tellsOnly); !typed {
						t.Fatalf("the window promises nothing: %q", here)
					}
				}
				if want := before + ". " + noLine; away != want || id == "" {
					t.Errorf("a serve answers\n%q, receipt %q, want\n%q", away, id, want)
				}
			})
		})
	}
}

// The eighth place: a pane that still starts.
func TestNoLineBack_StillStarting(t *testing.T) {
	bootingClock(t)
	for _, serve := range []bool{true, false} {
		p, _ := startingPane(t, "eng1")
		words := p.holdWhileStarting("held", true, sendOrigin{From: "eng9"}).Reason
		if serve {
			words = servedSend(p, "held too", true, sendOrigin{From: "eng9"}).Data
		}
		if !strings.Contains(words, "still starting") || strings.Contains(words, hearsOnly) == serve || strings.Contains(words, noLine) != serve {
			t.Errorf("serve %v: %q", serve, words)
		}
	}
}

// The ways a sender asks, each through its own entry.
func TestNoLineBack_EveryWayIn(t *testing.T) {
	check := func(t *testing.T, words string, promised bool) {
		t.Helper()
		if strings.Contains(words, hearsOnly) != promised || strings.Contains(words, noLine) == promised {
			t.Errorf("answered %q, a line promised: want %v", words, promised)
		}
	}
	for _, serve := range []bool{true, false} {
		name := map[bool]string{true: "over the control stream, from another machine", false: "over the control stream, from a second window"}[serve]
		t.Run(name, func(t *testing.T) {
			d, p, client, server := ei8lServe(t)
			p.agentType, d.serve = "codex", serve
			check(t, ei8lSend(t, d, client, server).Data, !serve)
		})
	}
	for _, serve := range []bool{true, false} {
		name := map[bool]string{true: "two agents of one serve", false: "two agents of one window"}[serve]
		t.Run(name, func(t *testing.T) {
			d, p, _, _ := ei8lServe(t)
			p.agentType, d.serve = "codex", serve
			v := i35wIPC(t, func(conn net.Conn) {
				d.HandleSend(conn, IPCRequest{Action: "send", Target: p.Name(), Text: "held", Enter: true, From: "eng9"})
			})
			check(t, v.Data, !serve)
		})
	}
	t.Run("from a serve to an agent of this window", func(t *testing.T) {
		_, p, _, _ := ei8lServe(t)
		p.agentType = "codex"
		pm := &peerManager{onForwardSend: func(_, text string, enter bool, o sendOrigin) (SendVerdict, error) {
			return p.SendTextVerdictFrom(text, enter, o), nil
		}}
		check(t, pm.answerForwardSend("workbench", ControlResp{Action: "forward_send", Target: p.Name(), Text: "held", Enter: true, From: "eng9"}).Data, false)
	})
}
