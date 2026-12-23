package tui

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Replay Codex 0.177.3 at its actual width, including both ways it paints
// the box. The working draft has "tab to queue message" under it.
func TestCodexComposerSend(t *testing.T) {
	for _, tc := range []struct {
		kind string
		cols int
	}{{"standard", 120}, {"standard", 60}, {"custom", 120}, {"custom", 60}, {"custom", 34}} {
		base := fmt.Sprintf("codex-0177-%s-%d-", tc.kind, tc.cols)
		for _, stage := range []string{"idle", "working", "occupied"} {
			t.Run(base+stage, func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					msg := "Run this shell command, then reply with the single word done: sleep 50"
					screen, draft := "idle", "idle-draft"
					state, verdict := StateIdle, DeliveryDelivered
					switch stage {
					case "working":
						msg, screen, draft = "a line typed while it works", "working", "working-draft"
						state, verdict = StateRunning, DeliverySteered
					case "occupied":
						msg, screen, verdict = "another sender", "idle-draft", DeliveryHeld
					}
					before := agentCapture(t, base+screen)
					app, p, child, _ := narrowRig(t, "codex", before, tc.cols)
					p.updateActivity()
					if p.Activity() != state {
						t.Fatalf("state %v, want %v", p.Activity(), state)
					}
					child.shows = agentCapture(t, base+draft)
					// Render the new turn with the captured line breaks.
					_, turn, _ := strings.Cut(child.shows, "› ")
					turn, _, _ = strings.Cut(turn, "\n─")
					child.after = "› " + turn + "\n\n" + before
					v := narrowSend(t, app, p, "send", msg)
					writes, _, _ := child.stream()
					if !v.OK || v.Delivery != verdict {
						t.Fatalf("reply %+v, PTY %q", v, writes)
					}
					if stage == "occupied" {
						if writes != "" || p.QueueLen() != 1 || !strings.Contains(v.Data, "empty input box") {
							t.Fatalf("operator draft: %+v, PTY %q", v, writes)
						}
					} else if writes != string(bracketedBody(msg))+"\r" || p.QueueLen() != 0 {
						t.Fatalf("PTY %q, held %d", writes, p.QueueLen())
					}
				})
			})
		}
	}
	t.Run("padded with tip", func(t *testing.T) {
		sendBubble(t, func(t *testing.T) {
			const msg = "Please also include BLUE in the reply when the current step finishes. Leave the terminal check running."
			app, p, child, _ := narrowRig(t, "codex", agentCapture(t, "codex-0177-custom-40-working-padded"), 40)
			child.shows = agentCapture(t, "codex-0177-custom-40-draft")
			child.after = agentCapture(t, "codex-0177-custom-40-after")
			v := narrowSend(t, app, p, "send", msg)
			if v.Delivery != DeliverySteered || child.enters.Load() != 1 {
				t.Fatalf("reply %+v, submits %d", v, child.enters.Load())
			}
		})
	})
}

func TestCodexComposerBoundary(t *testing.T) {
	for _, s := range []string{
		"› Ask Codex to do anything\n\n  status",
		"› Ask Codex to do anything\n\n  anything\n  else",
		"────\n› Ask Codex to do anything\n────",
		"\n› Ask Codex to do anything\n\n",
	} {
		if f := codexReader.read(rowsOf(s)); !f.free() {
			t.Errorf("no free composer in %q: %+v", s, f)
		}
	}
	for _, s := range []string{
		"› Ask Codex to do anything\n• response\n\n  status",
		"  › Ask Codex to do anything\n\n  status",
		"────\n› Ask Codex to do anything\n\n  status",
		"› Ask Codex to do anything\n────\n  status",
		"› Ask Codex to do anything\n\n• response\n\n  status",
		"\n›\n\nm\na\ni\nn",
		"\n› 1. Trust and continue\n  2. Back to Agent Command Center\n\n  enter continue · esc back · ⌃c quit",
	} {
		if f := codexReader.read(rowsOf(s)); f.box {
			t.Errorf("unsafe box in %q: %+v", s, f)
		}
	}
}

func TestCodexUnreadableSend(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const msg = "do not queue"
		idle := agentCapture(t, "local-codex-0170-w40-idle")
		app, p, child, _ := narrowRig(t, "codex", idle, 40)
		p.startedAt = time.Now()
		p.updateActivity() // Seen on the normal tick, with no previous send.
		child.paint("redrawing")
		clock := newFakeHoldClock()
		p.holdClk = clock
		replies := make(chan IPCResponse, 2)
		for _, urgent := range []bool{false, true} {
			go func() {
				replies <- i35wIPC(t, func(conn net.Conn) {
					app.handleIPCSend(conn, IPCRequest{Action: "send", Target: p.name, From: "super", Text: fmt.Sprint(msg, urgent), Enter: true, Urgent: urgent}) // two messages: the same words would join
				})
			}()
			synctest.Wait()
			if len(replies) != 0 || p.QueueLen() != 0 || !p.sendMu.TryLock() {
				t.Fatalf("poll returned early, held mail or locked send: replies %d, queued %d", len(replies), p.QueueLen())
			}
			p.sendMu.Unlock()
			if p.HeldMessages() != 0 {
				t.Fatal("poll entered the typing FIFO")
			}
		}
		otherApp, other, otherChild, _ := narrowRig(t, "codex", idle, 40)
		otherChild.shows = strings.Replace(idle, codexHint, "hello", 1)
		otherChild.after = "› hello\n\n" + idle
		if v := narrowSend(t, otherApp, other, "send", "hello"); v.Delivery != DeliveryDelivered {
			t.Fatal(v)
		}
		clock.Advance(2*time.Second - time.Nanosecond)
		synctest.Wait()
		if len(replies) != 0 {
			t.Fatal("refused before two seconds")
		}
		clock.Advance(time.Nanosecond)
		// Both polls share the emulator lock. Receive the two verdicts,
		// allowing a contending read to finish on the bubble clock.
		for range 2 {
			v := <-replies
			if v.OK || v.Delivery != DeliveryNotDelivered || v.Error != "not delivered to "+p.name+": Codex composer unreadable for 2s" {
				t.Fatalf("%+v", v)
			}
		}
		child.paint(idle)
		p.drainAgentQueue()
		if w, _, _ := child.stream(); w != "" || p.QueueLen() != 0 {
			t.Fatalf("PTY %q, queue %d", w, p.QueueLen())
		}
	})
}

func TestCodexStartupHold(t *testing.T) {
	for _, recover := range []bool{true, false} {
		t.Run(fmt.Sprintf("recover=%t", recover), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, child, events := narrowRig(t, "codex", "starting", 40)
				start := time.Now()
				p.startedAt = start
				v := narrowSend(t, app, p, "send", "hello")
				if v.Delivery != DeliveryHeld || p.QueueLen() != 1 {
					t.Fatal(v)
				}
				tick := func(d time.Duration) {
					rows, _ := tryScreenRows(p)
					p.noteBoxWait(rows, start.Add(d))
					p.resolveHeldMail(start.Add(d))
				}
				tick(5 * time.Second)
				if !recover {
					tick(time.Minute - time.Nanosecond)
				}
				if len(senderLines(events)) != 0 || p.QueueLen() != 1 {
					t.Fatal("mail lost before startup deadline")
				}
				if !recover {
					tick(time.Minute)
					lines := senderLines(events)
					if len(lines) != 1 || lines[0].From != "eng9" || !strings.Contains(lines[0].ToSender, "not delivered") || !strings.Contains(lines[0].ToSender, "composer") || p.QueueLen() != 0 {
						t.Fatalf("queue %d, lines %+v", p.QueueLen(), lines)
					}
				}
				idle := agentCapture(t, "local-codex-0170-w40-idle")
				child.paint(idle)
				child.shows = strings.Replace(idle, codexHint, "hello", 1)
				child.after = "› hello\n\n" + idle
				p.drainAgentQueue()
				w, _, _ := child.stream()
				want := ""
				if recover {
					want = string(bracketedBody("hello")) + "\r"
				}
				if w != want || p.QueueLen() != 0 {
					t.Fatalf("PTY %q, queue %d", w, p.QueueLen())
				}
			})
		})
	}
}

// The scroll captures keep the pane width, row lengths and right-edge
// marker. Only the words have been replaced. Build the known paste from
// those fixture words, independently of the reader.
func TestCodexScrolledDraft(t *testing.T) {
	for _, scenario := range []string{"scroll-1", "scroll-2", "scroll-3", "scroll-4", "scroll-5", "scroll-6", "scroll-7", "clipped", "hint-only", "no marker", "not at edge", "foreign rune", "wrong suffix", "short", "twelve", "held key", "key", "key after Enter", "busy changed", "occupied"} {
		t.Run(scenario, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				file := "scroll-2"
				if strings.HasPrefix(scenario, "scroll-") || scenario == "clipped" || scenario == "hint-only" {
					file = scenario
				}
				echo := agentCapture(t, "codex-0177-"+file)
				tail := echo[strings.LastIndex(echo, "› ")+len("› "):]
				tail, _, _ = strings.Cut(tail, "\n\n")
				msg := strings.ReplaceAll(tail, "↑", "")
				msg = strings.Join(strings.Fields(msg), " ")
				cols := 38
				if strings.HasPrefix(file, "scroll-") {
					msg = "Earlier text hidden above the box. " + msg
					for _, line := range rowsOf(echo) {
						if strings.HasSuffix(line, "↑") {
							cols = len([]rune(line))
						}
					}
				}
				before := "• Working (2s • esc to interrupt)\n\n\n› " + codexHint + "\n\n  status"
				if file == "scroll-5" {
					before = "\n\n› " + codexHint + "\n\n  status"
				}
				want := int32(1)
				switch scenario {
				case "no marker":
					echo = strings.Replace(echo, "↑", "", 1)
					want = 0
				case "not at edge":
					echo = strings.Replace(echo, " ↑", "↑ ", 1)
					want = 0
				case "foreign rune":
					echo = strings.Replace(echo, "case 2", "case Z", 1)
					want = 0
				case "wrong suffix":
					msg += " more"
					want = 0
				case "short", "twelve":
					suffix := "é2345678901"
					if scenario == "twelve" {
						suffix += "2"
					} else {
						want = 0
					}
					echo = fmt.Sprintf("• Working (1s)\n\n\n› %-*s↑", cols-3, suffix)
					msg = "Some longer text. " + suffix
				case "busy changed":
					// The draft crowded out the working row. The owned
					// suffix still permits the usual Enter.
					echo = echo[strings.Index(echo, "\n"):]
				case "key":
					want = 0
				case "occupied":
					before = strings.Replace(before, codexHint, "my draft", 1)
					want = 0
				}
				app, p, child, _ := narrowRig(t, "codex", before, cols)
				if cols == 44 {
					p.emu.Resize(cols, 11)
					child.paint(before)
					msg = strings.Repeat("x", 330-len(msg)-1) + " " + msg
				}
				child.shows = echo
				// Enter alone does not count as delivery. The child must
				// show a new turn above the cleared box.
				child.after = "› " + msg[:24] + "…\n\n" + before
				verdict := DeliveryHeld
				if want == 1 {
					verdict = DeliverySteered
					if file == "scroll-5" {
						verdict = DeliveryDelivered
					}
				}
				if scenario == "occupied" {
					verdict = DeliveryNotDelivered
				}
				if scenario == "held key" {
					child.pasted = func() { p.SendKey(holdKey('y')) }
				}
				if scenario == "key" {
					verdict = DeliveryUnconfirmed // a person typed: initech is out
					paint := child.screen
					child.screen = func(s string) string { p.noteOperatorKey(); return paint(s) }
				}
				if scenario == "key after Enter" {
					verdict = DeliveryUnconfirmed
					child.takes = func(int) bool { p.noteOperatorKey(); return false }
				}
				v := narrowSend(t, app, p, "send", msg)
				if got := child.enters.Load(); got != want || v.Delivery != verdict || v.OK != (verdict != DeliveryNotDelivered) {
					t.Fatalf("submits %d want %d, verdict %+v want %s", got, want, v, verdict)
				}
				if scenario == "held key" {
					synctest.Wait()
					if got := holdOutside(child); got != "\ry" {
						t.Fatalf("outside paste = %q, want Enter then y", got)
					}
				}
				if w, _, _ := child.stream(); scenario == "occupied" && w != "" {
					t.Fatalf("overwrote draft %q", w)
				}
			})
		})
	}
}

// A redraw can finish during the poll. Only the fresh frame grants
// permission to type. The interrupted read never becomes a queued copy.
func TestCodexUnreadableSendRecovers(t *testing.T) {
	for _, stage := range []string{"empty", "draft", "dialog", "closed", "after"} {
		t.Run(stage, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				idle := agentCapture(t, "local-codex-0170-w40-idle")
				app, p, child, _ := narrowRig(t, "codex", idle, 40)
				if !p.readAgentFrame().free() {
					t.Fatal("missing initial box")
				}
				child.paint("redrawing")
				clock := newFakeHoldClock()
				p.holdClk = clock
				replies := make(chan IPCResponse, 1)
				action := "send"
				if stage == "after" {
					action = "send_after"
				}
				go func() { replies <- narrowSend(t, app, p, action, "hello") }()
				synctest.Wait()
				if (stage == "after") != (len(replies) == 1) {
					t.Fatalf("unexpected early verdict, %d replies", len(replies))
				}
				want, held, bytes := DeliveryHeld, 1, ""
				switch stage {
				case "empty":
					child.paint(idle)
					child.shows = strings.Replace(idle, codexHint, "hello", 1)
					child.after = "› hello\n\n" + idle
					want, held, bytes = DeliveryDelivered, 0, string(bracketedBody("hello"))+"\r"
				case "draft":
					child.paint(agentCapture(t, "local-codex-0170-w40-draft"))
				case "dialog":
					child.paint("  Folder access\n  Trust this folder?")
				case "closed":
					p.markClosing()
					want, held = DeliveryNotDelivered, 0
				}
				clock.Advance(time.Second)
				v := <-replies
				w, _, _ := child.stream()
				if v.Delivery != want || p.QueueLen() != held || w != bytes {
					t.Fatalf("reply %+v, held %d, PTY %q", v, p.QueueLen(), w)
				}
			})
		})
	}
}
