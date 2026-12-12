package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// Masked Codex 0.177.3 (Astra) status blocks. Keep the two-detail 49x8
// layout, wrapped 44-column footer and 32-column shortcut-only layout.
// status-rows keeps the distinct headings and cuts from both live fleets.
func codexStatusCapture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/codex/0.177.3/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(b), "\n")
}

const codexStatusBox = "\n\n› Ask Codex to do anything\n\n  status"

func checkCodexStatus(t *testing.T, screen string, want ActivityState) {
	t.Helper()
	rows := rowsOf(screen)
	got, ok := codexScreenSignature(rows)
	f := codexReader.read(rows)
	if !ok || got != want || !f.box || f.busy != (want == StateRunning) || f.free() != (want == StateIdle) {
		t.Errorf("%q: signature (%v, %v), busy=%v free=%v, want %v", screen, got, ok, f.busy, f.free(), want)
	}
}

func TestCodexStatusHeadings(t *testing.T) {
	for _, name := range []string{"wait-49", "hour-44", "interrupt-32", "custom-49"} {
		checkCodexStatus(t, codexStatusCapture(t, name), StateRunning)
	}
	for _, line := range rowsOf(codexStatusCapture(t, "status-rows")) {
		checkCodexStatus(t, line+codexStatusBox, StateRunning)
	}
	for _, shape := range []string{"standard-120-working", "custom-80-working-padded", "custom-34-working"} {
		screen := agentCapture(t, "codex-0177-"+shape)
		checkCodexStatus(t, strings.Replace(screen, "Working", "Testing", 1), StateRunning)
	}
	// Replay each cut with both spinner phases, with and without the
	// background suffix. The shorter widths cut the hint or the time.
	for _, cols := range []int{120, 80, 47, 34} {
		for _, spinner := range []string{"•", "◦"} {
			for _, extra := range []string{"", " · 1 background terminal running · /ps to view · /stop to close"} {
				line := []rune(spinner + " Checking (part 2) (1h 2m 3s • esc to interrupt)" + extra)
				if len(line) > cols {
					line = append(line[:cols-1], '…')
				}
				checkCodexStatus(t, string(line)+"\n  └ Tip: Try this"+codexStatusBox, StateRunning)
			}
		}
	}
	for _, name := range []string{"local-codex-0170-queued", "local-codex-next-tool-short-shelf"} {
		screen := strings.Replace(agentCapture(t, name), "Working", "Checking results", 1)
		checkCodexStatus(t, screen, StateRunning)
	}
	for _, rest := range []string{"", "\n  (press esc to interrupt and send immediately)"} {
		screen := "• Checking results (0s • esc…\n\n• Messages to be submitted after next tool call" + rest + codexStatusBox
		checkCodexStatus(t, screen, StateRunning)
		if f := codexReader.read(rowsOf(screen)); f.native != 0 || len(f.queued) != 0 {
			t.Fatal("invented a queue item under an empty header")
		}
	}
}

// Codex 0.177.3, 16 rows, standard and custom footers at each width.
// A local response stream held the turn open, so these captures have no
// account meter. The live custom-49 frame includes the meter. Substitute
// an equal-width heading so even the 34-column rule stays in place.
func TestCodexStatusFooterWidths(t *testing.T) {
	frames := strings.Split(codexStatusCapture(t, "footer-widths"), "\n---\n")
	widths := []int{120, 80, 47, 34}
	if len(frames) != 2*len(widths) {
		t.Fatalf("got %d footer frames, want both styles at every width", len(frames))
	}
	for i, frame := range frames {
		cols := widths[i/2]
		if !strings.Contains(frame, "\n"+strings.Repeat("─", cols)+"\n") || strings.Contains(frame, "⎇") != (i%2 == 1) {
			t.Fatalf("wrong width or footer in frame %d", i)
		}
		checkCodexStatus(t, strings.Replace(frame, "Working", "Testing", 1), StateRunning)
		_, idle, _ := strings.Cut(frame, "\n")
		checkCodexStatus(t, idle, StateIdle)
	}
}

func TestCodexStatusOnlyBesideBox(t *testing.T) {
	const row = "• Working (12s • esc to interrupt)"
	for _, transcript := range []string{
		"", "• Ran go test (12s)\n  Tests passed.", row + "\n\n• Done.",
		row + "\n  ordinary continuation", row + "\n    ordinary continuation", "  " + row, "› " + row, "› Quoting\n  " + row,
		"• Example (not a time • esc to interrupt)", "• Example (12s remaining)",
		"• Example (12s) in this message", "◦ Example (2m 9m)", "Working (9s • esc to interrupt)",
		"• Working (yesterday)", "  esc to interrupt",
	} {
		checkCodexStatus(t, transcript+codexStatusBox, StateIdle)
	}
	for _, suffix := range []string{"\n  esc to interrupt elsewhere", "\n  esc to interrupt\n  footer", "\n  tab to queue message"} {
		checkCodexStatus(t, "• Done."+codexStatusBox+suffix, StateIdle)
	}
	for _, screen := range []string{"", row, row + "\n  esc to interrupt", row + "\n› not a box\n• Done."} {
		if state, ok := codexScreenSignature(rowsOf(screen)); ok || codexReader.read(rowsOf(screen)).busy {
			t.Errorf("no box in %q but read %v, ok=%v", screen, state, ok)
		}
	}
	checkCodexStatus(t, row+codexStatusBox, StateRunning)
	checkCodexStatus(t, "◦ Building (12s)"+codexStatusBox, StateRunning)
	checkCodexStatus(t, agentCapture(t, "local-codex-0170-working-in-transcript"), StateIdle)
}

func TestCodexStatusCutHoldsLastState(t *testing.T) {
	for _, start := range []ActivityState{StateRunning, StateIdle} {
		p := codexPaneShowing(t, config.AgentTypeCodex, "idle-frame.txt")
		p.activity = start
		for _, silence := range []time.Duration{0, ptyIdleTimeoutCodex + time.Second} {
			for _, cut := range []string{"• Waiting for background terminal…", "◦ Reviewing recent changes (…"} {
				rows := rowsOf(cut + "\n  └ Tip: Keep going." + codexStatusBox)
				paintRows(t, p, rows)
				p.lastOutputTime = time.Now().Add(-silence)
				p.updateActivity()
				if got := p.Activity(); got != start {
					t.Errorf("%q after %v of silence: got %v, want held %v", cut, silence, got, start)
				}
				if _, ok := codexScreenSignature(rows); ok || p.readAgentFrame().free() {
					t.Error("a cut before the time cannot prove an idle box")
				}
			}
		}
		paintRows(t, p, rowsOf("• Finished."+codexStatusBox))
		p.updateActivity()
		if p.Activity() != StateIdle || !p.readAgentFrame().free() {
			t.Fatal("finished turn did not immediately release the hold")
		}
	}
}

func TestCodexStatusStopsIdleSignals(t *testing.T) {
	p := codexPaneShowing(t, config.AgentTypeCodex, "idle-frame.txt")
	p.updateActivity()
	if _, idle := p.IdleSpell(); !idle {
		t.Fatal("expected idle owner before the turn")
	}
	p.beadIDs = []string{"example-1"}
	p.beadAssignedAt = time.Now().Add(-time.Hour)
	p.sigIdleSince = p.beadAssignedAt
	p.lastOutputTime = p.beadAssignedAt
	p.eventCh = make(chan AgentEvent, 1)
	paintRows(t, p, rowsOf(codexStatusCapture(t, "wait-49")))
	p.updateActivity()
	if _, idle := p.IdleSpell(); idle || p.Activity() != StateRunning || len(p.eventCh) != 0 || !p.sigIdleSince.IsZero() {
		t.Fatalf("working owner: activity %v idle=%v alerts=%d", p.Activity(), idle, len(p.eventCh))
	}
	paintRows(t, p, rowsOf("• Finished."+codexStatusBox))
	p.updateActivity()
	if _, idle := p.IdleSpell(); !idle || len(p.eventCh) != 1 {
		t.Fatal("idle spell and alert did not resume")
	}
}

func TestCodexStatusSend(t *testing.T) {
	const body = "Keep the build running and check the second example."
	const wrapped = "Keep the build running and check\n  the second example."
	const stable = "• Checking results (2m 3s • esc…"
	const old = "• Working (2m 03s • esc to inte…"
	for _, tc := range []struct {
		name, before, echo, after, want string
	}{
		{"same heading", stable, stable, stable, DeliverySteered},
		{"changes on paste", old, stable, stable, DeliverySteered},
		{"changes after Enter", old, old, stable, DeliverySteered},
		{"idle", "• Done.", "• Done.", old, DeliveryDelivered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, child, _ := narrowRig(t, "codex", tc.before+codexStatusBox, 34)
				child.shows = strings.Replace(tc.echo+codexStatusBox, codexHint, wrapped, 1)
				child.after = "› " + wrapped + "\n\n" + tc.after + codexStatusBox
				v := narrowSend(t, app, p, "send", body)
				if !v.OK || v.Delivery != tc.want || child.enters.Load() != 1 {
					t.Fatalf("reply %+v, enters %d, want %s with one Enter", v, child.enters.Load(), tc.want)
				}
			})
		})
	}
	t.Run("shortcut only", func(t *testing.T) {
		sendBubble(t, func(t *testing.T) {
			before := codexStatusCapture(t, "interrupt-32")
			app, p, child, _ := narrowRig(t, "codex", before, 32)
			child.shows = strings.Replace(before, codexHint, "Keep going", 1)
			child.shows = strings.Replace(child.shows, "esc to interrupt", "tab to queue message", 1)
			child.after = "› Keep going\n\n" + before
			v := narrowSend(t, app, p, "send", "Keep going")
			if !v.OK || v.Delivery != DeliverySteered || child.enters.Load() != 1 {
				t.Fatalf("shortcut-only send: %+v, enters %d", v, child.enters.Load())
			}
		})
	})
	sendBubble(t, func(t *testing.T) {
		app, p, child, _ := narrowRig(t, "codex", stable+codexStatusBox, 34)
		v := narrowSend(t, app, p, "send_after", "Next step")
		if !v.OK || v.Delivery != DeliveryHeld || !strings.Contains(v.Data, "behind a running task") {
			t.Fatal(v)
		}
		for _, screen := range []string{stable + codexStatusBox, "◦ Waiting for background terminal…" + codexStatusBox, codexStatusCapture(t, "interrupt-32")} {
			child.paint(screen)
			p.drainAgentQueue()
			if got, _, _ := child.stream(); got != "" || p.QueueLen() != 1 {
				t.Fatalf("--after released early: %q", got)
			}
		}
		child.paint("• Done." + codexStatusBox)
		child.shows = strings.Replace(codexStatusBox, codexHint, "Next step", 1)
		child.after = "› Next step\n" + old + codexStatusBox
		p.drainAgentQueue()
		if got, _, _ := child.stream(); got != string(bracketedBody("Next step"))+"\r" || p.QueueLen() != 0 {
			t.Fatalf("--after release at idle: %q, held %d", got, p.QueueLen())
		}
	})
}

// The send proof needs a complete elapsed time. A clipped duration or
// the shortcut alone can show a busy pane without dating its turn.
func TestCodexStatusElapsed(t *testing.T) {
	for _, tc := range []struct {
		row     string
		elapsed time.Duration
		known   bool
	}{
		{"• Reading (0s • esc…", 0, true},
		{"• Reading (5s • esc", 5 * time.Second, true},
		{"◦ Running checks (7m 50s • esc to interrupt)", 470 * time.Second, true},
		{"• Reading (1h 02m 03s)", time.Hour + 2*time.Minute + 3*time.Second, true},
		{"◦ Running checks (12s…", 12 * time.Second, true},
		{"• Reading (3m 5…", 0, false},
		{"• Reading (7m…", 0, false},
		{"◦ Running checks (6…", 0, false},
		{"• Reading (4s • esc to interrupt)\n\n• Queued follow-up inputs\n  ↳ example", 4 * time.Second, true},
		{"• Server is busy, reconnecting 1/5 (0s • esc to …\n  └ Request failed, waiting for the service to\n    come back", 0, true},
		{"• Working (52m 01s • esc to interrupt) · 1 backg…\n\n• Messages to be submitted after next tool call", 52*time.Minute + time.Second, true},
		{"• Working (1m 15s • esc to interrupt) · 1 backgr…\n\n• Messages to be submitted after next tool call\n  (press esc to interrupt and send immediately)", 75 * time.Second, true},
	} {
		f := codexReader.read(rowsOf(tc.row + codexStatusBox))
		if !f.busy || f.codexElapsedKnown != tc.known || f.codexElapsed != tc.elapsed {
			t.Errorf("%q: busy %v, elapsed %v known %v, want busy, %v known %v", tc.row, f.busy, f.codexElapsed, f.codexElapsedKnown, tc.elapsed, tc.known)
		}
	}
	for _, screen := range []string{codexStatusCapture(t, "interrupt-32"), "• Working (2s)\n  Done." + codexStatusBox, "• Waiting…" + codexStatusBox, ""} {
		if f := codexReader.read(rowsOf(screen)); f.codexElapsedKnown {
			t.Errorf("invented elapsed time %v in %q", f.codexElapsed, screen)
		}
	}
}
