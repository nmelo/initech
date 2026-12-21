package tui

import (
	"encoding/json"
	"strings"
	"time"
)

// A tool call requests a job. Its result confirms the launch and supplies
// the ID that Claude uses in notifications, even after a conversation change.
type claudeJobEvent struct {
	id    string
	kind  string // Bash, Monitor, Agent or empty for a terminal notification
	start time.Time
}

func claudeJobStart(raw json.RawMessage) *claudeJobEvent {
	var result struct {
		Shell      string `json:"backgroundTaskId"`
		Task       string `json:"taskId"`
		Persistent *bool  `json:"persistent"`
		Agent      string `json:"agentId"`
		Async      bool   `json:"isAsync"`
		Status     string `json:"status"`
	}
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &result) != nil {
		return nil
	}
	switch {
	case result.Shell != "":
		return &claudeJobEvent{id: result.Shell, kind: "Bash"}
	case result.Task != "" && result.Persistent != nil:
		return &claudeJobEvent{id: result.Task, kind: "Monitor"}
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
	known  bool
	open   map[string]claudeJobEvent
	closed map[string]bool
	counts backgroundWork
}

func (j *claudeJobs) observe(events []claudeJobEvent) {
	changed := false
	for _, e := range events {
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
}

// claudeJobCounts returns the open job counts and whether a conversation
// was read. A known empty ledger differs from a missing conversation.
func (p *Pane) claudeJobCounts() (backgroundWork, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.jobs.counts, p.jobs.known
}

// Only the newest file feeds turns and the journal. A result or notification
// in any file changed during this process still belongs to the job list.
type jobPoll struct {
	events []claudeJobEvent
	known  bool
}

func (poll *jobPoll) collect(entries []JournalEntry, started time.Time) {
	for _, e := range entries {
		if e.Sidechain {
			continue
		}
		poll.known = true
		if e.job == nil || e.Timestamp.IsZero() || e.Timestamp.Before(started) {
			continue
		}
		job := *e.job
		job.start = e.Timestamp
		poll.events = append(poll.events, job)
	}
}
