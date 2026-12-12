package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Drive the real send verdict into the window, then inspect which
// command a restart would launch while the last saved thread is unchanged.
func TestCodexClearRestartIntent(t *testing.T) {
	const thread = "00000000-0000-4000-8000-000000000001"
	for _, tc := range []struct {
		name           string
		held, command  bool
		after, verdict string
		fresh          bool
	}{
		{"direct", false, true, clearFresh, DeliveryDelivered, true},
		{"held", true, true, clearFresh, DeliveryDelivered, true},
		{"refused", false, true, clearOld + clearBox, DeliveryUnconfirmed, false},
		{"ordinary", false, false, "› /clear\n\n" + clearBox, DeliveryDelivered, false},
		{"held ordinary", true, false, "› /clear\n\n" + clearBox, DeliveryDelivered, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				const idle = clearOld + clearBox
				app, p, child, _ := narrowRig(t, "codex", idle, 52)
				p.cfg = PaneConfig{Name: p.name, Dir: t.TempDir(), AgentType: "codex", Command: []string{"codex"}}
				app.codexLookup = func(context.Context, PaneConfig, string) (string, error) { return thread, nil }
				app.wireSuspendResume(p)
				req := clearRequest(t, p.name)
				req.Clear = tc.command
				if tc.held {
					child.paint(strings.Replace(idle, codexHint, "unfinished", 1))
				}
				child.shows = strings.Replace(idle, codexHint, "/clear", 1)
				child.after = tc.after
				v := i35wIPC(t, func(conn net.Conn) { app.handleIPCSend(conn, req) })
				if tc.held {
					if v.Delivery != DeliveryHeld || app.codexStillCleared(p.cfg, thread) {
						t.Fatalf("unreleased clear: %+v", v)
					}
					child.paint(idle)
					p.drainAgentQueue()
					_, id := SplitReceipt(v.Data)
					if p.QueueLen() != 0 || p.book().state(p.name, id).State != ReceiptTyped {
						t.Fatalf("held message did not reach the seat: %+v", v)
					}
				} else if v.Delivery != tc.verdict {
					t.Fatalf("got %+v, want %s", v, tc.verdict)
				}
				want := []string{"codex", "resume", thread}
				if tc.fresh {
					want = p.cfg.Command
				}
				var got []string
				_, _, err := app.continueCodex(p.cfg, time.Time{}, func(cfg PaneConfig) (*Pane, error) {
					got = cfg.Command
					return nil, io.EOF // Stop at the launch decision.
				})
				if err != io.EOF || !slices.Equal(got, want) {
					t.Fatalf("restart chose %q, want %q (err %v)", got, want, err)
				}
				if tc.fresh {
					// A confirmed new turn retires the mark even before the
					// saved-thread lookup starts returning a different ID.
					child.shows = strings.Replace(clearFresh, codexHint, "Next task", 1)
					child.after = "› Next task\n\n" + clearBox
					next := narrowSend(t, app, p, "send", "Next task")
					if next.Delivery != DeliveryDelivered || app.codexStillCleared(p.cfg, thread) {
						t.Fatalf("new turn did not retire the clear: %+v", next)
					}
				}
			})
		})
	}
}

// Rewritten Codex 0.177.3 screens. At eight rows only the completion
// line survives. At thirty the same heading is visible before and after.
const (
	clearHeading = "  >_ OpenAI Codex (v0.177.3)\n     ~/project"
	clearOld     = "  Worked for <1s • 1:23 PM\n\n\n"
	clearBox     = "› Ask Codex to do anything\n\n  Model · ~/project\n  ← for agents"
	clearFresh   = clearHeading + "\n\n\n" + clearBox
)

func clearRequest(t *testing.T, target string) IPCRequest {
	t.Helper()
	var req IPCRequest
	if err := json.Unmarshal([]byte(`{"action":"send","text":"/clear","enter":true,"clear":true}`), &req); err != nil {
		t.Fatal(err)
	}
	req.Target = target
	return req
}

func TestCodexClearFresh(t *testing.T) {
	for _, tc := range []struct {
		width, height   int
		earlier, footer string
	}{
		{52, 8, "", "  Model · ~/project\n  ← for agents"},
		{32, 8, "", "  Model\n  ← for agents"},
		{36, 9, "• Saved.\n", "  ⎇ main │ Model │ 31%\n  ← for agents"},
		{52, 10, "› Remember this.\n• Saved.\n", "  Model · Context 64% used\n  ← for agents"},
		{108, 45, clearHeading + "\n\n› Earlier question.\n", "  Model · ~/project\n  ← for agents"},
		{100, 30, clearHeading + "\n\n› Remember this.\n\n• Saved.\n", "  main · Model · Context 81% used · weekly 60% left\n  ← for agents · ? for shortcuts"},
	} {
		t.Run(fmt.Sprintf("%dx%d", tc.width, tc.height), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				box := "› " + codexHint + "\n\n" + tc.footer
				before := tc.earlier + clearOld + box
				after := clearHeading + strings.Repeat("\n", tc.height-5) + box
				if tc.height == 45 {
					// On taller panes the empty conversation can include a
					// centered animation drawn entirely in braille cells.
					after = strings.Replace(after, "\n\n\n", "\n    ⣀⣤⣤⣤⣀\n   ⣿⡏   ⠙⣿\n", 1)
				}
				app, p, c, _ := narrowRig(t, "codex", before, tc.width)
				p.emu.Resize(tc.width, tc.height)
				c.paint(before)
				c.shows = strings.Replace(before, codexHint, "/clear", 1)
				c.after = after
				req := clearRequest(t, p.name)
				v := i35wIPC(t, func(conn net.Conn) { app.handleIPCSend(conn, req) })
				synctest.Wait()
				got, _, _ := c.stream()
				if !v.OK || v.Delivery != DeliveryDelivered || got != string(bracketedBody("/clear"))+"\r" {
					t.Fatalf("clear reply %+v, child got %q", v, got)
				}
			})
		})
	}
}

// Replay every captured idle composer and its footer under the same
// fresh transcript. Older screens include a clipped placeholder.
func TestCodexClearFooterCorpus(t *testing.T) {
	files, err := filepath.Glob("testdata/agent_send/*codex*idle.txt")
	if err != nil || len(files) == 0 {
		t.Fatalf("Codex screens: %v, %v", files, err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".txt")
		s := agentCapture(t, name)
		i := strings.LastIndex(s, "› Ask Codex")
		if i < 0 {
			t.Fatalf("%s: no idle box", name)
		}
		if strings.HasPrefix(s, "─") {
			i = 0
		}
		box := s[i:]
		t.Run(name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, c := agentCaptureRig(t, "codex", clearOld+box)
				c.shows = clearOld + "› /clear\n\n  status"
				c.after = clearHeading + "\n\n" + box
				req := clearRequest(t, p.name)
				v := i35wIPC(t, func(conn net.Conn) { app.handleIPCSend(conn, req) })
				if !v.OK || v.Delivery != DeliveryDelivered {
					t.Fatal(v)
				}
			})
		})
	}
}

func TestCodexClearNeedsProof(t *testing.T) {
	const old = clearOld + clearBox
	const busy = "• Working (7s • esc to interrupt)\n\n\n" + clearBox
	const refusal = "■ '/clear' is disabled while a task is in progress.\n\n" + busy
	for _, tc := range []struct {
		name, before, echo, after string
	}{
		{"disabled", busy, busy, refusal},
		{"refusal", old, old, "• Unrecognized command '/clear'.\n\n" + clearBox},
		{"old turn", old, old, clearHeading + "\n\n› Remember this.\n\n" + clearBox},
		{"visible slash", old, old, "› /clear\n\n" + clearBox},
		{"no header", old, old, "     ~/project\n\n" + clearBox},
		{"no folder", old, old, "  >_ OpenAI Codex (v0.177.3)\n\n" + clearBox},
		{"loading", old, old, strings.Replace(clearFresh, "~/project", "loading", 1)},
		{"false heading", old, old, strings.Replace(clearFresh, ">_ OpenAI Codex (v0.177.3)", "Previous response", 1)},
		{"blank", old, old, ""},
		{"no box", old, old, clearHeading},
		{"other draft", old, old, strings.Replace(clearFresh, codexHint, "another draft", 1)},
		{"unchanged", clearFresh, clearFresh, clearFresh},
		{"was working", busy, old, clearFresh},
		{"started working", old, busy, clearFresh},
		{"working after", old, old, strings.Replace(clearFresh, "← for agents", "esc to interrupt", 1)},
		{"dialog", old, old, clearFresh},
		{"operator", old, old, clearFresh},
		{"one sample", old, old, clearFresh},
		{"stuck draft", old, old, clearFresh},
		{"wrong command", old, old, clearFresh},
		{"ordinary slash", old, old, clearFresh},
		{"changed draft", old, old, clearFresh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, c, _ := narrowRig(t, "codex", tc.before, 52)
				req := clearRequest(t, p.name)
				enters := 1
				switch tc.name {
				case "dialog":
					c.key = func(string) { p.latchDialogOpen("approval") }
				case "operator":
					c.key = func(string) { p.noteOperatorKey() }
				case "one sample":
					c.takes = func(int) bool {
						time.AfterFunc(composerEchoPoll+composerEchoPoll/2, func() { c.paint(old) })
						return true
					}
				case "stuck draft":
					c.takes = func(int) bool { return false }
				case "wrong command":
					req.Text = "/other"
				case "ordinary slash":
					req = IPCRequest{Action: "send", Text: "/clear", Target: p.name, Enter: true}
				case "changed draft":
					enters = 0
				}
				c.shows = strings.Replace(tc.echo, codexHint, req.Text, 1)
				if tc.name == "changed draft" {
					c.shows = strings.Replace(tc.echo, codexHint, "/clear other", 1)
				}
				c.after = tc.after
				v := i35wIPC(t, func(conn net.Conn) { app.handleIPCSend(conn, req) })
				synctest.Wait()
				got, _, _ := c.stream()
				if !v.OK || v.Delivery != DeliveryUnconfirmed || got != string(bracketedBody(req.Text))+strings.Repeat("\r", enters) {
					t.Fatalf("clear reply %+v, child got %q", v, got)
				}
			})
		})
	}
}

// Both the window control stream and the return route from a serving
// daemon must take the same proof as a local request.
func TestCodexClearForwarded(t *testing.T) {
	for _, route := range []string{"window", "forwarded"} {
		t.Run(route, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, c, _ := narrowRig(t, "codex", clearOld+clearBox, 52)
				c.shows = strings.Replace(clearOld+clearBox, codexHint, "/clear", 1)
				c.after = clearFresh
				request := clearRequest(t, p.name)
				action := "send"
				if route == "forwarded" {
					action = "forward_send"
				}
				wire, err := json.Marshal(request.sendControl(action, "sender"))
				if err != nil {
					t.Fatal(err)
				}
				var v ControlResp
				if route == "window" {
					var cmd ControlCmd
					if err := json.Unmarshal(wire, &cmd); err != nil {
						t.Fatal(err)
					}
					replies := make(chan ControlResp, 1)
					d := Daemon{}
					d.deliverOffReader(newTargetSerializer(), p, cmd, func(_ string, r ControlResp) bool { replies <- r; return true })
					v = <-replies
				} else {
					var req ControlResp
					if err := json.Unmarshal(wire, &req); err != nil {
						t.Fatal(err)
					}
					pm := peerManager{onForwardSend: app.deliverForwardedSend}
					v = pm.answerForwardSend("peer", req)
				}
				got, _, _ := c.stream()
				if !v.OK || v.Delivery != DeliveryDelivered || got != string(bracketedBody("/clear"))+"\r" {
					t.Fatalf("forwarded clear %+v, child got %q", v, got)
				}
			})
		})
	}
}

func TestCodexClearHeld(t *testing.T) {
	for _, hold := range []string{"dialog", "do not disturb", "wake"} {
		t.Run(hold, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, c, _ := narrowRig(t, "codex", clearOld+clearBox, 52)
				req := clearRequest(t, p.name)
				req.From = "sender"
				switch hold {
				case "do not disturb":
					p.startDND()
				case "dialog":
					c.paint(agentCapture(t, "local-codex-update-menu"))
				case "wake":
					p.suspended = true
				}
				if hold == "wake" {
					if v := p.queueForWake(req.Text, req.Enter, req.origin()); v.Outcome != DeliveryHeld {
						t.Fatal(v)
					}
				} else if v := i35wIPC(t, func(conn net.Conn) { app.handleIPCSend(conn, req) }); v.Delivery != DeliveryHeld {
					t.Fatal(v)
				}
				entries := p.heldSnapshot()
				if got, _, _ := c.stream(); got != "" || len(entries) != 1 {
					t.Fatalf("held %d, wrote %q", len(entries), got)
				}
				root := t.TempDir()
				writeHeld(t, root, entries...)
				entries, err := readHeldFile(newHeldWriter(root, heldFileWindowOne).path)
				if err != nil {
					t.Fatal(err)
				}
				_, next, child, events := narrowRig(t, "codex", clearOld+clearBox, 52)
				next.suspended = true
				if lines := requeueHeld(entries, func(string) *Pane { return next }, time.Now()); len(lines) != 0 {
					t.Fatal(lines)
				}
				next.suspended = false
				child.shows = strings.Replace(clearOld+clearBox, codexHint, "/clear", 1)
				child.after = clearFresh
				next.drainAgentQueue()
				got, _, _ := child.stream()
				if got != string(bracketedBody("/clear"))+"\r" {
					t.Fatalf("released clear wrote %q", got)
				}
				// Receipt updates and the actual sender report share this channel.
				if receipt, ok := next.book().lookup(next.name, entries[0].Receipt); !ok || receipt.State != ReceiptTyped {
					t.Fatalf("clear receipt %+v, found %t", receipt, ok)
				}
				var reports []string
				for len(events) > 0 {
					if ev := <-events; ev.Receipt == nil {
						reports = append(reports, ev.ToSender)
					}
				}
				if len(reports) != 1 || reports[0] != "delivered to "+next.name {
					t.Fatalf("sender reports %q", reports)
				}
			})
		})
	}
}

// The clear flag cannot bypass Grok's refusal of slash commands.
func TestCodexClearKeepsGrokSlashRefusal(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		app, p, c := grokRig(t, agentCapture(t, "local-grok-w40-landed"))
		req := clearRequest(t, p.name)
		v := i35wIPC(t, func(conn net.Conn) { app.handleIPCSend(conn, req) })
		synctest.Wait()
		got, _, _ := c.stream()
		if v.OK || v.Delivery != DeliveryNotDelivered || v.Error != grokSlashRefusal || got != "" || p.QueueLen() != 0 {
			t.Fatalf("Grok reply %+v, child got %q", v, got)
		}
	})
}
