package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Masked Claude Code compact API rows. There is no toolUseResult or
// timestamp on these copies. The link is the tool-use ID, not the job ID.
const compactShell = `{"hash":"masked","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call1","content":"Command running in background with ID: b123. Output file: file"}]},"sessionId":"local","type":"api-request-blob"}`
const compactMonitor = `{"hash":"masked","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call2","content":"Monitor started (task m123, timeout 60000ms)"}]},"sessionId":"local","type":"api-request-blob"}`
const compactAgent = `{"hash":"masked","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call3","content":[{"type":"text","text":"Async agent launched successfully.\nagentId: a123 (internal)"}]}]},"sessionId":"local","type":"api-request-blob"}`
const monitorCall = `{"type":"assistant","timestamp":"2026-01-01T12:00:01Z","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","name":"Monitor","id":"call2","input":{"timeout_ms":60000}}]}}`
const monitorResult = `{"type":"user","timestamp":"2026-01-01T12:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"call2","content":"Monitor started (task m123, timeout 60000ms)"}]},"toolUseResult":{"persistent":false,"taskId":"m123","timeoutMs":60000}}`
const agentCall = `{"type":"assistant","timestamp":"2026-01-01T12:00:01Z","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","name":"Agent","id":"call3","input":{"run_in_background":true}}]}}`
const agentResult = `{"type":"user","timestamp":"2026-01-01T12:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"call3","content":[{"type":"text","text":"Async agent launched successfully.\nagentId: a123"}]}]},"toolUseResult":{"agentId":"a123","isAsync":true,"status":"async_launched"}}`

func TestClaudeLaunch_CompactRowsKeepLiveJobsAt35Columns(t *testing.T) {
	for _, c := range []struct{ kind, call, result string }{
		{"shell", jobBash, compactShell}, {"monitor", monitorCall, compactMonitor}, {"agent", agentCall, compactAgent},
	} {
		t.Run(c.kind, func(t *testing.T) {
			p := jobSeat(t)
			p.safeGo = func(fn func()) { fn() }
			p.ResizeExact(24, 35)
			turnRows(t, p, "", "  ⏵⏵ bypass permissions on · 2")
			var tail journalTail
			s484Transcript(t, p.jsonlDir, "local.jsonl", c.call)
			p.journalTick(&tail)
			s484Transcript(t, p.jsonlDir, "local.jsonl", c.call, c.result, finishedReply)
			p.journalTick(&tail)
			p.updateActivity()
			w, known := p.claudeJobCounts()
			if !known || w.shells+w.monitors+w.tasks != 1 || p.Activity() != StateBackground || !w.since.Equal(p.startedAt.Add(time.Second)) {
				t.Errorf("compact %s: %+v, activity %v", c.kind, w, p.Activity())
			}
			ui := &TUI{panes: []PaneView{p}, projectRoot: t.TempDir()}
			if err := ui.suspendAgent(p.Name()); err == nil || p.IsSuspended() {
				t.Error("parked a live job at 35 columns")
			}
		})
	}
}

func TestClaudeLaunch_CompactReplayCannotRevivePriorProcess(t *testing.T) {
	p := jobSeat(t)
	old := strings.Replace(jobBash, "12:00:01", "11:59:59", 1)
	orphan := strings.NewReplacer("call1", "old", "b123", "b999").Replace(compactShell)
	turnLog(t, p, old, agentCall, compactShell, orphan, compactAgent, finishedReply)
	w, _ := p.claudeJobCounts()
	if w.shells != 0 || w.tasks != 1 {
		t.Fatalf("want only the current agent after replay, got %+v", w)
	}
}

func stopRecord(id string) string {
	return fmt.Sprintf(`{"type":"user","timestamp":"2026-01-01T12:00:07Z","message":{"content":[{"type":"tool_result","tool_use_id":"stop","content":"ok"}]},"toolUseResult":{"task_id":"%s","task_type":"local_bash","message":"Successfully stopped task: %s"}}`, id, id)
}

func launchTick(t *testing.T, p *Pane) func(time.Time) {
	t.Helper()
	p.pid = 100
	var clock time.Time
	d2sxSampler(t, &clock, func() (string, error) { return "100 1 10:00 claude\n101 100 09:30 sh\n102 101 00:02 git", nil })
	ui := &TUI{panes: []PaneView{p}}
	turnRows(t, p, "", "")
	return func(now time.Time) { clock = now; ui.modalMaintenance(now) }
}

func TestClaudeLaunch_TaskStopEndsEveryKindWithoutNotice(t *testing.T) {
	for _, tc := range []struct{ kind, id, result string }{
		{"shell", "b123", jobResult}, {"monitor", "m123", monitorResult}, {"agent", "a123", agentResult},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			p := jobSeat(t)
			tick := launchTick(t, p)
			turnLog(t, p, tc.result, stopRecord("other"), finishedReply)
			tick(p.startedAt.Add(6 * time.Second))
			if p.Activity() != StateBackground {
				t.Fatal("unrelated stop closed a live job")
			}
			turnLog(t, p, stopRecord(tc.id), finishedReply)
			tick(p.startedAt.Add(9 * time.Second))
			if p.Activity() != StateIdle || p.activityWarning(p.startedAt) != "" {
				t.Fatalf("TaskStop with an extra sh left %s %v", tc.kind, p.Activity())
			}
		})
	}
}

func TestClaudeLaunch_MonitorExpiresWithoutNoticeWithHelperShell(t *testing.T) {
	for _, tc := range []struct {
		name, call, result string
		duration           time.Duration
	}{
		{"explicit", monitorCall, monitorResult, 60 * time.Second},
		{"default", strings.Replace(monitorCall, `"timeout_ms":60000`, "", 1), strings.Replace(strings.Replace(monitorResult, `,"timeoutMs":60000`, "", 1), ", timeout 60000ms", "", 1), 5 * time.Minute},
		{"result takes precedence", monitorCall, strings.Replace(monitorResult, `"timeoutMs":60000`, `"timeoutMs":45000`, 1), 45 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := jobSeat(t)
			tick := launchTick(t, p)
			turnLog(t, p, tc.call, tc.result, finishedReply)
			end := p.startedAt.Add(2*time.Second + tc.duration)
			tick(end.Add(-time.Second))
			if p.Activity() != StateBackground {
				t.Fatal("early close")
			}
			tick(end)
			if p.Activity() != StateIdle || p.activityWarning(end) != "" {
				t.Fatalf("monitor without end notice at timeout, extra sh alive: %v", p.Activity())
			}
		})
	}
}

func TestClaudeLaunch_CompactTaskStopMustSucceed(t *testing.T) {
	p := jobSeat(t)
	const call = `{"type":"assistant","timestamp":"2026-01-01T12:00:03Z","message":{"content":[{"type":"tool_use","id":"stop","name":"TaskStop","input":{"task_id":"b123"}}]}}`
	raw, _ := json.Marshal(`{"message":"Successfully stopped task: b123","task_id":"b123","task_type":"local_bash"}`)
	stop := fmt.Sprintf(`{"type":"api-request-blob","hash":"masked","sessionId":"local","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"stop","content":%s}]}}`, raw)
	turnLog(t, p, jobResult, call, strings.Replace(stop, `"type":"tool_result"`, `"type":"tool_result","is_error":true`, 1), finishedReply)
	if p.Activity() != StateBackground {
		t.Fatal("failed stop closed a job")
	}
	turnLog(t, p, call, stop, finishedReply)
	if p.Activity() != StateIdle {
		t.Fatal("successful compact TaskStop left the shell open")
	}
}

// Some conversations contain only a compact call/result pair between
// timed records. The first occurrence fixes its position across replays.
func TestClaudeLaunch_CompactPairUsesItsFirstPosition(t *testing.T) {
	p := jobSeat(t)
	current := `{"type":"api-request","timestamp":"2026-01-01T12:00:01Z"}`
	old := strings.Replace(current, "12:00:01", "11:59:00", 1)
	call := `{"type":"api-request-blob","hash":"masked","sessionId":"local","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","id":"call1","input":{"run_in_background":true}}]}}`
	oldCall := strings.Replace(call, "call1", "old", 1)
	copy := strings.NewReplacer("call1", "old", "b123", "ancient").Replace(compactShell)
	oldResult := strings.NewReplacer("12:00:02", "11:59:30", "b123", "previous").Replace(jobResult)
	replay := strings.NewReplacer("call1", "alias", "b123", "previous").Replace(compactShell)
	turnLog(t, p, old, oldCall, oldResult, current, oldCall, copy, strings.Replace(call, "call1", "alias", 1), replay, call, compactShell, finishedReply)
	w, _ := p.claudeJobCounts()
	if w.shells != 1 || p.jobs.open["b123"].kind != "Bash" {
		t.Fatalf("want just the current compact pair: %+v", w)
	}
}

// Older Claude versions identify the recorded notice by turnOrigin.
func TestClaudeLaunch_LegacyAgentEndWithoutQueueRow(t *testing.T) {
	const notice = `{"type":"user","timestamp":"2026-01-01T12:00:08Z","promptSource":"system","turnOrigin":"task_notification","message":{"content":"<task-notification>\n<task-id>a123</task-id>\n<status>completed</status>\n</task-notification>"}}`
	p := jobSeat(t)
	turnLog(t, p, agentResult, strings.Replace(notice, "task_notification", "plain", 1), finishedReply)
	if p.Activity() != StateBackground {
		t.Fatal("ordinary text ended the agent")
	}
	turnLog(t, p, notice, finishedReply)
	if p.Activity() != StateIdle {
		t.Fatal("legacy terminal notice left the agent running")
	}
}

func TestClaudeLaunch_CompactMonitorUsesRequestTimeout(t *testing.T) {
	p := jobSeat(t)
	tick := launchTick(t, p)
	turnLog(t, p, strings.Replace(monitorCall, "60000", `"60000"`, 1), compactMonitor, finishedReply)
	tick(p.startedAt.Add(60 * time.Second))
	if p.Activity() != StateBackground {
		t.Fatal("expired before requested timeout")
	}
	tick(p.startedAt.Add(61 * time.Second))
	if p.Activity() != StateIdle {
		t.Fatal("request timeout was lost")
	}
}

func TestClaudeLaunch_DatedHistoryWinsAcrossReplayedFiles(t *testing.T) {
	p := jobSeat(t)
	const compactCall = `{"type":"api-request-blob","hash":"masked","sessionId":"local","message":{"role":"assistant","content":[{"type":"tool_use","id":"call1","name":"Bash","input":{"run_in_background":true}}]}}`
	// Replay in the first file is read before the original in the second.
	a := s484Transcript(t, p.jsonlDir, "copy.jsonl", agentCall, compactCall, compactShell, compactAgent, finishedReply)
	b := s484Transcript(t, p.jsonlDir, "original.jsonl", strings.Replace(jobResult, "12:00:02", "11:59:59", 1), finishedReply)
	for i, path := range []string{a, b} {
		at := p.startedAt.Add(time.Duration(i+1) * time.Hour)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	p.journalTick(&journalTail{})
	w, _ := p.claudeJobCounts()
	if w.shells != 0 || w.tasks != 1 {
		t.Fatalf("older dated result lost to a replay in another file: %+v", w)
	}
}
