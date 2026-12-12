package tui

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A resumed Codex can echo the paste well before it displays the turn.
// Use the real suspension queue and a PTY on the bubble clock so the test
// controls exactly which screen the sender sees at each decision.
const (
	wakeBody  = "Remember this word for the next question"
	wakeBox   = "› Ask Codex to do anything"
	wakeDraft = "› Remember this word for the\r\n  next question"
	wakeTurn  = wakeDraft + "\r\n\r\n" + wakeBox
)

type slowWake struct {
	*spawnPty
	app             *TUI
	p               *Pane
	id              string
	start, paste    time.Time
	enters          []time.Time
	input           strings.Builder
	block           chan struct{}
	noEcho, loading bool
}

func (s *slowWake) paint(box string) {
	s.p.emu.Write([]byte("\x1b[2J\x1b[H• Earlier reply\r\n\r\n" + box + "\r\n\r\n"))
}

func (s *slowWake) Write(b []byte) (int, error) {
	s.input.Write(b)
	switch string(b) {
	case string(bracketedBody(wakeBody)):
		s.paste = time.Now()
		if s.block != nil {
			<-s.block
		}
		if !s.noEcho {
			s.paint(wakeDraft)
		}
	case "\r":
		s.enters = append(s.enters, time.Now())
	}
	return len(b), nil
}

func (s *slowWake) setup(t *testing.T, startup time.Duration) *Pane {
	t.Helper()
	cfg := PaneConfig{Name: "seat", AgentType: "codex", Command: []string{"codex"}, Dir: t.TempDir()}
	old := NewParkedPane(cfg, 12, 32)
	old.startedAt = time.Now()
	s.app = newTestTUI(old)
	s.app.agentEvents = make(chan AgentEvent, 32)
	s.app.codexLookup = func(context.Context, PaneConfig, string) (string, error) {
		return "00000000-0000-4000-8000-000000000001", nil
	}
	s.app.paneSpawner = func(c PaneConfig, rows, cols int) (*Pane, error) {
		if !containsArg(c.Command, "resume") {
			t.Fatal("expected a resumed conversation")
		}
		r, w := io.Pipe()
		s.spawnPty = &spawnPty{r: r, w: w}
		s.p = NewParkedPane(c, rows, cols)
		s.p.alive, s.p.suspended, s.p.ptmx, s.p.activity = true, false, s, StateIdle
		time.AfterFunc(startup, func() { _, _ = w.Write([]byte("• Earlier reply\r\n\r\n" + wakeBox + "\r\n\r\n")) })
		if s.loading {
			time.AfterFunc(175*time.Millisecond, func() { s.paint("Booting MCP server\r\n\r\n" + wakeBox) })
			time.AfterFunc(475*time.Millisecond, func() { s.paint(wakeBox) })
		}
		return s.p, nil
	}
	s.start = time.Now()
	return old
}

func (s *slowWake) send(t *testing.T, startup time.Duration) {
	t.Helper()
	s.setup(t, startup)
	conn := &dispatchConn{}
	s.app.handleIPCSend(conn, IPCRequest{Target: "seat", Text: wakeBody, From: "owner", Enter: true})
	resp := decodeDispatchResponse(t, conn)
	_, s.id = SplitReceipt(resp.Data)
	if !resp.OK || resp.Delivery != DeliveryHeld || s.id == "" {
		t.Fatalf("initial send: %+v", resp)
	}
	synctest.Wait()
}

func (s *slowWake) finish(t *testing.T, state, line string, enters int) time.Time {
	t.Helper()
	var report AgentEvent
	for report.ToSender == "" {
		report = <-s.app.agentEvents
	}
	synctest.Wait()
	rc := s.p.book().state("seat", s.id)
	if rc.State != state || !strings.Contains(report.ToSender, line) || report.ToSender != report.Detail || report.From != "owner" {
		t.Errorf("receipt=%+v, report=%+v, want %s / %q", rc, report, state, line)
	}
	for len(s.app.agentEvents) > 0 {
		if ev := <-s.app.agentEvents; ev.ToSender != "" {
			t.Errorf("duplicate report %+v", ev)
		}
	}
	if len(s.enters) != enters || strings.Count(s.input.String(), string(bracketedBody(wakeBody))) != 1 {
		t.Errorf("input %q, want one paste and %d Enters", s.input.String(), enters)
	}
	if len(s.enters) > 1 && s.enters[1].Sub(s.enters[0]) != 10*time.Second {
		t.Errorf("retry after %v", s.enters[1].Sub(s.enters[0]))
	}
	return report.Time
}

func TestCodexWakeWaitsForReadyBox(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := &slowWake{loading: true}
		s.send(t, 0)
		defer s.p.Close()
		if elapsed := s.paste.Sub(s.start); elapsed < 975*time.Millisecond || elapsed > 1050*time.Millisecond {
			t.Errorf("paste after %v, want a stable empty box following loading", elapsed)
		}
		s.paint(wakeTurn)
		s.finish(t, ReceiptTyped, "delivered to seat", 1)
	})
}

func TestCodexWakeLateSubmit(t *testing.T) {
	for _, delay := range []time.Duration{0, 2200 * time.Millisecond, 2900 * time.Millisecond, 9 * time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				s := &slowWake{}
				s.send(t, 0)
				defer s.p.Close()
				if len(s.enters) != 1 {
					t.Fatalf("before proof got %q", s.input.String())
				}
				time.AfterFunc(delay, func() { s.paint(wakeTurn) })
				at := s.finish(t, ReceiptTyped, "delivered to seat", 1)
				if elapsed := at.Sub(s.enters[0]); elapsed < delay || elapsed > delay+2*composerEchoPoll {
					t.Errorf("proof at %v, answered at %v", delay, elapsed)
				}
			})
		})
	}
	for _, tc := range []struct{ name, box string }{
		{"unchanged", wakeDraft}, {"empty", wakeBox}, {"foreign", "› a different draft"},
		{"dialog", "› 1. Trust and continue\r\n\r\n  enter continue · esc back"},
		{"busy", "• Working (1s)\r\n\r\n" + wakeDraft},
		{"one frame", wakeBox}, {"repaint after retry", wakeDraft}, {"no echo", ""}, {"short budget", wakeDraft}, {"partial retry", wakeDraft},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				s := &slowWake{noEcho: tc.name == "no echo"}
				var startup time.Duration
				if tc.name == "short budget" {
					startup = 27 * time.Second
				} else if tc.name == "partial retry" {
					startup = 19 * time.Second // less than a second remains after confirmation
				}
				s.send(t, startup)
				defer s.p.Close()
				if s.noEcho {
					s.finish(t, ReceiptUnconfirmed, "may or may not", 0)
					return
				}
				s.paint(tc.box)
				if tc.name == "busy" && !s.p.readAgentFrame().busy {
					t.Fatal("working row not visible")
				}
				want, state, line := 1, ReceiptUnconfirmed, "may or may not"
				switch tc.name {
				case "unchanged":
					want, state, line = 2, ReceiptDropped, "not submitted: your text is in seat's box"
				case "one frame":
					time.AfterFunc(10*time.Second-time.Millisecond, func() { s.paint(wakeDraft) })
				case "repaint after retry":
					want = 2
					time.AfterFunc(10500*time.Millisecond, func() { s.paint(wakeBox) })
					time.AfterFunc(11*time.Second-time.Millisecond, func() { s.paint(wakeDraft) })
				}
				at := s.finish(t, state, line, want)
				if (tc.name == "short budget" || tc.name == "partial retry") && at.Sub(s.start) > 30*time.Second {
					t.Errorf("startup wait %v", at.Sub(s.start))
				}
				if tc.name == "empty" && at.Sub(s.enters[0]) != 10*time.Second {
					t.Errorf("empty screen answered at %v", at.Sub(s.enters[0]))
				}
			})
		})
	}
}

func TestCodexWakeWithdrawalWaitsOnlyForWrite(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := &slowWake{block: make(chan struct{})}
		s.send(t, 0)
		defer s.p.Close()
		answer := make(chan IPCResponse, 1)
		go func() { answer <- s.p.receiptReply(s.id, "owner") }()
		synctest.Wait()
		if len(answer) != 0 {
			t.Error("withdrawal answered before the write")
		}
		close(s.block)
		synctest.Wait()
		if len(answer) != 1 {
			t.Error("withdrawal still waiting after the write")
		}
		<-time.After(500 * time.Millisecond) // bubble clock, during confirmation
		at := time.Now()
		if v := s.p.receiptReply(s.id, "other"); !strings.Contains(v.Error, "another sender") {
			t.Errorf("other sender: %+v", v)
		}
		for _, v := range []IPCResponse{s.p.receiptReply(s.id, "owner"), <-answer} {
			if v.OK || !strings.Contains(v.Error, "already typed, cannot withdraw") {
				t.Errorf("withdrawal: %+v", v)
			}
		}
		if time.Since(at) != 0 || ended(s.p.book().state("seat", s.id).State) {
			t.Error("withdrawal waited for or ended proof")
		}
		s.paint(wakeTurn)
		s.finish(t, ReceiptTyped, "delivered to seat", 1)
	})
}

func TestCodexWakeOperatorEditVetoesRetry(t *testing.T) {
	for _, when := range []string{"held", "during proof"} {
		t.Run(when, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				s := &slowWake{}
				if when == "held" {
					s.block = make(chan struct{})
				}
				s.send(t, 0)
				defer s.p.Close()
				if when == "during proof" {
					<-time.After(3 * time.Second)
				}
				s.p.operatorInput(operatorItem{raw: []byte("x"), typing: true})
				if s.block != nil {
					close(s.block)
				}
				synctest.Wait()
				if !strings.HasSuffix(s.input.String(), "\rx") {
					t.Errorf("key delayed or overtook Enter: %q", s.input.String())
				}
				// A matching turn after an operator edit is no longer
				// evidence that this send submitted the message.
				s.paint(wakeTurn)
				s.finish(t, ReceiptUnconfirmed, "may or may not", 1)
			})
		})
	}
}

func TestCodexWakeControlCutsProof(t *testing.T) {
	for _, action := range []string{"stop", "interrupt", "hard", "suspend", "restart", "keystroke", "terminal", "other rig", "agent key", "closing", "close", "shutdown"} {
		for _, screen := range []string{"draft", "turn"} {
			t.Run(action+"/"+screen, func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					s := &slowWake{}
					s.send(t, 0)
					defer s.p.Close()
					// One positive sample just before the command. Its final
					// read must supply the second, not wait another poll.
					<-time.After(2925 * time.Millisecond)
					if screen == "turn" {
						s.paint(wakeTurn)
					}
					<-time.After(50 * time.Millisecond)
					at := time.Now()
					conn := &dispatchConn{}
					req := IPCRequest{Target: "seat"}
					switch action {
					case "stop":
						s.app.handleIPCStop(conn, req)
					case "interrupt", "hard":
						if action == "hard" {
							req.Text = "hard"
						}
						s.app.handleIPCInterrupt(conn, req)
					case "suspend":
						if err := s.app.suspendAgent("seat"); err != nil {
							t.Fatal(err)
						}
					case "restart":
						// Stop at the spawn, after the old pane released its lock.
						s.app.paneSpawner = func(PaneConfig, int, int) (*Pane, error) {
							return nil, io.EOF
						}
						if _, err := s.app.restartOffMain(s.p, 0, s.p.cfg); err == nil || !strings.Contains(err.Error(), "EOF") {
							t.Fatalf("restart did not reach spawn: %v", err)
						}
					case "agent key":
						// The command must run its safety check, never submit
						// a draft whose outcome we have yet to confirm.
						if v := keystrokeSequence(s.p, []string{"enter"}, sendOrigin{From: "other"}); v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "input box") {
							t.Errorf("agent key: %+v", v)
						}
					case "keystroke":
						if v := keystrokeSequence(s.p, []string{"esc"}, sendOrigin{From: operatorSender}); v.Outcome != DeliveryDelivered {
							t.Errorf("key: %+v", v)
						}
					case "terminal", "other rig":
						s.app.keystrokeIdentify = keyWalk(walkOrphan, "eng1")
						req.From, req.Keys = outsideSender, []string{"esc"}
						if action == "other rig" {
							s.app.keystrokeIdentify = keyWalk(walkOtherInitech, "eng1")
							req.From, req.PaneKey = "eng1", "foreign-fixture"
						}
						v := keyCall(t, s.app, req)
						if !v.OK || v.Delivery != DeliveryDelivered || !strings.HasSuffix(s.input.String(), "\x1b") {
							t.Errorf("outside key: %+v, input %q", v, s.input.String())
						}
					case "closing":
						// Signal before teardown takes sendMu. A blocked
						// mutex would prevent the bubble clock advancing.
						s.p.markClosing()
					case "close":
						s.p.Close()
					case "shutdown":
						s.app.requestQuit()
					}
					if action == "stop" || action == "interrupt" || action == "hard" {
						if v := decodeDispatchResponse(t, conn); !v.OK {
							t.Errorf("command: %+v", v)
						}
					}
					state, line := ReceiptUnconfirmed, "seat was interrupted before initech could confirm"
					if screen == "turn" {
						state, line = ReceiptTyped, "delivered to seat"
					}
					if end := s.finish(t, state, line, 1); !end.Equal(at) || time.Since(at) != 0 {
						t.Errorf("command at %v, report %v, returned %v", at, end, time.Now())
					}
				})
			})
		}
	}
}

// In a clock bubble, start through the same entry points the command and
// the stagger use. The first box appears before the loading repaint.
func (s *slowWake) launch(t *testing.T, path string) {
	t.Helper()
	s.loading = true
	old := s.setup(t, 0)
	var resp IPCResponse
	switch path {
	case "rig":
		old.startedAt = time.Time{}
		s.app.startPlannedPanes([]*Pane{old}, startupSpawnPlan([]PaneConfig{old.cfg}, nil, startupLiveBatch))
		for ev := range s.app.agentEvents {
			if ev.Type == EventAgentResumed {
				break
			}
		}
		resp.OK = true
	case "resume":
		resp = wakeCommand(t, s.app, old.name)
	default:
		if path == "held" {
			old.EnqueueMessageFrom(wakeBody, true, "owner")
			s.id = old.messageQueue[0].Receipt
		}
		conn := &dispatchConn{}
		s.app.handleIPCRestart(conn, IPCRequest{Target: old.name})
		resp = decodeDispatchResponse(t, conn)
	}
	if !resp.OK || s.p == nil {
		t.Fatalf("start: %+v", resp)
	}
	t.Cleanup(s.p.Close)
	synctest.Wait()
	if elapsed := time.Since(s.start); elapsed < 975*time.Millisecond || elapsed > 1050*time.Millisecond {
		t.Errorf("launched after %v, want a settled box after the loading repaint", elapsed)
	}
}

// Simulate a composer that empties after submission, but only paints the
// matching turn after the ordinary confirmation window has ended.
func (s *slowWake) direct(t *testing.T, proofAfter time.Duration) (IPCResponse, time.Duration) {
	t.Helper()
	s.paint(wakeBox)
	s.input.Reset()
	s.enters = nil
	// Repaint between polls so the emulator lock cannot add a read retry
	// to the exact virtual-time assertions below.
	time.AfterFunc(525*time.Millisecond, func() { s.paint(wakeBox) })
	if proofAfter > 0 {
		timer := time.AfterFunc(proofAfter, func() { s.paint(wakeTurn) })
		defer timer.Stop()
	}
	conn := &dispatchConn{}
	s.app.handleIPCSend(conn, IPCRequest{Target: "seat", Text: wakeBody, Enter: true, From: "owner"})
	synctest.Wait()
	if got := s.input.String(); got != string(bracketedBody(wakeBody))+"\r" || len(s.enters) != 1 {
		t.Fatalf("want one paste and one Enter, got %q", got)
	}
	if s.p.cutWakeProof() {
		t.Error("finished send still owns the wake proof")
	}
	return decodeDispatchResponse(t, conn), time.Since(s.enters[0])
}

func TestCodexFirstSendAfterStart(t *testing.T) {
	for _, path := range []string{"restart", "rig", "resume"} {
		t.Run(path, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				s := &slowWake{}
				s.launch(t, path)
				if r, d := s.direct(t, 9*time.Second); !r.OK || r.Delivery != DeliveryDelivered || d < 9*time.Second || d > 9*time.Second+2*composerEchoPoll {
					t.Errorf("first send after %s: %+v after %v", path, r, d)
				}
				if r, d := s.direct(t, 0); r.Delivery != DeliveryUnconfirmed || d != submitConfirmWindow {
					t.Errorf("second send: %+v after %v", r, d)
				}
			})
		})
	}
}

func TestCodexFirstSendBound(t *testing.T) {
	for _, tc := range []struct {
		name     string
		at, want time.Duration
	}{
		{"no proof", 0, 10 * time.Second},
		{"remaining startup", 27 * time.Second, 3 * time.Second},
		{"expired", 31 * time.Second, time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				s := &slowWake{}
				s.launch(t, "restart")
				if tc.at != 0 {
					<-time.After(time.Until(s.start.Add(tc.at)))
				}
				if r, d := s.direct(t, 0); r.Delivery != DeliveryUnconfirmed || d != tc.want {
					t.Errorf("no proof: %+v after %v, want %v", r, d, tc.want)
				}
			})
		})
	}
}

func TestCodexFirstSendCarriedByRestart(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := &slowWake{}
		s.launch(t, "held")
		s.p.maybeDrainModalQueue()
		synctest.Wait()
		time.AfterFunc(2900*time.Millisecond, func() { s.paint(wakeTurn) })
		s.finish(t, ReceiptTyped, "delivered to seat", 1)
		if r, d := s.direct(t, 0); r.Delivery != DeliveryUnconfirmed || d != submitConfirmWindow {
			t.Errorf("after carried message: %+v after %v", r, d)
		}
	})
}

func TestCodexFirstSendInterrupted(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := &slowWake{}
		s.launch(t, "restart")
		time.AfterFunc(3*time.Second, func() { s.p.cutWakeProof() })
		r, elapsed := s.direct(t, 0)
		if r.Delivery != DeliveryUnconfirmed || !strings.Contains(r.Data, "was interrupted") || elapsed != 3*time.Second {
			t.Errorf("interrupted send: %+v after %v", r, elapsed)
		}
	})
}

func TestCodexFirstSendIgnoresDraftAndClear(t *testing.T) {
	for _, mode := range []string{"draft", "clear"} {
		t.Run(mode, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				s := &slowWake{}
				s.launch(t, "restart")
				req := IPCRequest{Target: "seat", Text: wakeBody}
				want := DeliveryDelivered
				if mode == "clear" {
					req = clearRequest(t, "seat")
					// This stand-in does not echo a slash command.
					want = DeliveryUnconfirmed
				}
				conn := &dispatchConn{}
				s.app.handleIPCSend(conn, req)
				if r := decodeDispatchResponse(t, conn); r.Delivery != want || len(s.enters) != 0 {
					t.Fatalf("%s: %+v input %q", mode, r, s.input.String())
				}
				if r, _ := s.direct(t, 2900*time.Millisecond); r.Delivery != DeliveryDelivered {
					t.Errorf("%s consumed the first submission: %+v", mode, r)
				}
			})
		})
	}
}
