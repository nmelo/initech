package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/config"
)

const finishedReply = `{"type":"assistant","sessionId":"local","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"OK"}]}}`
const nextQuestion = `{"type":"user","sessionId":"local","message":{"content":"continue"}}`

func turnPane(t *testing.T, name string) *Pane {
	t.Helper()
	p := testPane(name)
	p.agentType = config.AgentTypeClaudeCode
	p.jsonlDir = t.TempDir()
	return p
}

func turnRows(t *testing.T, p *Pane, above, below string) {
	t.Helper()
	rule := strings.Repeat("─", p.emu.Width())
	paintRows(t, p, []string{above, "", rule, "❯", rule, below})
	p.lastOutputTime = time.Now()
	p.markFrameChanged()
}

func turnLog(t *testing.T, p *Pane, lines ...string) {
	t.Helper()
	s484Transcript(t, p.jsonlDir, "local.jsonl", lines...)
	p.journalTick(&journalTail{})
}

// Claude Code 2.1.348, Haiku. A single-column change from 81 to
// 80 was enough. Mouse modes were a separate read before the repaint.
func TestClaudeActivity_LiveExitDoesNotReadmitOnRedraw(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := turnPane(t, "right")
		p.emu.Write([]byte("\x1b[?1049h"))
		ui, _ := simTUI(t, 162, 44, testPane("left"), p)
		ui.layoutState.Focused = "left"
		ui.toggleLiveFocusSplit()
		if c, r := p.emuSize(); c != 81 || r != 40 {
			t.Fatalf("tile %dx%d, want 81x40", c, r)
		}
		turnLog(t, p, nextQuestion, finishedReply)
		turnRows(t, p, "⏺ OK", "  ⏵⏵ auto mode on")
		<-time.After(3 * time.Second)
		p.updateActivity()
		if p.Activity() != StateIdle {
			t.Fatal("finished pane did not go idle")
		}
		<-time.After(liveHoldDuration)
		ui.applyLayout()
		if c, r := p.emuSize(); c != 80 || r != 40 || len(ui.plan.Panes) != 1 {
			t.Fatalf("exit %dx%d plan %v", c, r, liveFocusPlan(ui))
		}
		p.emu.Write([]byte("\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1006h"))
		p.markFrameChanged()
		p.lastOutputTime = time.Now()
		p.updateActivity()
		turnRows(t, p, "⏺ OK", "  ⏵⏵ auto mode on")
		p.updateActivity()
		<-time.After(time.Second)
		ui.applyLayout()
		if got := liveFocusJoined(liveFocusPlan(ui)); got != "left" || p.Activity() != StateIdle {
			t.Fatalf("redraw readmitted a completed turn: plan %s, state %v", got, p.Activity())
		}
		p.emu.Write([]byte("\x1b]777;notify;Claude Code;Claude is waiting for your input\a"))
		p.markFrameChanged()
		p.lastOutputTime = time.Now()
		p.updateActivity()
		if p.Activity() != StateIdle {
			t.Error("idle notification woke the pane")
		}
		turnLog(t, p, nextQuestion, finishedReply, nextQuestion)
		p.updateActivity()
		ui.applyLayout()
		if p.Activity() != StateRunning || len(ui.plan.Panes) != 2 {
			t.Fatal("real next turn did not reclaim the tile")
		}
	})
}

func TestClaudeActivity_ConflictingOrMissingEvidenceKeepsWorking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := turnPane(t, "seat")
		turnRows(t, p, "", "")
		<-time.After(time.Minute)
		p.updateActivity()
		if p.Activity() != StateRunning {
			t.Error("no transcript read idle")
		}
		turnLog(t, p, nextQuestion, finishedReply)
		for _, row := range []string{"  esc to …", "  esc to interrupt", "  esc to inter…", "  auto mode on · esc to …"} {
			turnRows(t, p, "", row)
			<-time.After(3 * time.Second)
			p.updateActivity()
			if p.Activity() != StateRunning {
				t.Errorf("busy hint %q lost to a stale completion", row)
			}
		}
		for _, width := range []string{"32", "80"} {
			b, err := os.ReadFile(filepath.Join("testdata", "footer_corpus", "haiku312_state_running_w"+width+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			cols, _ := strconv.Atoi(width)
			p.ResizeExact(30, cols)
			paintRows(t, p, strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"))
			p.markFrameChanged()
			p.updateActivity()
			if p.Activity() != StateRunning {
				t.Errorf("working spinner at %s columns read idle", width)
			}
		}
		turnRows(t, p, "", "")
		p.updateActivity()
		if p.Activity() != StateIdle {
			t.Error("complete resting frame did not restore idle")
		}
		p.emu.Write([]byte("\x1b[2J\x1b[H"))
		p.markFrameChanged()
		turnLog(t, p, nextQuestion, finishedReply, nextQuestion)
		p.updateActivity()
		if p.Activity() != StateRunning {
			t.Fatal("new work during redraw read idle")
		}
	})
}

func TestClaudeActivity_EvidenceWarningAfterOneMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := turnPane(t, "seat")
		ui := newTestTUI(p)
		turnRows(t, p, "", "")
		check := func(want bool) {
			t.Helper()
			p.updateActivity()
			list, ok := ui.AllPanes()
			if !ok || len(list) != 1 {
				t.Fatal("missing list")
			}
			b, err := json.Marshal(list[0])
			if err != nil {
				t.Fatal(err)
			}
			var row map[string]any
			if err := json.Unmarshal(b, &row); err != nil {
				t.Fatal(err)
			}
			msg, present := row["activity_warning"]
			if present != want || (want && (msg == "" || row["activity"] != "running")) {
				t.Fatalf("warning after missing evidence: got %s, want present=%t", b, want)
			}
		}
		check(false)
		<-time.After(time.Minute - time.Nanosecond)
		check(false)
		<-time.After(time.Nanosecond)
		check(true)
		turnLog(t, p, nextQuestion, finishedReply)
		check(false)
	})
}

// The three workers remain in the same tiles through forty layout ticks.
// The other fifteen all have a completed turn, including the held left pane.
func TestClaudeActivity_FifteenFinishedThreeWorking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var panes []*Pane
		for i := 0; i < 18; i++ {
			p := turnPane(t, string(rune('a'+i)))
			p.emu.Write([]byte("\x1b[?1049h"))
			if i < 15 {
				turnLog(t, p, nextQuestion, finishedReply)
			} else {
				turnLog(t, p, nextQuestion)
			}
			panes = append(panes, p)
		}
		ui, _ := simTUI(t, 250, 84, panes...)
		ui.layoutState.Focused = "a"
		ui.toggleLiveFocusSplit()
		for _, p := range panes {
			turnRows(t, p, "", "")
		}
		<-time.After(liveHoldDuration)
		for tick := 0; tick < 55; tick++ {
			for i, p := range panes {
				p.updateActivity()
				want := StateIdle
				if i >= 15 {
					want = StateRunning
				}
				if p.Activity() != want {
					t.Fatalf("tick %d, %s: %v, want %v", tick, p.name, p.Activity(), want)
				}
			}
			before := [18][2]int{}
			for i, p := range panes {
				before[i][0], before[i][1] = p.emuSize()
			}
			ui.applyLayout()
			if tick >= 15 && liveFocusJoined(liveFocusPlan(ui)) != "a,p,q,r" {
				t.Fatalf("tick %d: plan %v", tick, liveFocusPlan(ui))
			}
			for i, p := range panes {
				c, r := p.emuSize()
				if before[i] != [2]int{c, r} {
					if tick >= 15 {
						t.Fatalf("tick %d: resized %s", tick, p.name)
					}
					turnRows(t, p, "", "")
				}
			}
			<-time.After(time.Second)
		}
	})
}

func TestClaudeActivity_BackgroundAndIdleAlarmSurviveRepaint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := turnPane(t, "seat")
		turnLog(t, p, nextQuestion, jobBash, jobResult, finishedReply)
		turnRows(t, p, "✻ Baked for 6s · done 7:40 PM", "  ⏸ manual mode on · 1 shell")
		p.updateActivity()
		one := 1
		p.observeBackground(time.Now(), true, Footer{Shells: &one, Monitors: &one})
		if p.Activity() != StateBackground {
			t.Fatalf("finished with live jobs: %v", p.Activity())
		}
		turnLog(t, p, nextQuestion, jobBash, jobResult, finishedReply, jobDone)
		zero := 0
		p.observeBackground(time.Now(), true, Footer{Shells: &zero, Monitors: &zero})
		events := makeEventCh()
		p.eventCh = events
		p.beadIDs = []string{"task"}
		p.beadAssignedAt = time.Now()
		p.idleWithBeadThreshold = time.Minute
		for range 62 {
			<-time.After(time.Second)
			turnRows(t, p, "⏺ OK", "")
			p.updateActivity()
		}
		if ev := drainEvents(events); len(ev) != 1 || ev[0].Type != EventAgentIdleWithBead {
			t.Fatalf("want one idle alarm during redraws, got %v", ev)
		}
	})
}

func TestClaudeActivity_TranscriptLossAndRecovery(t *testing.T) {
	p := turnPane(t, "seat")
	turnRows(t, p, "", "")
	var tail journalTail
	file := s484Transcript(t, p.jsonlDir, "local.jsonl", nextQuestion, finishedReply)
	check := func(want ActivityState) {
		t.Helper()
		p.journalTick(&tail)
		p.updateActivity()
		if p.Activity() != want {
			t.Fatalf("activity %s, want %s", p.Activity(), want)
		}
	}
	check(StateIdle)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check(StateRunning)
	s484Transcript(t, p.jsonlDir, "next.jsonl", nextQuestion, strings.Replace(finishedReply, `"local"`, `"local","isSidechain":true`, 1))
	check(StateRunning)
	s484Transcript(t, p.jsonlDir, "next.jsonl", nextQuestion)
	check(StateRunning)
	s484Transcript(t, p.jsonlDir, "next.jsonl", nextQuestion, finishedReply)
	check(StateIdle)
}

func TestClaudeActivity_InputBeforeJournalAndPartialRedraw(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := turnPane(t, "seat")
		turnLog(t, p, nextQuestion, finishedReply)
		turnRows(t, p, "", "")
		check := func(want ActivityState) {
			t.Helper()
			p.updateActivity()
			if got := p.Activity(); got != want {
				t.Fatalf("got %v want %v", got, want)
			}
		}
		check(StateIdle)
		p.lastMessageReceived = time.Now()
		check(StateRunning)
		<-time.After(3 * time.Second)
		check(StateIdle)
		p.noteOperatorKey()
		check(StateRunning)
		<-time.After(3 * time.Second)
		check(StateIdle)
		paintRows(t, p, []string{"──────────────────────────", "❯"})
		p.markFrameChanged()
		check(StateRunning)
		turnRows(t, p, "", "")
		check(StateIdle)
		turnLog(t, p, nextQuestion, finishedReply, `{"type":"assistant","message":{"stop_reason":"tool_use"}}`)
		check(StateRunning)
		<-time.After(time.Minute)
		check(StateRunning)
	})
}
