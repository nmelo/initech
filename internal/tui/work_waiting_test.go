package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/nmelo/initech/internal/progress"
)

// Use the bead poll, the real bottom row and the send recorder. Wait for
// the sender to finish before counting lines, including on a negative tick.
func workBar(t *testing.T, ui *TUI, now time.Time) string {
	t.Helper()
	ui.pollBeadsOnce(now)
	ui.refreshPaceLines(now)
	synctest.Wait()
	if ui.screen == nil {
		s := tcell.NewSimulationScreen("")
		if err := s.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Fini)
		s.SetSize(100, 12)
		ui.screen = s
	}
	ui.renderStatusBar()
	rows := overlayScreenRows(ui.screen.(tcell.SimulationScreen))
	return string(rows[len(rows)-1])
}

func TestWorkBar_OwnerShownAndSentOncePerSpell(t *testing.T) {
	for _, state := range []string{"idle", "suspended"} {
		t.Run(state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				at := time.Now()
				r := &waitsRig{beads: []bdBead{{ID: "fx-a", Status: "in_progress", Assignee: "eng1", UpdatedAt: at}}}
				ui, rec := waitsTUI(t, r)
				p := paneNamed(t, ui, "eng1")
				goIdle(p, at)
				if state == "suspended" {
					goIdle(p, at.Add(-time.Hour)) // parking starts a fresh spell
					parkPaneSuspended(p)
				}
				if bar := workBar(t, ui, at.Add(19*time.Minute)); strings.Contains(bar, "fx-a") || len(rec.all()) != 0 {
					t.Fatalf("early alert %q %v", bar, rec.all())
				}
				want := "eng1 " + state + " 20m"
				bar := workBar(t, ui, at.Add(20*time.Minute))
				if !strings.Contains(bar, "▶ fx-a") || !strings.Contains(bar, want) {
					t.Errorf("bottom row %q lacks ▶ fx-a or %s", bar, want)
				}
				workBar(t, ui, at.Add(21*time.Minute))
				if lines := rec.all(); len(lines) != 1 || !strings.HasPrefix(lines[0], "super|initech|[from initech] ") ||
					!strings.Contains(lines[0], want) || !strings.Contains(lines[0], "▶ fx-a") {
					t.Errorf("two ticks, want one line for %s on ▶ fx-a, got %q", want, lines)
				}
				ui.panes[1] = testPane("eng1") // wake replaces the pane
				goIdle(paneNamed(t, ui, "eng1"), at.Add(22*time.Minute))
				if bar := workBar(t, ui, at.Add(23*time.Minute)); strings.Contains(bar, "fx-a") {
					t.Errorf("old alert survived a wake: %q", bar)
				}
				workBar(t, ui, at.Add(42*time.Minute))
				if lines := rec.all(); len(lines) != 2 || !strings.Contains(lines[1], "eng1 idle 20m") {
					t.Errorf("new idle spell: %q", lines)
				}
			})
		})
	}
}

func TestWorkBar_ColdParkFeedsProgressAndWaitsForSuperToWake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		ui, rec := waitsTUI(t, &waitsRig{beads: []bdBead{{ID: "fx-a", Status: "in_progress", Assignee: "eng1"}}})
		ui.panes[1] = NewParkedPane(PaneConfig{Name: "eng1"}, 16, 40)
		parkPaneSuspended(paneNamed(t, ui, "super"))
		bar := workBar(t, ui, now.Add(21*time.Minute))
		if !strings.Contains(bar, "eng1 suspended 21m") || len(rec.all()) != 0 {
			t.Errorf("while super sleeps: %q %q", bar, rec.all())
		}
		if sec := idleSecOf(ui.panes[1], now.Add(21*time.Minute)); sec == nil || *sec != 1260 {
			t.Errorf("progress list has idle_sec %v, want 1260", sec)
		}
		ui.panes[0] = testPane("super")
		workBar(t, ui, now.Add(22*time.Minute))
		workBar(t, ui, now.Add(23*time.Minute))
		if lines := rec.all(); len(lines) != 1 || !strings.Contains(lines[0], "eng1 suspended") {
			t.Errorf("after super woke: %q", lines)
		}
	})
}

func TestWorkBar_NamedAgentLeavesWaitTargetIntact(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		r := &waitsRig{beads: []bdBead{{ID: "fx-a", Status: "waiting"}, {ID: "fx-b", Status: "open"}}}
		ui, rec := waitsTUI(t, r)
		bdBeadComments = func(context.Context, string, string) ([]progress.Comment, error) {
			return []progress.Comment{{Text: "WAIT: eng1 to land fx-b"}}, nil
		}
		goIdle(paneNamed(t, ui, "eng1"), now.Add(-35*time.Minute))
		bar := workBar(t, ui, now)
		if !strings.Contains(bar, "☾ fx-a") || !strings.Contains(bar, "eng1 idle 35m") || len(rec.all()) != 1 {
			t.Errorf("open wait: %q %q", bar, rec.all())
		}
		r.beads[1].Status = "closed"
		bar = workBar(t, ui, now.Add(time.Minute))
		if lines := rec.all(); strings.Contains(bar, "fx-a") || len(lines) != 2 || !strings.Contains(lines[1], "fx-b closed") {
			t.Errorf("target closing must end the wait: %q %q", bar, lines)
		}
	})
}

func TestWorkBar_OnlyAnExactNamedLocalAgentIsJudged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		r := &waitsRig{beads: []bdBead{
			{ID: "fx-a", Status: "in_progress", Assignee: "super", Metadata: json.RawMessage(`{"wait_on":"agent:eng1"}`)},
			{ID: "fx-b", Status: "waiting", Assignee: "super"},
			{ID: "fx-c", Status: "waiting"},
			{ID: "fx-d", Status: "waiting"},
			{ID: "fx-e", Status: "waiting", Metadata: json.RawMessage(`{"wait_on":"agent:eng1"}`)},
		}}
		ui, rec := waitsTUI(t, r)
		bdBeadComments = func(_ context.Context, _, id string) ([]progress.Comment, error) {
			switch id {
			case "fx-b":
				return []progress.Comment{{Text: "WAIT: super", CreatedAt: now.Add(-time.Hour)}, {Text: "WAIT (super): review by agent:eng1.", CreatedAt: now}}, nil
			case "fx-c":
				return []progress.Comment{{Text: "WAIT: the next start; owner super"}}, nil
			case "fx-d":
				return []progress.Comment{{Text: "WAIT: eng10 to answer"}}, nil
			}
			return nil, nil
		}
		goIdle(paneNamed(t, ui, "super"), now.Add(-time.Hour))
		if bar := workBar(t, ui, now); strings.Contains(bar, "fx-") || len(rec.all()) != 0 {
			t.Errorf("idle assignee or prose triggered a notice: %q %v", bar, rec.all())
		}
		goIdle(paneNamed(t, ui, "eng1"), now.Add(-time.Hour))
		old := statusClock
		t.Cleanup(func() { statusClock = old })
		var rotation string
		for i := 0; i < 3; i++ {
			at := now.Add(time.Minute + time.Duration(i)*10*time.Second)
			statusClock = func() time.Time { return at }
			rotation += workBar(t, ui, at)
		}
		for _, id := range []string{"▶ fx-a", "☾ fx-b", "☾ fx-e"} {
			if !strings.Contains(rotation, id) {
				t.Errorf("status rotation lacks %s: %q", id, rotation)
			}
		}
		workBar(t, ui, now.Add(2*time.Minute))
		lines := strings.Join(rec.all(), "\n")
		if len(rec.all()) != 3 || strings.Count(lines, "eng1 idle") != 3 ||
			!strings.Contains(lines, "▶ fx-a") || !strings.Contains(lines, "☾ fx-b") || !strings.Contains(lines, "☾ fx-e") {
			t.Errorf("want exactly the three waits naming eng1, got %q", lines)
		}
	})
}

func TestWorkBar_UnrelatedWordsAndRemotePanesStayQuiet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		r := &waitsRig{beads: []bdBead{{ID: "fx-a", Status: "waiting"}}}
		ui, rec := waitsTUI(t, r)
		goIdle(paneNamed(t, ui, "eng1"), now.Add(-time.Hour))
		ui.panes = append(ui.panes, &mockPaneView{name: "far", host: "box2", alive: true, activity: StateIdle})
		var comment string
		bdBeadComments = func(context.Context, string, string) ([]progress.Comment, error) {
			return []progress.Comment{{Text: comment}}, nil
		}
		for _, text := range []string{"WAIT: next start, owner eng1", "WAIT: agent:eng10", "WAIT: agent:far", "WAIT: subagent:eng1", "WAIT OVER: eng1", "WAIT (eng1): run:42"} {
			comment = text
			now = now.Add(time.Minute)
			if bar := workBar(t, ui, now); strings.Contains(bar, "fx-a") || len(rec.all()) != 0 {
				t.Fatalf("%q caused %q %v", text, bar, rec.all())
			}
		}
		comment = "WAIT (super): eng1 to decide"
		if bar := workBar(t, ui, now.Add(time.Minute)); !strings.Contains(bar, "☾ fx-a") || len(rec.all()) != 1 {
			t.Errorf("exact local role should fire: %q %v", bar, rec.all())
		}
	})
}
