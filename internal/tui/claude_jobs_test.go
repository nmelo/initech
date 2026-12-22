package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Reduced from Claude Code 2.1.348 and 2.1.353 transcripts. Identifiers,
// timestamps and payloads replaced. The task ID differs from the tool ID.
const (
	jobBash   = `{"type":"assistant","timestamp":"2026-01-01T12:00:01Z","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"call1","name":"Bash","input":{"run_in_background":true}}]}}`
	jobResult = `{"type":"user","timestamp":"2026-01-01T12:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"call1","content":"ok"}]},"toolUseResult":{"backgroundTaskId":"b123","interrupted":false}}`
	jobDone   = `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-01-01T12:00:05Z","content":"<task-notification>\n<task-id>b123</task-id>\n<tool-use-id>call1</tool-use-id>\n<output-file>file</output-file>\n<status>completed</status>\n<summary>done</summary>\n</task-notification>"}`
)

func jobSeat(t *testing.T) *Pane {
	t.Helper()
	p := turnPane(t, "seat")
	p.activity = StateIdle
	p.startedAt = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	return p
}

func TestClaudeJobs_WidthAndGridDoNotDecideActivity(t *testing.T) {
	for _, name := range []string{"cut at 35", "off grid"} {
		t.Run(name, func(t *testing.T) {
			p := jobSeat(t)
			turnLog(t, p, jobBash, jobResult, strings.NewReplacer("call1", "call2", "b123", "b456").Replace(jobResult), finishedReply)
			for _, cols := range []int{35, 80, 35} {
				mode := "  ⏵⏵ bypass permissions on · 2"
				if cols == 80 {
					mode += " shells · ← 2 agents · ↓ to manage"
				}
				if name == "off grid" {
					p.visible = false
					p.resizeFromMainLoop(0, 0)
					mode = ""
				} else {
					p.ResizeExact(24, cols)
				}
				turnRows(t, p, "✻ Done · 2 shells still running", mode)
				p.updateActivity()
				p.observeBackground(time.Now(), true, parseFooter(emuRowsBlocking(p.emu), p.emu.Width()))
				if got := p.Activity(); got != StateBackground || !paneKeptOnRight(p) {
					t.Errorf("width %d, state %v, want background and eligible", p.emu.Width(), got)
				}
			}
		})
	}
}

func TestClaudeJobs_EndBeatsStaleFooterAndRestartDropsHistory(t *testing.T) {
	for _, name := range []string{"ended", "restarted"} {
		t.Run(name, func(t *testing.T) {
			p := jobSeat(t)
			lines := []string{jobBash, jobResult, finishedReply}
			if name == "ended" {
				lines = append(lines, jobDone)
			} else {
				p.startedAt = p.startedAt.Add(time.Minute)
			}
			turnLog(t, p, lines...)
			turnRows(t, p, "", "  ⏵⏵ bypass permissions on · 1 shell")
			p.updateActivity()
			p.observeBackground(time.Now(), true, parseFooter(emuRowsBlocking(p.emu), 80))
			if got := p.Activity(); got != StateIdle {
				t.Fatalf("stale footer won: %v", got)
			}
		})
	}
}

func TestClaudeJobs_FollowsIDsAcrossFilesAndPartialWrites(t *testing.T) {
	p := jobSeat(t)
	p.jsonlRealDir = t.TempDir()
	var tail journalTail
	earlier := s484Transcript(t, p.jsonlDir, "before.jsonl", jobBash, jobResult, finishedReply)
	later := s484Transcript(t, p.jsonlRealDir, "after.jsonl", finishedReply)
	now := p.startedAt.Add(time.Minute)
	if err := os.Chtimes(later, now, now); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(earlier, now.Add(-time.Second), now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	p.journalTick(&tail)
	if p.Activity() != StateBackground {
		t.Error("lost the job in the older file at first poll")
	}
	part := strings.SplitAfterN(jobDone, "b123", 2)
	if err := os.WriteFile(later, []byte(finishedReply+"\n"+part[0]), 0600); err != nil {
		t.Fatal(err)
	}
	p.journalTick(&tail)
	if p.Activity() != StateBackground {
		t.Error("partial notice ended a job")
	}
	s484Transcript(t, p.jsonlRealDir, filepath.Base(later), finishedReply, jobDone)
	p.journalTick(&tail)
	if p.Activity() != StateIdle {
		t.Error("end in the next file did not close the job")
	}
	s484Transcript(t, p.jsonlDir, filepath.Base(earlier), jobBash, jobResult, finishedReply, jobResult)
	p.journalTick(&tail)
	if p.Activity() != StateIdle {
		t.Error("rereading a result reopened a finished job")
	}
}

func TestClaudeJobs_MonitorAndAsyncAgentSurviveClear(t *testing.T) {
	p := jobSeat(t)
	const monitor = `{"type":"user","timestamp":"2026-01-01T12:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"call2","content":"ok"}]},"toolUseResult":{"taskId":"m123","persistent":true,"timeoutMs":10000}}`
	const agent = `{"type":"user","timestamp":"2026-01-01T12:00:03Z","message":{"content":[{"type":"tool_result","tool_use_id":"call3","content":[{"type":"text","text":"ok"}]}]},"toolUseResult":{"agentId":"a123","isAsync":true,"status":"async_launched"}}`
	var tail journalTail
	old := s484Transcript(t, p.jsonlDir, "a.jsonl", monitor, agent, finishedReply)
	p.journalTick(&tail)
	if w, known := p.claudeJobCounts(); !known || w.shells != 0 || w.monitors != 1 || w.tasks != 1 {
		t.Fatalf("typed job counts: %+v %v", w, known)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	notice := strings.NewReplacer("b123", "m123", "completed", "stopped").Replace(jobDone)
	s484Transcript(t, p.jsonlDir, "b.jsonl", notice)
	p.journalTick(&tail)
	if got := p.Activity(); got != StateBackground {
		t.Fatalf("lost agent after /clear and monitor exit: %v", got)
	}
	s484Transcript(t, p.jsonlDir, "b.jsonl", notice, strings.NewReplacer("b123", "a123", "completed", "failed").Replace(jobDone))
	p.journalTick(&tail)
	if got := p.Activity(); got != StateIdle {
		t.Fatalf("failed agent left %v", got)
	}
}

func TestClaudeJobs_CutCountIsUnknownEvenBeforeTheRightMargin(t *testing.T) {
	zero := l6omInt(0)
	for _, partial := range []Footer{{Shells: zero, Monitors: zero}, {Shells: zero, Tasks: zero}, {Monitors: zero, Tasks: zero}} {
		if partial.fullyReadable() {
			t.Fatal("missing kind reported readable")
		}
	}
	if !(Footer{Shells: zero, Monitors: zero, Tasks: zero}).fullyReadable() {
		t.Fatal("explicit zero counts are readable")
	}
	var f Footer
	if !readModeLine("  ⏵⏵ bypass permissions on · 2", 35, &f) || f.Shells != nil || f.Monitors != nil || f.fullyReadable() {
		t.Fatalf("partial count reported as zero: %+v", f)
	}
}

func TestClaudeJobs_CountsAndKnownTrackOnlyConfirmedLaunches(t *testing.T) {
	p := jobSeat(t)
	var tail journalTail
	p.journalTick(&tail)
	if w, known := p.claudeJobCounts(); known || w.busy() {
		t.Fatalf("missing conversation: %+v %v", w, known)
	}
	s484Transcript(t, p.jsonlDir, "empty.jsonl")
	p.journalTick(&tail)
	if w, known := p.claudeJobCounts(); known || w.busy() {
		t.Fatalf("empty conversation: %+v %v", w, known)
	}
	stale := strings.NewReplacer("12:00:02", "11:59:59", "b123", "stale").Replace(jobResult)
	side := strings.NewReplacer(`"type":"user"`, `"type":"user","isSidechain":true`, "b123", "side").Replace(jobResult)
	syncAgent := strings.Replace(jobResult, `"backgroundTaskId":"b123"`, `"agentId":"sync","isAsync":false`, 1)
	turnLog(t, p, jobBash, stale, side, syncAgent, finishedReply)
	if w, known := p.claudeJobCounts(); !known || w.busy() {
		t.Fatalf("unconfirmed launch: %+v %v", w, known)
	}
	turnLog(t, p, jobResult, jobResult, strings.Replace(jobDone, "completed", "running", 1), finishedReply)
	if w, known := p.claudeJobCounts(); !known || w.shells != 1 || w.monitors+w.tasks != 0 || !w.since.Equal(p.startedAt.Add(2*time.Second)) {
		t.Fatalf("duplicate result or ongoing event: %+v %v", w, known)
	}
	const recorded = `{"type":"user","rowSource":"recorded","timestamp":"2026-01-01T12:00:06Z","message":{"content":"<task-notification>\n<task-id>b123</task-id>\n<status>killed</status>\n</task-notification>"}}`
	turnLog(t, p, recorded)
	if w, known := p.claudeJobCounts(); !known || w.busy() {
		t.Fatalf("killed: %+v %v", w, known)
	}
}
