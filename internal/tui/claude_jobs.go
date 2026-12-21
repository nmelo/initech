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

const missingJobTimeout = 30 * time.Second

// checkJobShells is independent of the screen read. Only a fresh sample
// containing Claude can establish absence. Repeated polls of one sample
// do not advance the timer. An agent lives inside Claude and has no shell.
func (p *Pane) checkJobShells(tree *procTree, starts []time.Time, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	j := &p.jobs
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
