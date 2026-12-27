// pane_journal.go contains JSONL session file watching, entry parsing,
// activity state derivation, and event detection (bead claims, completions,
// stalls, stuck loops). The watchJSONL goroutine polls for new entries and
// feeds them into the pane's ring buffer and event detectors.
package tui

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// watchJSONL polls for new JSONL entries in the session directory and feeds
// them into the pane's journal ring buffer and event detectors.
func (p *Pane) watchJSONL() {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	var tail journalTail
	for {
		<-ticker.C

		p.mu.Lock()
		alive := p.alive
		p.mu.Unlock()
		if !alive {
			return
		}
		p.journalTick(&tail)
	}
}

// journalTail is where watchJSONL is in the session directory: the file it
// reads, how far, and whether that file's first read is still to come.
type journalTail struct {
	jobs          jobHistory
	jobOffsets    map[string]int64 // Complete lines already read, including earlier conversations.
	beforeCommand claudeTurn       // Until the next record, possibly in the next poll.
	turn          claudeTurn
	file          string
	offset        int64
	started       bool           // The current file has been read once (its history loaded).
	modelPending  []JournalEntry // Records whose session is not yet known to be the seat's.
}

// journalTick is one poll of watchJSONL: it reads what the newest transcript
// gained since the last tick into the journal, the session id, the context
// reading and the detectors.
func (p *Pane) journalTick(t *journalTail) {
	lastFile, lastOffset, initialRead := t.file, t.offset, !t.started
	var complete bool
	var jobs jobPoll
	defer func() {
		t.file, t.offset, t.started = lastFile, lastOffset, !initialRead
		if p.usesClaudeTurns() {
			p.mu.Lock()
			p.jobs.known = p.jobs.known || jobs.known
			p.jobs.observe(jobs.events)
			p.timers.observe(jobs.timers)
			p.journalReads += jobs.entries
			p.turn = t.turn
			if !complete {
				p.turn = turnUnknown
			}
			p.mu.Unlock()
		}
	}()
	if len(t.modelPending) > 0 {
		p.observeModel(t, nil) // Claude Code may name their session by now
	}
	// Find the most recently modified .jsonl file in the session dir.
	file := p.pollTranscripts(t, &jobs)
	if file == "" {
		// A fresh conversation can have no file until its first turn.
		// Losing a file we were reading is not evidence of a fresh start.
		if p.usesClaudeTurns() && lastFile == "" {
			t.turn, t.beforeCommand = turnNone, turnUnknown
			complete = true
		}
		return
	}

	// File rotation: new file -> reset offset. Mark as initial read
	// so the first batch of entries doesn't trigger bead detection
	// (prevents ghost beads from stale --continue session history).
	if file != lastFile {
		lastFile = file
		lastOffset = 0
		t.turn, t.beforeCommand = turnNone, turnUnknown
		initialRead = true
		p.resetSessionUsage() // a new file (/clear, a new session) starts empty
	}

	// Check file size. Truncation (size < offset) -> reset.
	info, err := os.Stat(file)
	if err != nil {
		return
	}
	size := info.Size()
	if size < lastOffset {
		lastOffset = 0
		t.turn, t.beforeCommand = turnNone, turnUnknown
		p.resetSessionUsage()
	}
	if size == lastOffset {
		complete = true
		p.runDetectors(nil) // stall/stuck checks run every tick
		return
	}

	// Read new entries from offset.
	entries, newOffset := recentJSONLEntries(file, lastOffset)
	complete = newOffset >= size
	lastOffset = newOffset
	if p.usesClaudeTurns() {
		if lastOffset == 0 {
			delete(t.jobs.position, file)
		}
		jobs.collect(&t.jobs, file, entries, p.startedAt)
		t.jobOffsets[file] = newOffset
		t.observeTurn(entries, p.startedAt)
	}

	if len(entries) > 0 {
		p.noteSessionID(entries)
		p.noteSessionUsage(entries)
		if p.usesClaudeTurns() {
			p.observeModel(t, entries)
		}
		p.mu.Lock()
		// Append to ring buffer.
		for _, e := range entries {
			if len(p.journal) >= journalRingSize {
				p.journal = p.journal[1:]
			}
			p.journal = append(p.journal, e)
		}
		p.mu.Unlock()

		// Bead auto-detection: only run on entries written AFTER the pane
		// started watching. The initial read loads history from prior
		// --continue sessions; those old bd update commands would set ghost
		// bead IDs that no longer exist (ini-anv).
		if p.eventCh != nil && !initialRead {
			p.applyBeadDetection(entries)
		}
	}

	if initialRead {
		initialRead = false
		// Still run detectors to initialize stall/stuck state, but entries
		// from the initial read are not treated as "new" for detection.
		p.runDetectors(nil)
	} else {
		p.runDetectors(entries)
	}
}

// applyBeadDetection runs detectBeadClaim on entries from the current session
// and applies the result: sets or clears the pane's bead display and emits
// an event if appropriate. Entries older than the pane's startup time are
// filtered out to prevent stale bead IDs from prior sessions (ini-6hz).
// Must be called outside p.mu (it acquires the lock internally via SetBead).
func (p *Pane) applyBeadDetection(entries []JournalEntry) {
	if !p.cfg.BeadsEnabled {
		return
	}
	// Filter to entries from this session only.
	var current []JournalEntry
	for _, e := range entries {
		if !e.Timestamp.IsZero() && e.Timestamp.Before(p.startedAt) {
			continue
		}
		current = append(current, e)
	}
	if len(current) == 0 {
		return
	}
	beadID, clear := detectBeadClaim(current)
	switch {
	case clear:
		// Only apply the clear if it targets the bead currently displayed
		// (or its target can't be determined). detectBeadClaim's clear
		// signal is bead-ID-agnostic -- it just says "a ready_for_qa
		// happened" -- so without this check, a DELAYED read of the
		// agent's own self-report finishing a PRIOR bead can wipe out a
		// bead an external dispatch (initech bead --agent) set moments
		// earlier for a DIFFERENT bead, since watchJSONL's 500ms poll can
		// read that stale entry after the external SetBead already landed
		// (ini-cs7).
		if target := clearTargetBeadID(current); target == "" || target == p.BeadID() {
			p.SetBead("", "")
		}
	case beadID != "":
		p.SetBead(beadID, "")
		EmitEvent(p.eventCh, AgentEvent{
			Type:   EventBeadClaimed,
			Pane:   p.name,
			BeadID: beadID,
			Detail: p.name + " claimed " + beadID,
		})
	}
}

// clearTargetBeadID returns the bead ID targeted by the most recent
// ready_for_qa clear signal in entries, or "" if none is found or it can't
// be parsed. Mirrors detectBeadClaim's own clear-detection condition and
// reuses extractBeadID's parsing, kept as a separate, narrowly-scoped
// function rather than changing detectBeadClaim's own return contract
// (which several existing tests assert returns "" on a clear signal) --
// this only answers "which bead was this specific clear command for" for
// applyBeadDetection's own guard against clobbering a different, more
// recently displayed bead (ini-cs7).
func clearTargetBeadID(entries []JournalEntry) string {
	var target string
	for _, e := range entries {
		if e.Type != "tool_result" || e.ExitCode != 0 || e.ToolName != "Bash" {
			continue
		}
		content := e.Content
		if !strings.Contains(content, "bd update") {
			continue
		}
		if strings.Contains(content, "--status ready_for_qa") || strings.Contains(content, "--status=ready_for_qa") {
			target = extractBeadID(content)
		}
	}
	return target
}

// ptyIdleTimeout is the short byte-silence threshold. Claude uses
// the same interval to bridge input to the first sign of its next turn.
const ptyIdleTimeout = 2 * time.Second

// ptyIdleTimeoutCodex is the idle threshold for Codex and OpenCode agents.
// These agents have natural 5-10s pauses between tool calls with no spinner,
// so the 2s Claude Code threshold fires false positives. 15s accommodates
// normal inter-tool-call gaps without masking genuinely stuck agents.
const ptyIdleTimeoutCodex = 15 * time.Second

// tintHoldWindow is how long the running-pane background tint persists after the
// last StateRunning observation before fading to neutral (ini-zmzg). It is
// deliberately much longer than ptyIdleTimeout (the 2s/15s dot
// timing, which is unchanged) so brief output pauses don't strobe the whole
// pane background green<->neutral. Sits at the stable end of the spec's 10-15s
// range.
const tintHoldWindow = 12 * time.Second

// defaultIdleWithBeadThreshold is how long a pane must be silent (no PTY
// output) before an idle-with-bead notification fires. This is deliberately
// much longer than ptyIdleTimeout (2s/15s for the activity bar) because
// agents regularly pause 5-30s during thinking, tool approval, and file reads.
const defaultIdleWithBeadThreshold = 60 * time.Second

// idleNotifyCooldown is the minimum time between EventAgentIdleWithBead
// emissions for a single pane. Prevents notification spam from burst output
// patterns that straddle the idle threshold.
const idleNotifyCooldown = 60 * time.Second

// effectiveIdleTimeout returns the idle threshold for this pane's agent type.
// Codex/OpenCode agents get a longer threshold because they pause 5-10s
// between tool calls with no spinner output.
func (p *Pane) effectiveIdleTimeout() time.Duration {
	if config.IsCodexLikeAgentType(p.agentType) {
		return ptyIdleTimeoutCodex
	}
	return ptyIdleTimeout
}

// updateActivity runs once per maintenance tick. Read screens before
// taking mu. Claude uses the latest turn and its input frame. Codex and
// the other signature readers have their own screen rules. Remaining
// panes use byte recency. Raw PTY timing stays available to delivery.
func (p *Pane) updateActivity() {
	claude := p.usesClaudeTurns()
	var screen claudeFrameState
	if claude {
		screen = p.claudeScreenState()
	}
	reader := p.agentReader()
	useSig := reader != noAgentReader
	sigState, sigOK := StateRunning, false
	var cut bool
	var terminals, looked bool
	if useSig {
		if rows, ok := tryScreenRows(p); ok {
			f := p.agentFrameFrom(rows)
			terminals, looked = f.background > 0, f.box
			switch {
			case f.dialog:
				sigState, sigOK = StateWaitingInput, true
			case f.busy:
				sigState, sigOK = StateRunning, true
			case f.codexCut:
				cut = true
			case f.box:
				sigState, sigOK = StateIdle, true
			}
		}
	}

	p.mu.Lock()
	now := time.Now()
	if looked {
		p.codexBackground = terminals
	}

	prev := p.activity
	if claude && (!p.alive || !p.waitingSince.IsZero()) {
		p.emptySince = time.Time{}
		p.evidenceMissingSince = time.Time{}
		p.sigIdleSince = time.Time{}
	}
	if !p.alive {
		if p.suspended {
			p.activity = StateSuspended
		} else {
			p.activity = StateDead
		}
		p.recordActivityTransition(prev, activityByLiveness)
		p.mu.Unlock()
		return
	}
	silenceDur := now.Sub(p.lastOutputTime)
	decidedBy := activityByByteRecency
	switch {
	case !p.waitingSince.IsZero():
		// Waiting on the operator OUTRANKS byte recency, and the order here is
		// load-bearing (ini-2x8.1). An open dialog keeps repainting -- spinner,
		// cursor, box redraw -- so bytes keep arriving and the recency test below
		// would call it StateRunning on the very next tick, erasing the state a
		// tick after the detector set it. That is the recorded codex gap
		// verbatim: a permission dialog reading as running despite no work. The
		// whole point of this state is that it is NOT derived from byte flow, so
		// nothing derived from byte flow may overwrite it.
		p.activity = StateWaitingInput
		decidedBy = activityByWaitingInput
	case claude:
		decidedBy = activityByClaudeTurn
		p.activity = p.claudeActivity(screen, now)
		if p.activity == StateIdle {
			if p.sigIdleSince.IsZero() {
				p.sigIdleSince = now
			}
			silenceDur = now.Sub(p.sigIdleSince)
		} else {
			p.sigIdleSince = time.Time{}
			silenceDur = 0
		}
	case useSig:
		decidedBy = activityByCodexScreen
		switch {
		case sigOK:
			p.activity = sigState
		case !cut && silenceDur >= p.effectiveIdleTimeout():
			// A clipped spinner holds the previous state even in silence.
			// Otherwise byte silence stays sufficient for idle (a Codex
			// build that stops animating, or a frame the signature does not
			// know, must not read as running forever -- that is this bug in
			// the other direction); it is just no longer NECESSARY.
			p.activity = StateIdle
			decidedBy = activityByByteRecency
		case p.activity != StateRunning && p.activity != StateIdle:
			// Nothing to hold: a dialog just closed, or the pane is new (the
			// zero state). Running until the screen says otherwise -- the
			// same default a fresh pane has always had.
			p.activity = StateRunning
		default:
			// Neither signature, bytes still flowing: hold the last state
			// (pm's table, row 4) rather than flap on a transient frame.
		}
		// The idle-with-bead clock cannot be byte silence alone for a pane
		// whose bytes never stop (AC4): while idle it is the LONGER of byte
		// silence and time since the signature first said idle; running
		// clears it.
		if p.activity == StateIdle {
			if p.sigIdleSince.IsZero() {
				p.sigIdleSince = now
			}
			if sigIdle := now.Sub(p.sigIdleSince); sigIdle > silenceDur {
				silenceDur = sigIdle
			}
		} else {
			p.sigIdleSince = time.Time{}
			silenceDur = 0
		}
	case silenceDur < p.effectiveIdleTimeout():
		p.activity = StateRunning
	default:
		p.activity = StateIdle
	}
	p.recordActivityTransition(prev, decidedBy)

	// Track conviction scoring edges.
	if prev != StateRunning && p.activity == StateRunning {
		p.activeRunStart = now
		p.activeRunBytes = 0
	}

	// Reset idle-with-bead flag when output resumes.
	if p.activity == StateRunning {
		p.idleBeadNotified = false
		// Hold the background tint past this running observation. The bump
		// only happens while StateRunning (agent-type-aware via
		// effectiveIdleTimeout), so the tint layers a longer, stable window on
		// top of the responsive 2s dot signal — it won't strobe during
		// bursty output (ini-zmzg AC-2).
		p.tintUntil = now.Add(tintHoldWindow)
	}

	var idleEvent *AgentEvent
	primaryBead := p.primaryBeadLocked()
	// Fire idle-with-bead once when silence exceeds the bead threshold.
	// Threshold of 0 disables entirely. The flag prevents re-firing every
	// tick; cooldown is a secondary safety net. The beadAssignedAt grace
	// window prevents false positives when a bead is assigned to an agent
	// that was already idle — the threshold is measured from assignment
	// time, not from last output (ini-t42).
	// An agent blocked on the operator must NOT also fire idle-with-bead
	// (ini-2x8.1). It is silent for the same reason the needs-input list already
	// names it, so firing both notifies twice for one condition -- and this
	// feature exists because the operator has too many things to notice, not too
	// few. Before StateWaitingInput this could not happen by accident: an open
	// dialog repaints, so byte recency kept resetting idleBeadNotified. Now that
	// waiting no longer reads as running, the suppression has to be explicit.
	beadAge := now.Sub(p.beadAssignedAt)
	if p.waitingSince.IsZero() &&
		p.idleWithBeadThreshold > 0 &&
		silenceDur > p.idleWithBeadThreshold &&
		beadAge > p.idleWithBeadThreshold &&
		!p.idleBeadNotified &&
		primaryBead != "" && p.eventCh != nil &&
		now.Sub(p.lastIdleNotify) > idleNotifyCooldown {
		p.idleBeadNotified = true
		p.lastIdleNotify = now
		idleEvent = &AgentEvent{
			Type:   EventAgentIdleWithBead,
			Pane:   p.name,
			BeadID: primaryBead,
			Detail: primaryBead,
		}
	}
	p.mu.Unlock()

	if idleEvent != nil {
		EmitEvent(p.eventCh, *idleEvent)
	}
}

// recordActivityTransition logs ONE line per state change naming the rule
// that decided it -- never per frame (the ini-4dzh lesson: an unbounded
// per-tick log line is a disk-filling bug wearing a diagnostic's clothes).
// Caller holds p.mu.
func (p *Pane) recordActivityTransition(prev ActivityState, by string) {
	if p.activity == prev {
		return
	}
	p.activityTransitions++
	p.activityDecidedBy = by
	p.activitySince = paneClock()
	LogInfo("activity", "state changed", "pane", p.name, "from", prev, "to", p.activity, "by", by)
}

// runDetectors runs all event detectors (completion, stall, stuck) and emits
// discovered events to p.eventCh. newEntries contains entries read since the
// last tick; pass nil when no new data arrived (stall/stuck still check every
// tick). Safe to call from watchJSONL goroutine only.
func (p *Pane) runDetectors(newEntries []JournalEntry) {
	if p.eventCh == nil || p.dedupEvents == nil {
		return
	}

	// Read protected fields atomically.
	p.mu.Lock()
	beadID := p.primaryBeadLocked()
	journal := make([]JournalEntry, len(p.journal))
	copy(journal, p.journal)
	stallReported := p.stallReported
	stuckReported := p.stuckReported
	p.mu.Unlock()

	// Derive last JSONL entry time from the ring buffer for stall detection.
	var lastTime time.Time
	if len(journal) > 0 {
		lastTime = journal[len(journal)-1].Timestamp
	}

	// Bead-related detection (completion, stall) only when beads enabled.
	if p.cfg.BeadsEnabled {
		// Completion/claimed/failed detection on new entries only.
		if len(newEntries) > 0 {
			for _, ev := range detectCompletion(newEntries, p.name) {
				if p.dedupEvents.shouldEmit(ev) {
					EmitEvent(p.eventCh, ev)
				}
			}
			// New activity clears the stall state so the next silence
			// triggers a fresh stall notification rather than staying silent.
			if stallReported {
				p.mu.Lock()
				p.stallReported = false
				p.mu.Unlock()
			}
		}

		// Stall detection (every tick).
		if ev := detectStall(lastTime, beadID, p.name, DefaultStallThreshold); ev != nil {
			if !stallReported {
				p.mu.Lock()
				p.stallReported = true
				p.mu.Unlock()
				if p.dedupEvents.shouldEmit(*ev) {
					EmitEvent(p.eventCh, *ev)
				}
			}
		}
	}

	// Stuck detection on full journal (every tick). Not bead-specific.
	if ev := detectStuck(journal, p.name); ev != nil {
		if !stuckReported {
			p.mu.Lock()
			p.stuckReported = true
			p.mu.Unlock()
			if p.dedupEvents.shouldEmit(*ev) {
				EmitEvent(p.eventCh, *ev)
			}
		}
	} else if stuckReported {
		// Error loop cleared (success seen). Reset so next loop triggers again.
		p.mu.Lock()
		p.stuckReported = false
		p.mu.Unlock()
	}

	// Periodically prune the dedup map to avoid unbounded growth.
	p.dedupEvents.prune()
}

// newestJSONLIn is the most recently modified .jsonl across dirs, "" for
// none; an empty dir is skipped. A transcript folder under both spellings of a
// symlinked path takes the newest file of the two.
func newestJSONLIn(dirs ...string) string {
	return scanTranscripts(nil, dirs...)
}

// newestTranscript is the file this pane's journal reads: the newest session
// transcript under either spelling of its folder.
func (p *Pane) newestTranscript() string { return newestJSONLIn(p.jsonlDir, p.jsonlRealDir) }

func newestJSONL(dir string) string { return newestJSONLIn(dir) }

// scanTranscripts walks only the main conversations, never subagent folders.
func scanTranscripts(visit func(string, os.FileInfo), dirs ...string) string {
	var newest string
	var newestTime time.Time
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			file := filepath.Join(dir, e.Name())
			if visit != nil {
				visit(file, info)
			}
			if info.ModTime().After(newestTime) {
				newest, newestTime = file, info.ModTime()
			}
		}
	}
	return newest
}

// Reuse the journal's directory scan and newest-file read. Older files
// get independent offsets so a later append can close a job across /clear.
func (p *Pane) pollTranscripts(t *journalTail, jobs *jobPoll) string {
	if !p.usesClaudeTurns() {
		return p.newestTranscript()
	}
	if t.jobOffsets == nil {
		t.jobOffsets = make(map[string]int64)
	}
	var changed []string
	newest := scanTranscripts(func(file string, info os.FileInfo) {
		if info.ModTime().Before(p.startedAt) {
			return
		}
		if info.Size() < t.jobOffsets[file] {
			delete(t.jobOffsets, file)
			delete(t.jobs.position, file)
		}
		if info.Size() > t.jobOffsets[file] {
			changed = append(changed, file)
		}
	}, p.jsonlDir, p.jsonlRealDir)
	for _, file := range changed {
		if file == newest {
			continue
		}
		entries, offset := recentJSONLEntries(file, t.jobOffsets[file])
		t.jobOffsets[file] = offset
		jobs.collect(&t.jobs, file, entries, p.startedAt)
	}
	return newest
}

// recentJSONLEntries reads new JSONL entries from the given file starting at
// sinceOffset. Returns parsed entries and the new file offset. Handles partial
// lines at the boundary by only consuming complete lines.
func recentJSONLEntries(path string, sinceOffset int64) ([]JournalEntry, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, sinceOffset
	}
	defer f.Close()

	if sinceOffset > 0 {
		if _, err := f.Seek(sinceOffset, 0); err != nil {
			return nil, sinceOffset
		}
	}

	var entries []JournalEntry
	// Use ReadBytes instead of bufio.Scanner so we count the actual bytes
	// consumed including the line terminator. Scanner adds a fixed +1 for the
	// newline, which drifts on CRLF files (each line needs +2). ReadBytes
	// returns the terminator as part of the slice, so len(lineBytes) is exact
	// for both LF and CRLF files.
	reader := bufio.NewReaderSize(f, 256*1024)
	bytesRead := sinceOffset

	for {
		lineBytes, err := reader.ReadBytes('\n')
		if err == io.EOF {
			// Partial line at EOF — incomplete line, don't advance offset.
			break
		}
		if err != nil {
			break
		}
		bytesRead += int64(len(lineBytes))
		line := strings.TrimRight(string(lineBytes), "\r\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		entry := parseJSONLEntry(line)
		if entry.Type != "" {
			entries = append(entries, entry)
		}
	}

	return entries, bytesRead
}

// parseJSONLEntry parses a single JSONL line into a JournalEntry.
// Extracts type, content, tool name, and exit code from the nested structure.
func parseJSONLEntry(line string) JournalEntry {
	var raw struct {
		rawModelFields
		Content         json.RawMessage `json:"content"`
		Operation       string          `json:"operation"`
		ToolResult      json.RawMessage `json:"toolUseResult"`
		IsMeta          bool            `json:"isMeta"`
		RowSource       string          `json:"rowSource"`
		TurnOrigin      string          `json:"turnOrigin"`
		Type            string          `json:"type"`
		Subtype         string          `json:"subtype"`
		Timestamp       string          `json:"timestamp"`
		SessionID       string          `json:"sessionId"`
		IsSidechain     bool            `json:"isSidechain"`
		CompactSummary  bool            `json:"isCompactSummary"`
		CompactMetadata struct {
			Trigger string `json:"trigger"`
		} `json:"compactMetadata"`
		Version string `json:"version"`
		Message struct {
			ID         json.RawMessage `json:"id"`
			StopReason string          `json:"stop_reason"`
			Content    json.RawMessage `json:"content"`
			Model      string          `json:"model"`
			Usage      *struct {
				Input       int64 `json:"input_tokens"`
				CacheCreate int64 `json:"cache_creation_input_tokens"`
				CacheRead   int64 `json:"cache_read_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal([]byte(line), &raw) != nil {
		return JournalEntry{}
	}

	entry := JournalEntry{Type: raw.Type, SessionID: raw.SessionID, Subtype: raw.Subtype,
		CompactSummary: raw.CompactSummary, CompactTrigger: raw.CompactMetadata.Trigger,
		Sidechain: raw.IsSidechain, Model: raw.Message.Model, Version: raw.Version, StopReason: raw.Message.StopReason,
		model: raw.fields(raw.Type, raw.Subtype, raw.Message.ID, raw.Content)}
	switch entry.Type {
	case "user":
		entry.job = claudeJobStart(raw.ToolResult)
	case "queue-operation":
		var text string
		if raw.Operation == "enqueue" && json.Unmarshal(raw.Content, &text) == nil {
			entry.job = claudeJobEnd(text)
		}
	}
	if entry.Type == "system" && entry.Subtype == "local_command" {
		// System records store the text at the top level. Only the
		// output tag is needed, never the command result itself.
		var text string
		if json.Unmarshal(raw.Content, &text) == nil && localCommandOutput(text) {
			entry.localOutput = true
		}
	}
	if u := raw.Message.Usage; u != nil {
		entry.HasUsage = true
		entry.ContextTokens = u.Input + u.CacheCreate + u.CacheRead
	}
	if raw.Timestamp != "" {
		entry.Timestamp, _ = time.Parse(time.RFC3339Nano, raw.Timestamp)
	}

	var renameNote bool
	// Parse content array for assistant messages (text blocks, tool_use).
	if len(raw.Message.Content) > 0 {
		var blocks []struct {
			ID      string `json:"id"`
			UseID   string `json:"tool_use_id"`
			IsError bool   `json:"is_error"`
			Type    string `json:"type"`
			Text    string `json:"text"`
			Name    string `json:"name"`
			Input   struct {
				Command string          `json:"command"`
				Timeout json.RawMessage `json:"timeout_ms"`
				// Claude writes a switch as true and as "true".
				Persistent json.RawMessage `json:"persistent"`
				Stop       json.RawMessage `json:"stop"`
				Timer      json.RawMessage `json:"id"`
			} `json:"input"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw.Message.Content, &blocks) == nil {
			for _, b := range blocks {
				switch b.Type {
				case "text":
					entry.Content = truncateContent(b.Text)
				case "tool_use":
					entry.ToolName = b.Name
					if b.ID != "" && (entry.Type == "assistant" || entry.Type == "api-request-blob") {
						switch b.Name {
						case "Bash", "Monitor", "Agent", "TaskStop":
							entry.calls = append(entry.calls, jobCall{id: b.ID, kind: b.Name, timeout: monitorTimeout(b.Input.Timeout), persistent: jsonTrue(b.Input.Persistent)})
						case "CronCreate", "CronDelete", "ScheduleWakeup":
							entry.timers = append(entry.timers, timerCall(b.Name, b.ID, b.Input.Timer, b.Input.Stop))
						}
					}
					if b.Input.Command != "" {
						entry.Content = truncateContent(b.Input.Command)
					}
				case "tool_result":
					var content []struct {
						Type     string `json:"type"`
						Text     string `json:"text"`
						ExitCode *int   `json:"exit_code"`
					}
					var resultText string
					if len(b.Content) > 0 && b.Content[0] == '"' {
						_ = json.Unmarshal(b.Content, &resultText)
					} else if json.Unmarshal(b.Content, &content) == nil {
						for _, c := range content {
							if c.Type == "text" {
								entry.Content = truncateContent(c.Text)
								if resultText == "" {
									resultText = c.Text
								}
							}
							if c.ExitCode != nil {
								entry.ExitCode = *c.ExitCode
							}
						}
					}
					if b.UseID != "" {
						entry.timers = append(entry.timers, timerResult(b.UseID, b.IsError, raw.ToolResult, resultText))
					}
					if b.IsError {
						entry.job = nil
						continue
					}
					if entry.job != nil {
						entry.job.call = b.UseID
					} else if (entry.Type == "api-request-blob" || entry.Type == "user") && b.UseID != "" {
						if job := resultJob(resultText); job != nil {
							job.call = b.UseID
							entry.results = append(entry.results, *job)
						}
					}
				}
			}
		} else {
			// Content might be a plain string (user messages).
			var text string
			if json.Unmarshal(raw.Message.Content, &text) == nil {
				entry.Content = truncateContent(text)
				// /rename appends a standalone reminder after its local
				// result. A matching block in a longer message is not enough.
				renameNote = strings.HasPrefix(text, "<system-reminder>\nThe user named this session \"") &&
					strings.HasSuffix(text, "\". This may indicate the session's focus or intent.\n</system-reminder>")
			}
		}
	}

	if entry.Type == "user" && entry.job == nil && (raw.RowSource == "recorded" || raw.TurnOrigin == "task_notification") && len(raw.Message.Content) > 0 && raw.Message.Content[0] == '"' {
		entry.job = claudeJobEnd(entry.Content)
	}

	// Claude also copies /context output into a local metadata row.
	// Stop hook feedback can have the same flags but starts a new turn.
	if entry.Type == "user" && raw.IsMeta && raw.RowSource == "local" &&
		(renameNote || strings.HasPrefix(entry.Content, "## Context Usage\n")) {
		entry.localOutput = true
	}
	return entry
}

// truncateContent caps a string at maxContentLen bytes to prevent memory bloat
// in the ring buffer.
func truncateContent(s string) string {
	if len(s) > maxContentLen {
		return s[:maxContentLen] + "...[truncated]"
	}
	return s
}
