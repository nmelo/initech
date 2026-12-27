package tui

import (
	"encoding/json"
	"strings"
	"time"
)

// Claude can set timers for itself: CronCreate and a self-paced loop
// (ScheduleWakeup). They fire inside its process, so an agent put to sleep
// misses them. They are kept apart from its jobs because a cron is not one:
// a job ends with the process, a cron goes on when the conversation resumes.

// wakeupLongest is the longest ScheduleWakeup waits, with a margin for the
// turn it starts to show.
const wakeupLongest = time.Hour + 5*time.Minute

// claudeTimerEvent is a timer call or the result of any call; the ledger
// knows which results belong to a timer.
type claudeTimerEvent struct {
	kind   string // CronCreate, CronDelete, ScheduleWakeup, stop, or empty for a result
	call   string
	id     string // the cron: named by a delete call and by a create result
	failed bool
	at     time.Time
	old    bool // recorded before this process started
}

// jsonTrue reads a switch Claude wrote as true or as "true".
func jsonTrue(raw json.RawMessage) bool {
	return strings.Trim(string(raw), `"`) == "true"
}

func timerCall(name, call string, id, stop json.RawMessage) claudeTimerEvent {
	e := claudeTimerEvent{kind: name, call: call}
	switch {
	case name == "CronDelete":
		_ = json.Unmarshal(id, &e.id)
	case name == "ScheduleWakeup" && jsonTrue(stop):
		e.kind = "stop"
	}
	return e
}

// timerResult reads the cron's ID from the result's fields, or from its text
// where a compact record kept only that: "Scheduled recurring job <id> (...".
func timerResult(call string, failed bool, fields json.RawMessage, text string) claudeTimerEvent {
	e := claudeTimerEvent{call: call, failed: failed}
	var r struct {
		ID        string `json:"id"`
		Recurring *bool  `json:"recurring"`
	}
	if len(fields) > 0 && fields[0] == '{' && json.Unmarshal(fields, &r) == nil && r.Recurring != nil {
		e.id = r.ID
	}
	if e.id == "" && strings.HasPrefix(text, "Scheduled ") {
		if _, rest, ok := strings.Cut(text, " job "); ok {
			e.id, _, _ = strings.Cut(rest, " ")
		}
	}
	return e
}

func (poll *jobPoll) collectTimers(e JournalEntry, at, started time.Time) {
	if !e.Timestamp.IsZero() {
		at = e.Timestamp
	}
	for _, t := range e.timers {
		t.at, t.old = at, at.Before(started)
		poll.timers = append(poll.timers, t)
	}
}

// claudeTimers is what one agent's conversation says of its timers.
// Protected by Pane.mu.
type claudeTimers struct {
	open, closed map[string]bool             // crons by ID
	calls        map[string]claudeTimerEvent // timer calls without a result so far
	wakeups      map[string]time.Time        // self-paced loops, by call: when each has surely fired
}

func (l *claudeTimers) observe(events []claudeTimerEvent) {
	for _, e := range events {
		switch e.kind {
		case "ScheduleWakeup":
			// The loop ends with its process. Its call counts at once: no
			// successful result has been seen to read.
			if e.old {
				continue
			}
			if l.wakeups == nil {
				l.wakeups = make(map[string]time.Time)
			}
			l.wakeups[e.call] = e.at.Add(wakeupLongest)
			l.keep(e)
		case "stop", "CronCreate", "CronDelete":
			l.keep(e)
		case "":
			call, ok := l.calls[e.call]
			if !ok {
				continue
			}
			l.settle(call, e)
		}
	}
}

func (l *claudeTimers) keep(e claudeTimerEvent) {
	if l.calls == nil {
		l.calls = make(map[string]claudeTimerEvent)
	}
	l.calls[e.call] = e
}

func (l *claudeTimers) settle(call, result claudeTimerEvent) {
	switch {
	case result.failed:
		delete(l.wakeups, call.call)
	case call.kind == "stop":
		clear(l.wakeups)
	case call.kind == "CronDelete":
		if l.closed == nil {
			l.closed = make(map[string]bool)
		}
		l.closed[call.id] = true
		delete(l.open, call.id)
	case call.kind == "CronCreate" && result.id == "":
		return // stays without a readable result
	case call.kind == "CronCreate" && !l.closed[result.id]:
		if l.open == nil {
			l.open = make(map[string]bool)
		}
		l.open[result.id] = true
	}
	delete(l.calls, call.call)
}

// live reports a timer that may still fire.
func (l *claudeTimers) live(now time.Time) bool {
	for _, fired := range l.wakeups {
		if now.Before(fired) {
			return true
		}
	}
	return len(l.open) > 0
}

// unread reports a cron call whose result could not be read, so whether it
// made or ended a timer is not known.
func (l *claudeTimers) unread() bool {
	for _, c := range l.calls {
		if c.kind == "CronCreate" || c.kind == "CronDelete" {
			return true
		}
	}
	return false
}
