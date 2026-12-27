package tui

import (
	"strings"
	"testing"
	"time"
)

// Reduced from Claude Code transcripts, identifiers and payloads replaced. No
// successful ScheduleWakeup result has been seen; its call is.
const (
	cronCall  = `{"type":"assistant","timestamp":"2026-01-01T11:00:01Z","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"cron1","name":"CronCreate","input":{"cron":"9 * * * *","prompt":"look","recurring":true}}]}}`
	cronMade  = `{"type":"user","timestamp":"2026-01-01T11:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"cron1","content":"Scheduled recurring job ab12 (9 * * * *). Session-only"}]},"toolUseResult":{"id":"ab12","humanSchedule":"hourly","recurring":true,"durable":false}}`
	cronText  = `{"type":"user","timestamp":"2026-01-01T11:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"cron1","content":"Scheduled recurring job ab12 (9 * * * *). Session-only"}]}}`
	cronEnd   = `{"type":"assistant","timestamp":"2026-01-01T12:10:01Z","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"cron2","name":"CronDelete","input":{"id":"ab12"}}]}}`
	cronEnded = `{"type":"user","timestamp":"2026-01-01T12:10:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"cron2","content":"Cancelled job ab12."}]},"toolUseResult":{"id":"ab12"}}`
	loopCall  = `{"type":"assistant","timestamp":"2026-01-01T12:10:00Z","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"loop1","name":"ScheduleWakeup","input":{"delaySeconds":1200,"prompt":"look"}}]}}`
	loopStop  = `{"type":"assistant","timestamp":"2026-01-01T12:11:00Z","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"loop2","name":"ScheduleWakeup","input":{"stop":true}}]}}`
	loopMade  = `{"type":"user","timestamp":"2026-01-01T12:11:01Z","message":{"content":[{"type":"tool_result","tool_use_id":"loop2","content":"ok"}]}}`

	lastingMonitor       = `{"type":"assistant","timestamp":"2026-01-01T12:00:02Z","message":{"stop_reason":"tool_use","content":[{"type":"tool_use","id":"mon1","name":"Monitor","input":{"command":"x","persistent":"true"}}]}}`
	lastingMonitorResult = `{"type":"user","timestamp":"2026-01-01T12:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"mon1","content":"ok"}]},"toolUseResult":{"taskId":"m1","persistent":true,"timeoutMs":0}}`
	lastingMonitorText   = `{"type":"user","timestamp":"2026-01-01T12:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"mon1","content":"Monitor started (task m1, persistent)."}]}}`
)

func failedResult(line string) string {
	return strings.Replace(line, `"type":"tool_result"`, `"type":"tool_result","is_error":true`, 1)
}

// What Claude says of its timers, in a process that started at 12:00.
func TestClaudeTimers_TheConversation(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 1, 1, h, m, 0, 0, time.UTC) }
	loopFailed := strings.Replace(strings.Replace(failedResult(loopMade), "loop2", "loop1", 1), "12:11:01", "12:10:01", 1)
	again := strings.Replace(loopCall, "loop1", "loop3", 1)
	for name, c := range map[string]struct {
		lines        []string
		now          time.Time
		live, unread bool
	}{
		"none":                              {nil, at(12, 30), false, false},
		"a cron from before a wake":         {[]string{cronCall, cronMade}, at(23, 0), true, false},
		"its result only as text":           {[]string{cronCall, cronText}, at(23, 0), true, false},
		"deleted":                           {[]string{cronCall, cronMade, cronEnd, cronEnded}, at(23, 0), false, false},
		"delete failed":                     {[]string{cronCall, cronMade, cronEnd, failedResult(cronEnded)}, at(23, 0), true, false},
		"delete without a result":           {[]string{cronCall, cronMade, cronEnd}, at(23, 0), true, true},
		"create failed":                     {[]string{cronCall, failedResult(cronMade)}, at(23, 0), false, false},
		"create without a result":           {[]string{cronCall}, at(23, 0), false, true},
		"a result nobody can read":          {[]string{cronCall, strings.Replace(cronText, "Scheduled recurring job ab12", "Done", 1)}, at(23, 0), false, true},
		"a loop":                            {[]string{loopCall}, at(13, 14), true, false},
		"a loop long over":                  {[]string{loopCall}, at(13, 16), false, false},
		"a loop refused":                    {[]string{loopCall, loopFailed}, at(12, 12), false, false},
		"a loop refused beside one that is": {[]string{again, loopCall, loopFailed}, at(12, 12), true, false},
		"a loop stopped":                    {[]string{loopCall, loopStop, loopMade}, at(12, 12), false, false},
		"a loop, its stop refused":          {[]string{loopCall, loopStop, failedResult(loopMade)}, at(12, 12), true, false},
		"a loop from before the process":    {[]string{strings.Replace(loopCall, "T12:10", "T11:59", 1)}, at(12, 1), false, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := jobSeat(t)
			turnLog(t, p, append(c.lines, finishedReply)...)
			if live, unread := p.timers.live(c.now), p.timers.unread(); live != c.live || unread != c.unread {
				t.Errorf("live %v, unread %v; want %v, %v", live, unread, c.live, c.unread)
			}
		})
	}
}

// Read again from its start, a conversation does not bring a deleted cron back.
func TestClaudeTimers_AReplayKeepsADeleteDeleted(t *testing.T) {
	p := jobSeat(t)
	lines := []string{cronCall, cronMade, cronEnd, cronEnded, finishedReply}
	turnLog(t, p, lines...)
	turnLog(t, p, lines[0], lines[1], finishedReply) // as a compact copy keeps it
	if p.timers.live(p.startedAt) || p.timers.unread() {
		t.Error("a deleted cron is back after a replay")
	}
}

// A monitor with a limit still ends at it.
func TestClaudeJobs_APersistentMonitorHasNoLimit(t *testing.T) {
	for name, c := range map[string]struct {
		call, result string
		open         bool
	}{
		"persistent":       {lastingMonitor, lastingMonitorResult, true},
		"only the call":    {lastingMonitor, lastingMonitorText, true},
		"not persistent":   {strings.Replace(lastingMonitor, `"true"`, "false", 1), strings.Replace(lastingMonitorResult, "true", "false", 1), false},
		"with a time only": {strings.Replace(lastingMonitor, `,"persistent":"true"`, "", 1), lastingMonitorText, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := jobSeat(t)
			turnLog(t, p, c.call, c.result, finishedReply)
			p.jobs.expireMonitors(p.startedAt.Add(8 * time.Hour))
			if got := p.jobs.counts.monitors == 1; got != c.open {
				t.Errorf("open after eight hours: %v, want %v", got, c.open)
			}
		})
	}
}
