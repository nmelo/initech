package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestCodexWakePlainOnly(t *testing.T) {
	for _, tc := range []struct {
		kind, cmd string
		want      bool
	}{
		{"codex", "codex", true},
		{"codex", "bin/codex.exe --model=example -c model_reasoning_effort=high --no-daemon", true},
		{"codex", "codex -m resume --ask-for-approval never", true},
		{"codex", "", false},
		{"codex", "env codex", false},
		{"codex", "codex resume --last", false},
		{"codex", "codex --model x exec", false},
		{"codex", "codex --cd ../another", false},
		{"generic", "codex", false},
		{"claude-code", "claude --continue", false},
	} {
		if plainCodex(PaneConfig{AgentType: tc.kind, Command: strings.Fields(tc.cmd)}) != tc.want {
			t.Errorf("plain Codex decision for %q %q", tc.kind, tc.cmd)
		}
	}
	sendBubble(t, func(t *testing.T) {
		argv := []string{"claude", "--continue", "-m", "example"}
		p := NewParkedPane(PaneConfig{Name: "seat", AgentType: "claude-code", Command: slices.Clone(argv)}, 24, 80)
		p.startedAt = time.Now()
		app := newTestTUI(p)
		app.agentEvents = make(chan AgentEvent, 4)
		app.paneSpawner = fakePaneSpawner(t, new(atomic.Int32))
		if err := app.resumePane(p, resumeCommand); err != nil {
			t.Fatal(err)
		}
		next := app.panes[0].(*Pane)
		defer next.Close()
		if !slices.Equal(next.cfg.Command, argv) {
			t.Errorf("Claude command changed: %q", next.cfg.Command)
		}
	})
}

func TestCodexWakeFallback(t *testing.T) {
	const id = "abcd0123-4567-789a-bcde-ffffffffffff"
	const good = `{"id":2,"result":{"data":[{"cwd":"/seat","source":"cli","id":"` + id + `"}]}}`
	for _, tc := range []struct {
		name, body, want string
		fail             bool
	}{
		{"own", good, id, false},
		{"empty", `{"id":2,"result":{"data":[]}}`, "", false},
		{"no reply", "", "", true},
		{"nil", `{"id":2,"result":{}}`, "", true},
		{"error", `{"id":2,"error":{"message":"private"}}`, "", true},
		{"wrong reply", strings.Replace(good, `"id":2`, `"id":3`, 1), "", true},
		{"child folder", strings.Replace(good, "/seat", "/seat/child", 1), "", true},
		{"exec", strings.Replace(good, "cli", "exec", 1), "", true},
		{"subagent", strings.Replace(good, "cli", "subAgent", 1), "", true},
		{"untrusted name", strings.Replace(good, id, "--last", 1), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent bytes.Buffer
			out := strings.NewReader("{\"id\":1,\"result\":{}}\n{\"method\":\"notice\"}\n" + tc.body)
			got, err := codexThreadList(&sent, out, "/seat")
			if (err != nil) != tc.fail || got != tc.want {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
}

func TestCodexWakeQueryDeadline(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		cfg := PaneConfig{Dir: dir, Command: []string{"codex"}}
		start := time.Now()
		wake, reason := codexWakeThread(cfg, func(ctx context.Context, _ PaneConfig, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		})
		if elapsed := time.Since(start); elapsed != 5*time.Second || !strings.Contains(reason, "timed out") || wake != "" {
			t.Fatalf("wait=%v reason=%q thread=%q", elapsed, reason, wake)
		}
	})
}

// The stand-in echoes a paste in its composer and accepts one Enter.
type wakeEcho struct {
	*spawnPty
	p     *Pane
	input strings.Builder
}

func (w *wakeEcho) Write(b []byte) (int, error) {
	w.input.Write(b)
	value := "› message"
	if string(b) == "\r" {
		value = "› message\r\n\r\n› Ask Codex to do anything"
	}
	w.p.emu.Write([]byte("\x1b[2J\x1b[H\r\n" + value + "\r\n\r\n"))
	return len(b), nil
}

func TestCodexWakeAutomatic(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		// Missing cwd forces a lookup failure without starting a process.
		old := NewParkedPane(PaneConfig{Name: "seat", AgentType: "codex", Command: []string{"codex"}}, 24, 80)
		old.startedAt = time.Now()
		app := newTestTUI(old, testPane("super"))
		app.agentEvents = make(chan AgentEvent, 16)
		var echo *wakeEcho
		app.paneSpawner = func(cfg PaneConfig, r, c int) (*Pane, error) {
			p := NewParkedPane(cfg, r, c)
			reader, w := io.Pipe()
			echo = &wakeEcho{spawnPty: &spawnPty{r: reader, w: w}, p: p}
			go func() { _, _ = w.Write([]byte("\r\n› Ask Codex to do anything\r\n\r\n")) }()
			p.alive, p.suspended, p.ptmx = true, false, echo
			return p, nil
		}
		var notices []string
		original := initechSend
		defer func() { initechSend = original }()
		initechSend = func(p *Pane, text string, o sendOrigin) SendVerdict {
			notices = append(notices, fmt.Sprintf("%s %s", p.name, text))
			return SendVerdict{Outcome: DeliveryDelivered}
		}
		conn := &dispatchConn{}
		app.handleIPCSend(conn, IPCRequest{Target: "seat", Text: "message", Enter: true})
		if r := decodeDispatchResponse(t, conn); !r.OK {
			t.Fatalf("automatic wake: %+v", r)
		}
		defer echo.p.Close()
		for ev := range app.agentEvents {
			if ev.Type == EventMessageSent && ev.Receipt == nil {
				if ev.Detail != "delivered to seat" {
					t.Errorf("report: %s", ev.Detail)
				}
				break
			}
		}
		synctest.Wait()
		if err := app.resumePane(old, "late sender"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		want := "super [from initech] seat is awake with a new session: its earlier conversation could not be continued (seat folder unavailable); re-dispatch its bead"
		if !slices.Equal(notices, []string{want}) {
			t.Errorf("notifications = %q", notices)
		}
		if got := echo.input.String(); got != string(bracketedBody("message"))+"\r" {
			t.Errorf("waking message reached the child as %q", got)
		}
	})
}

func TestCodexWakeStartupBudget(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"live", "query timed out", "late exit"} {
		t.Run(mode, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p := NewParkedPane(PaneConfig{Name: "seat", Dir: dir, AgentType: "codex", Command: []string{"codex"}}, 24, 80)
				p.startedAt = time.Now()
				app := newTestTUI(p)
				app.agentEvents = make(chan AgentEvent, 8)
				app.codexLookup = func(ctx context.Context, _ PaneConfig, _ string) (string, error) {
					if mode == "query timed out" {
						<-ctx.Done()
						return "", ctx.Err()
					}
					return "00000000-0000-4000-8000-000000000001", nil
				}
				var attempts []bool
				app.paneSpawner = func(cfg PaneConfig, r, c int) (*Pane, error) {
					child := NewParkedPane(cfg, r, c)
					pty := newSpawnPty(t)
					child.ptmx, child.alive, child.suspended = pty, true, false
					resuming := containsArg(cfg.Command, "resume")
					attempts = append(attempts, resuming)
					if resuming && mode == "late exit" {
						// Virtual time. The first child uses all but one second.
						time.AfterFunc(29*time.Second, func() { pty.w.Close() })
					}
					return child, nil
				}
				start := time.Now()
				conn := &dispatchConn{}
				app.handleIPCResume(conn, IPCRequest{Target: "seat"})
				resp := decodeDispatchResponse(t, conn)
				live := app.panes[0].(*Pane)
				defer live.Close()
				want := map[string][]bool{"live": {true}, "query timed out": {false}, "late exit": {true, false}}[mode]
				if !slices.Equal(attempts, want) || !live.IsAlive() || time.Since(start) != 30*time.Second || resp.OK ||
					resp.Error != "seat is awake, but initech could not confirm its conversation came back; peek seat" {
					t.Fatalf("attempts (resume?) %v alive %v wait %v response %+v", attempts, live.IsAlive(), time.Since(start), resp)
				}
			})
		})
	}
}

// A rejected resume may never take the queue. The only child to receive
// the message is the live fallback, and a later rig start cannot replay it.
func TestCodexRestartFallback(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"exited", "slow", "both exited", "empty"} {
		t.Run(mode, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				old := NewParkedPane(PaneConfig{Name: "seat", Dir: dir, AgentType: "codex", Command: []string{"codex"}}, 24, 80)
				app := newTestTUI(old)
				app.agentEvents = make(chan AgentEvent, 16)
				app.held = newHeldWriter(t.TempDir(), heldFileWindowOne)
				app.held.start()
				app.wireSuspendResume(old)
				old.EnqueueMessage("message", true)
				checkHeld := func(want int) {
					t.Helper()
					entries, err := readHeldFile(app.held.path)
					if err != nil || len(entries) != want {
						t.Errorf("held file: %d entries, want %d, err %v", len(entries), want, err)
					}
				}
				app.codexLookup = func(context.Context, PaneConfig, string) (string, error) {
					checkHeld(1)
					if mode == "empty" {
						// The layout can reorder seats during the lookup.
						app.runOnMain(func() {
							app.appendPane(testPane("other"))
							app.movePane(0, 1)
						})
						return "", nil
					}
					return "00000000-0000-4000-8000-000000000001", nil
				}
				var calls []bool
				var children []*wakeEcho
				app.paneSpawner = func(c PaneConfig, r, w int) (*Pane, error) {
					resuming := containsArg(c.Command, "resume")
					calls = append(calls, resuming)
					if len(calls) > 2 {
						return nil, fmt.Errorf("repeated resume")
					}
					child := NewParkedPane(c, r, w)
					reader, writer := io.Pipe()
					echo := &wakeEcho{spawnPty: &spawnPty{r: reader, w: writer}, p: child}
					children = append(children, echo)
					child.ptmx, child.alive, child.suspended = echo, true, false
					switch {
					case mode == "slow":
					case resuming || mode == "both exited":
						writer.Close()
					default:
						go func() { _, _ = writer.Write([]byte("\r\n› Ask Codex to do anything\r\n\r\n")) }()
					}
					return child, nil
				}
				start := time.Now()
				conn := &dispatchConn{}
				app.handleIPCRestart(conn, IPCRequest{Target: "seat"})
				resp := decodeDispatchResponse(t, conn)
				live, _ := app.findLocalPane("seat")
				defer live.Close()
				checkHeld(1)
				if mode == "both exited" {
					if resp.OK || resp.RestartFresh || !strings.Contains(resp.Error, "restart failed") || old.QueueLen() != 1 || !slices.Equal(calls, []bool{true, false}) {
						t.Fatalf("failed fallback: %v %+v", calls, resp)
					}
					return
				}
				if !live.IsAlive() || live.IsSuspended() || resp.Data != "carried 1 held message(s)" {
					t.Fatalf("installed: %+v", resp)
				}
				switch mode {
				case "slow":
					if resp.OK || resp.RestartFresh || resp.Error != ResumeUnconfirmed("seat") || !slices.Equal(calls, []bool{true}) || time.Since(start) != 30*time.Second {
						t.Fatalf("slow: %v %+v", calls, resp)
					}
					// The chosen child is alive but its box is not ready.
					live.maybeDrainModalQueue()
					synctest.Wait()
					checkHeld(1)
					_, _ = children[0].w.Write([]byte("\r\n› Ask Codex to do anything\r\n\r\n"))
				case "exited":
					if resp.OK || !resp.RestartFresh || !strings.Contains(resp.Error, "Codex exited while resuming") || !slices.Equal(calls, []bool{true, false}) || children[0].input.Len() != 0 {
						t.Fatalf("fallback: %v %+v", calls, resp)
					}
				case "empty":
					if !resp.OK || resp.RestartFresh || !slices.Equal(calls, []bool{false}) {
						t.Fatalf("empty: %v %+v", calls, resp)
					}
				}
				live.maybeDrainModalQueue()
				for ev := range app.agentEvents {
					if ev.Type == EventMessageSent && ev.Receipt == nil {
						break
					}
				}
				synctest.Wait()
				if got := children[len(children)-1].input.String(); got != string(bracketedBody("message"))+"\r" {
					t.Errorf("input: %q", got)
				}
				checkHeld(0)
			})
		})
	}
}
