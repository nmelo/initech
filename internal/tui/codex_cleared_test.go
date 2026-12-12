package tui

import (
	"context"
	"io"
	"slices"
	"testing"
)

// The clear-verdict change lands separately. Exercise its successful
// result here, and observe which process the real lifecycle handlers start.
func TestCodexRestartCleared(t *testing.T) {
	dir := t.TempDir()
	const id = "00000000-0000-4000-8000-000000000001"
	const next = "00000000-0000-4000-8000-000000000002"
	const line = "seat starts with a new session: it was cleared"
	for _, mode := range []string{"restart", "wake", "new turn", "operator turn", "new window", "unconfirmed", "held", "no Enter", "other seat"} {
		t.Run(mode, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				cfg := PaneConfig{Name: "seat", Dir: dir, AgentType: "codex", Command: []string{"codex"}}
				p := NewParkedPane(cfg, 24, 80)
				app := wakeTUI(t, p)
				thread := id
				lookup := func(context.Context, PaneConfig, string) (string, error) { return thread, nil }
				app.codexLookup = lookup
				app.wireSuspendResume(p)
				delivered := SendVerdict{Outcome: DeliveryDelivered}
				result := delivered
				switch mode {
				case "held":
					result.Outcome = DeliveryHeld
				case "unconfirmed":
					result.Outcome = DeliveryUnconfirmed
				}
				seat := cfg
				if mode == "other seat" {
					seat.Name = "other"
				}
				p.onCodexTurn(seat, "/clear", mode != "no Enter", result)
				switch mode {
				case "new turn":
					app.recordCodexTurn(cfg, "work", true, delivered)
					thread = next
				case "operator turn":
					thread = next // The new conversation was saved outside the send path.
				case "new window":
					p = NewParkedPane(cfg, 24, 80)
					app = wakeTUI(t, p)
					app.codexLookup = lookup
				}
				var launches [][]string
				app.paneSpawner = func(c PaneConfig, r, w int) (*Pane, error) {
					launches = append(launches, c.Command)
					child := NewParkedPane(c, r, w)
					reader, writer := io.Pipe()
					child.ptmx, child.alive, child.suspended = &spawnPty{r: reader, w: writer}, true, false
					go func() { _, _ = writer.Write([]byte("\r\n› Ask Codex to do anything\r\n\r\n")) }()
					return child, nil
				}
				restart := func() IPCResponse {
					conn := &dispatchConn{}
					app.handleIPCRestart(conn, IPCRequest{Target: "seat"})
					return decodeDispatchResponse(t, conn)
				}
				var resp IPCResponse
				switch mode {
				case "wake":
					resp = wakeCommand(t, app, "seat")
				case "new window":
					if err := app.resumePane(p, "startup stagger"); err != nil {
						t.Fatal(err)
					}
					resp.OK = true
				default:
					resp = restart()
				}
				want := []string{"codex", "resume", thread}
				fresh := mode == "restart" || mode == "wake"
				if fresh {
					want = cfg.Command
				}
				if !resp.OK || resp.RestartFresh || (resp.Data == line) != fresh || len(launches) != 1 || !slices.Equal(launches[0], want) {
					t.Fatalf("launches %q response %+v, want %q fresh %v", launches, resp, want, fresh)
				}
				if fresh {
					app.recordCodexTurn(cfg, "queued", true, SendVerdict{Outcome: DeliveryHeld})
					if r := restart(); !r.OK || r.Data != line || !slices.Equal(launches[1], cfg.Command) {
						t.Fatalf("lost mark on replacement: %+v %q", r, launches)
					}
					thread = next
					app.recordCodexTurn(cfg, "work", true, delivered)
					if r := restart(); !r.OK || r.Data != "" || !slices.Equal(launches[2], []string{"codex", "resume", next}) {
						t.Fatalf("kept mark after a turn: %+v %q", r, launches)
					}
				}
			})
		})
	}
}
