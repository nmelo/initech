package tui

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// A tool call requests a job. Its result confirms the launch and supplies
// the ID that Claude uses in notifications, even after a conversation change.
type claudeJobEvent struct {
	id      string
	kind    string // Bash, Monitor, Agent or empty for a terminal notification
	start   time.Time
	call    string
	timeout time.Duration
	// persistent is a monitor that runs until it is stopped. Claude reports
	// its timeoutMs as 0, which is no limit and not an unknown one.
	persistent bool
}

// Claude returns timeoutMs=300000 for a Monitor without timeout_ms.
const monitorDefaultTimeout = 5 * time.Minute

// A compact result has no timestamp. Keep the first location of the
// corresponding tool call even if Claude later replays the same history.
type jobCall struct {
	id, kind   string
	at         time.Time
	timeout    time.Duration
	persistent bool
}

func monitorTimeout(raw json.RawMessage) time.Duration {
	if len(raw) == 0 {
		return 0
	}
	ms, err := strconv.ParseInt(strings.Trim(string(raw), `"`), 10, 64)
	if err != nil || ms <= 0 || ms > int64((1<<63-1)/time.Millisecond) {
		return 0
	}
	return time.Duration(ms) * time.Millisecond
}

// Only match Claude's launch envelope in a successful tool_result.
// A filename, description or command that happens to mention an ID
// is never an instruction to open or close a job.
func resultJob(text string) *claudeJobEvent {
	var kind, rest string
	switch {
	case strings.HasPrefix(text, "Command running in background with ID: "):
		kind, rest = "Bash", strings.TrimPrefix(text, "Command running in background with ID: ")
	case strings.HasPrefix(text, "Monitor started (task "):
		kind, rest = "Monitor", strings.TrimPrefix(text, "Monitor started (task ")
	case strings.HasPrefix(text, "Async agent launched"):
		_, rest, _ = strings.Cut(text, "agentId: ")
		kind = "Agent"
	case strings.HasPrefix(text, `{"message":"Successfully stopped task: `):
		return claudeJobStart(json.RawMessage(text))
	default:
		return nil
	}
	id, _, _ := strings.Cut(rest, " ")
	if n := strings.IndexAny(id, ",.\n\r\t)"); n >= 0 {
		id = id[:n]
	}
	if id == "" {
		return nil
	}
	return &claudeJobEvent{id: id, kind: kind}
}

func claudeJobStart(raw json.RawMessage) *claudeJobEvent {
	var result struct {
		Shell      string          `json:"backgroundTaskId"`
		Task       string          `json:"taskId"`
		Persistent *bool           `json:"persistent"`
		Agent      string          `json:"agentId"`
		Async      bool            `json:"isAsync"`
		Status     string          `json:"status"`
		Timeout    json.RawMessage `json:"timeoutMs"`
		Stopped    string          `json:"task_id"`
		Message    string          `json:"message"`
	}
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &result) != nil {
		return nil
	}
	switch {
	case result.Stopped != "" && strings.HasPrefix(result.Message, "Successfully stopped task: "):
		return &claudeJobEvent{id: result.Stopped}
	case result.Shell != "":
		return &claudeJobEvent{id: result.Shell, kind: "Bash"}
	case result.Task != "" && result.Persistent != nil:
		return &claudeJobEvent{id: result.Task, kind: "Monitor", timeout: monitorTimeout(result.Timeout), persistent: *result.Persistent}
	case result.Agent != "" && (result.Async || result.Status == "async_launched"):
		return &claudeJobEvent{id: result.Agent, kind: "Agent"}
	}
	return nil
}

// Claude enqueues a notification and may also record it as a user row.
// A monitor event has an ID too, but no terminal status. Do not search
// summaries, tool output or ordinary prose for a quoted notification.
func claudeJobEnd(text string) *claudeJobEvent {
	body, ok := strings.CutPrefix(strings.TrimSpace(text), "<task-notification>")
	if !ok {
		return nil
	}
	body, _, _ = strings.Cut(body, "<summary>")
	body, _, _ = strings.Cut(body, "<event>")
	field := func(tag string) string {
		_, rest, ok := strings.Cut(body, "<"+tag+">")
		if !ok {
			return ""
		}
		value, _, ok := strings.Cut(rest, "</"+tag+">")
		if !ok {
			return ""
		}
		return strings.TrimSpace(value)
	}
	switch field("status") {
	case "completed", "failed", "stopped", "killed":
		if id := field("task-id"); id != "" {
			return &claudeJobEvent{id: id}
		}
	}
	return nil
}

// One ledger per pane process. Closed IDs cannot be reopened by a file
// replay, or by reading a start after its notice in a different file.
// Only IDs, kinds and times survive a poll. Protected by Pane.mu.
type claudeJobs struct {
	known                   bool
	open                    map[string]claudeJobEvent
	closed                  map[string]bool
	counts                  backgroundWork
	missing                 map[string]bool // Shell jobs closed by the tree, awaiting a late notification.
	absentSince, lastAbsent time.Time
	newestLaunch            time.Time // Shell or monitor. Ignore samples taken before this job.
	processSince            time.Time // Oldest shell when the process and journal counts agree.
}

func (j *claudeJobs) observe(events []claudeJobEvent) {
	changed := false
	for _, e := range events {
		if e.kind == "" {
			delete(j.missing, e.id)
		}
		if j.closed[e.id] {
			continue
		}
		if e.kind == "" {
			if j.closed == nil {
				j.closed = make(map[string]bool)
			}
			j.closed[e.id] = true
			delete(j.open, e.id)
		} else {
			if _, exists := j.open[e.id]; exists {
				continue
			}
			if j.open == nil {
				j.open = make(map[string]claudeJobEvent)
			}
			j.open[e.id] = e
			if e.kind != "Agent" {
				j.absentSince = time.Time{}
				if e.start.After(j.newestLaunch) {
					j.newestLaunch = e.start
				}
			}
		}
		changed = true
	}
	if changed {
		j.recount()
	}
}

func (j *claudeJobs) recount() {
	w := backgroundWork{}
	for _, job := range j.open {
		switch job.kind {
		case "Bash":
			w.shells++
		case "Monitor":
			w.monitors++
		case "Agent":
			w.tasks++
		}
		if w.since.IsZero() || job.start.Before(w.since) {
			w.since = job.start
		}
	}
	j.counts = w
	j.processSince = time.Time{}
}

// claudeJobCounts returns the open job counts and whether a conversation
// was read. A known empty ledger differs from a missing conversation.
func (p *Pane) claudeJobCounts() (backgroundWork, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.alive {
		return backgroundWork{}, false
	}
	return p.jobs.counts, p.jobs.known
}

// Only the newest file feeds turns and the journal. A result or notification
// in any file changed during this process still belongs to the job list.
type jobPoll struct {
	events []claudeJobEvent
	timers []claudeTimerEvent
	known  bool
	// entries counts the records read, of any kind.
	entries int
}

// jobHistory belongs to the journal worker. Position is per file, since
// another conversation's last timestamp cannot date the start of this one.
type jobHistory struct {
	position map[string]time.Time
	calls    map[string]jobCall
}

func (poll *jobPoll) collect(h *jobHistory, file string, entries []JournalEntry, started time.Time) {
	if h.position == nil {
		h.position = make(map[string]time.Time)
		h.calls = make(map[string]jobCall)
	}
	at := h.position[file]
	for _, e := range entries {
		poll.entries++
		poll.collectTimers(e, at, started)
		if e.Sidechain {
			continue
		}
		poll.known = true
		if !e.Timestamp.IsZero() {
			at = e.Timestamp
		}
		for _, call := range e.calls {
			if _, known := h.calls[call.id]; !known {
				call.at = at
				h.calls[call.id] = call
			}
		}
		if e.job != nil {
			poll.record(h, *e.job, e.Timestamp, started)
		}
		for _, job := range e.results {
			poll.record(h, job, e.Timestamp, started)
		}
	}
	h.position[file] = at
}

func (poll *jobPoll) record(h *jobHistory, job claudeJobEvent, at, started time.Time) {
	call := h.calls[job.call]
	if at.IsZero() {
		// An undated result by itself may be an old API replay. A
		// matching earlier call must establish its place in this process.
		if call.at.IsZero() || (call.kind != job.kind && !(call.kind == "TaskStop" && job.kind == "")) {
			return
		}
		at = call.at
	}
	if at.Before(started) || (!call.at.IsZero() && call.at.Before(started)) {
		// Remember the ID as closed, even when another file delivered
		// a compact copy before we reached the original record.
		poll.events = append(poll.events, claudeJobEvent{id: job.id})
		return
	}
	job.start = at
	job.persistent = job.persistent || call.persistent
	if job.kind == "Monitor" && job.timeout == 0 && !job.persistent {
		job.timeout = call.timeout
		if job.timeout == 0 {
			job.timeout = monitorDefaultTimeout
		}
	}
	poll.events = append(poll.events, job)
}

func (j *claudeJobs) expireMonitors(now time.Time) {
	if j.counts.monitors == 0 {
		return
	}
	var ends []claudeJobEvent
	for id, job := range j.open {
		if job.kind == "Monitor" && !job.persistent && !now.Before(job.start.Add(job.timeout)) {
			ends = append(ends, claudeJobEvent{id: id})
		}
	}
	j.observe(ends)
}

const missingJobTimeout = 30 * time.Second

// checkJobShells is independent of the screen read. Only a fresh sample
// containing Claude can establish absence. Repeated polls of one sample
// do not advance the timer. An agent lives inside Claude and has no shell.
func (p *Pane) checkJobShells(now time.Time, tree *procTree, starts []time.Time, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	j := &p.jobs
	j.expireMonitors(now)
	n := j.counts.shells + j.counts.monitors
	j.processSince = time.Time{}
	if !p.alive || !ok || n == 0 || tree.taken.Before(j.newestLaunch) {
		j.absentSince = time.Time{}
		return
	}
	if len(starts) > 0 {
		j.absentSince = time.Time{}
		// Extra shells can be foreground commands or hooks. In that
		// case retain the age of the confirmed launch.
		if len(starts) == n {
			j.processSince = starts[0]
			for _, start := range starts[1:] {
				if start.Before(j.processSince) {
					j.processSince = start
				}
			}
			for _, job := range j.open {
				if job.kind == "Agent" && job.start.Before(j.processSince) {
					j.processSince = job.start
				}
			}
		}
		return
	}
	at := tree.taken
	if j.absentSince.IsZero() || at.Sub(j.lastAbsent) > treeMaxAge || at.Before(j.lastAbsent) {
		j.absentSince = at
	}
	j.lastAbsent = at
	if at.Sub(j.absentSince) < missingJobTimeout {
		return
	}
	for id, job := range j.open {
		if job.kind == "Agent" {
			continue
		}
		if j.missing == nil {
			j.missing = make(map[string]bool)
		}
		if j.closed == nil {
			j.closed = make(map[string]bool)
		}
		j.missing[id], j.closed[id] = true, true
		delete(j.open, id)
	}
	j.recount()
	j.absentSince = time.Time{}
}
