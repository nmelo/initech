package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Sleep by idleness: an agent idle for resource.idle_suspend is suspended.
//
// Memory pressure takes the longest idle agent because it must; this takes
// one because nothing speaks against it. So a sleep needs every fact read and
// good, and a fact that could not be read keeps the agent awake, by name.
// The sleep itself is parkPaneRecorded, the one there is.

const (
	idleSleepInterval = 10 * time.Second
	// shortBreak is the longest break into working that does not start the
	// idle time anew, when no message, key or conversation record came in it:
	// one screen that could not be read says "working" for a tick.
	shortBreak = 3 * time.Second
	// idleSleepRetry is how long a refusal that took a process to find holds.
	idleSleepRetry = 10 * time.Minute
	// longestIdleWait caps the doubled wait of an agent woken again and again.
	longestIdleWait = 4
	// jobShellMinAge leaves out the shell of a status line or a hook.
	jobShellMinAge = 5 * time.Second
	// codexRowsAbove is how much of Codex's screen must show above its box
	// for its row of background terminals to be in view.
	codexRowsAbove = 6
)

// Why an idle agent past its time stays awake, in the order they are asked.
const (
	awakeProtected    = "protected"
	awakeSuper        = "super"
	awakeFocus        = "in focus"
	awakeDND          = "in do-not-disturb"
	awakeMail         = "a message not in yet"
	awakeDraft        = "unsent words in its box"
	awakeWork         = "background work"
	awakeTimer        = "a timer of its own"
	awakeTimersUnread = "its timers cannot be read"
	awakeConversation = "its conversation cannot be read"
	awakeFooter       = "its footer cannot be read"
	awakeProcesses    = "its processes cannot be read"
	awakeComesBackNew = "its conversation would not come back"
)

// idleFacts is what one look at an idle agent found. A fact that must be good
// is true only when it was read, so facts nobody read keep the agent awake.
type idleFacts struct {
	engine string

	protected, super, focused, dnd, mail bool
	draft, work, timer, timersUnread     bool
	conversation, footer, processes      bool
	comesBack                            bool

	now, waits time.Time // waits: until when an agent woken again waits
}

// staysAwake is why the agent is not put to sleep, "" when nothing speaks
// against it.
func (f idleFacts) staysAwake() string {
	reads := f.engine == EngineClaude || f.engine == EngineCodex
	switch {
	case f.protected:
		return awakeProtected
	case f.super:
		return awakeSuper
	case f.focused:
		return awakeFocus
	case f.dnd:
		return awakeDND
	case f.mail:
		return awakeMail
	case f.draft:
		return awakeDraft
	case f.work:
		return awakeWork
	case f.timer:
		return awakeTimer
	case f.timersUnread:
		return awakeTimersUnread
	case reads && !f.conversation:
		return awakeConversation
	case reads && !f.footer:
		return awakeFooter
	case reads && !f.processes:
		return awakeProcesses
	case f.now.Before(f.waits):
		return "woken again soon, waits until " + f.waits.Format("15:04")
	case !reads && f.engine == "":
		return "initech cannot put this agent to sleep"
	case !reads:
		return "initech cannot put " + f.engine + " to sleep"
	case !f.comesBack:
		return awakeComesBackNew
	}
	return ""
}

// restClock is since when a pane has been idle with nothing in its box and
// nothing running behind it. Protected by Pane.mu.
type restClock struct {
	since, breakAt time.Time
	// work is when something was last seen running behind it by a witness the
	// state does not follow: the footer beside a conversation that names no
	// job, Codex's screen, or the process list.
	work  time.Time
	reads int // the conversation records read so far
	dnd   bool
}

// noteRest keeps the pane's restClock. It goes by the times of the changes,
// not by the ticks that see them, so a break between two ticks counts too.
func (p *Pane) noteRest(now time.Time) {
	key, typed := p.sinceOperatorKey(now)
	p.mu.Lock()
	defer p.mu.Unlock()
	r := &p.rest
	if p.bgFooter.busy() || p.codexBackground {
		r.work = now
	}
	ended := r.dnd && !p.dnd
	r.dnd = p.dnd
	switch p.activityLocked() {
	case StateIdle:
	case StateRunning:
		if !r.since.IsZero() && r.breakAt.IsZero() {
			r.breakAt = p.activitySince
		}
		return
	default:
		r.since, r.breakAt = time.Time{}, time.Time{}
		return
	}
	began := r.breakAt
	if began.IsZero() && p.activitySince.After(r.since) {
		began = p.activitySince // a break no tick saw
	}
	r.breakAt = time.Time{}
	switch {
	case r.since.IsZero(), ended, r.reads != p.journalReads,
		p.lastMessageReceived.After(r.since),
		typed && now.Add(-key).After(r.since),
		!began.IsZero() && p.activitySince.Sub(began) >= shortBreak:
		r.since = now
	}
	r.reads = p.journalReads
}

// idleBook is what initech remembers of one agent between its sleeps. Kept by
// name and not on the pane, which is replaced at every wake and restart. Main
// loop only.
type idleBook struct {
	reason  string    // why it stays awake past its time
	sleeper *Pane     // the pane put to sleep by idleness, while it sleeps
	since   time.Time // when it fell asleep
	wait    int       // how many times the set time it waits, 1 when zero
	refused string    // a refusal that took a process to find
	until   time.Time // and how long it holds
	shell   bool      // the process list alone showed a job; asked every round
}

func (t *TUI) idleBookOf(key string) *idleBook {
	b := t.idleBooks[key]
	if b == nil {
		if t.idleBooks == nil {
			t.idleBooks = make(map[string]*idleBook)
		}
		b = &idleBook{}
		t.idleBooks[key] = b
	}
	return b
}

// woke settles a sleep that has ended. An agent woken before it slept as long
// as it had waited was needed: it waits twice as long the next time.
func (b *idleBook) woke(at time.Time, set time.Duration) {
	if at.Sub(b.since) < set {
		b.wait = min(max(b.wait, 1)*2, longestIdleWait)
	} else {
		b.wait = 1
	}
	b.sleeper, b.since = nil, time.Time{}
}

// idleSleepOf is what status shows of p: since when it sleeps by idleness, or
// why it stays awake. Main loop only.
func (t *TUI) idleSleepOf(p *Pane) (asleep time.Time, staysAwake string) {
	b := t.idleBooks[agentKey(p)]
	switch {
	case b == nil:
	case p.IsSuspended():
		if b.sleeper == p {
			asleep = b.since
		}
	case p.Activity() == StateIdle:
		staysAwake = b.reason
	}
	return asleep, staysAwake
}

// startIdleSleep says at start that the setting is on, and starts its tick.
// Run calls it on the main goroutine before its loop turns.
func (t *TUI) startIdleSleep() {
	var protected []string
	for _, pv := range t.panes {
		if p, ok := pv.(*Pane); ok && t.neverSleeps(p) {
			protected = append(protected, p.name)
		}
	}
	slices.Sort(protected)
	names := strings.Join(protected, ", ")
	if names == "" {
		names = "none"
	}
	t.noteIdle(EventAgentStaysAwake, "", fmt.Sprintf("idle agents go to sleep after %s; protected: %s; super never sleeps", shortDuration(t.idleSuspend), names))
	t.safeGo(func() {
		ticker := time.NewTicker(idleSleepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				t.idleSleepRound(time.Now())
			case <-t.quitCh:
				return
			}
		}
	})
}

// neverSleeps asks the store, not the pane's copy of the mark: an agent added
// while the window runs has no copy.
func (t *TUI) neverSleeps(p *Pane) bool {
	return p.IsProtected() || t.fleetState().IsProtected(agentKey(p))
}

func (t *TUI) noteIdle(kind EventType, agent, text string) {
	LogInfo("idle-sleep", text, "agent", agent)
	EmitEvent(t.agentEvents, AgentEvent{Type: kind, Pane: agent, Detail: text})
}

// idleDue is an agent past its time that nothing seen on the main loop keeps
// awake, and what the slow checks said of it.
type idleDue struct {
	pane   *Pane
	key    string
	cfg    PaneConfig
	engine string
	pid    int
	writes uint64
	slow   idleFacts
}

// idleSleepRound looks at every agent once. The quick facts are read on the
// main loop, the slow ones off it, and all of them again in the one turn of
// the main loop that ends in the sleep.
func (t *TUI) idleSleepRound(now time.Time) {
	var due []idleDue
	if !t.runOnMain(func() { due = t.idleAgentsDue(now) }) || len(due) == 0 {
		return
	}
	t.readSlowIdleFacts(due, now)
	t.runOnMain(func() {
		slept := 0
		for _, d := range due {
			if slept == maxSuspendPerCycle {
				return
			}
			if t.putToSleep(d, now) {
				slept++
			}
		}
	})
}

// idleAgentsDue settles the agents a quick look decides and returns the rest,
// the longest idle first.
func (t *TUI) idleAgentsDue(now time.Time) []idleDue {
	var due []idleDue
	rests := make(map[*Pane]time.Time)
	for _, pv := range t.panes {
		p, ok := pv.(*Pane)
		if !ok {
			continue // another machine's agent sleeps by its own window's word
		}
		b := t.idleBookOf(agentKey(p))
		if b.sleeper != nil && b.sleeper != p {
			b.woke(p.startedAt, t.idleSuspend)
		}
		facts, since, resting := t.quickIdleFacts(p, b, now)
		if !resting {
			b.reason = ""
			continue
		}
		d := idleDue{pane: p, key: agentKey(p), cfg: p.cfg, engine: facts.engine, pid: p.pid, writes: p.writes.Load()}
		// What only the slow checks can say counts as good here.
		facts.processes, facts.comesBack = true, true
		reason := facts.staysAwake()
		if reason == "" && now.Before(b.until) {
			reason = b.refused
		}
		if reason != "" {
			t.leaveAwake(p, b, reason)
			continue
		}
		if !b.shell && !t.quietLongEnough(p, now) {
			b.reason = "" // its work ended a moment ago: its time starts there
			continue
		}
		rests[p] = since
		due = append(due, d)
	}
	slices.SortStableFunc(due, func(a, b idleDue) int { return rests[a.pane].Compare(rests[b.pane]) })
	return due
}

// quietLongEnough reports that nothing was seen running behind p for the set
// time, by any witness.
func (t *TUI) quietLongEnough(p *Pane, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return now.Sub(p.rest.work) >= t.idleSuspend
}

// leaveAwake says why once, and again only when the reason changes.
func (t *TUI) leaveAwake(p *Pane, b *idleBook, reason string) {
	if b.reason == reason {
		return
	}
	b.reason = reason
	t.noteIdle(EventAgentStaysAwake, p.name, fmt.Sprintf("%s stays awake past %s idle: %s", p.name, shortDuration(t.idleSuspend), reason))
}

// quickIdleFacts reads what the main loop can read without waiting. resting is
// false while the agent is not idle, or not yet for the set time.
func (t *TUI) quickIdleFacts(p *Pane, b *idleBook, now time.Time) (f idleFacts, since time.Time, resting bool) {
	p.noteRest(now)
	p.mu.Lock()
	idle := p.alive && !p.suspended && p.activityLocked() == StateIdle && p.rest.breakAt.IsZero()
	since = p.rest.since
	f.dnd = p.dnd
	f.mail = len(p.messageQueue) > 0
	f.timer, f.timersUnread = p.timers.live(now), p.timers.unread()
	conversation := p.jobs.known && p.turn != turnUnknown
	p.mu.Unlock()
	if !idle || since.IsZero() || now.Sub(since) < t.idleSuspend {
		return f, since, false
	}
	f.now, f.waits = now, since.Add(t.idleSuspend*time.Duration(max(b.wait, 1)))
	f.engine = p.Engine()
	f.protected = t.neverSleeps(p)
	f.super = p.name == superPaneName
	f.focused = t.layoutState.Focused == p.name
	f.mail = f.mail || p.boxStands.Load() || p.wakeMailInHand() || p.HeldMessages() > 0 || p.sendRunning()

	rows, read := tryScreenRows(p)
	p.mu.Lock()
	cols := p.lastEmuCols // of this very read
	p.mu.Unlock()
	switch {
	case p.usesClaudeTurns():
		f.conversation = conversation
		if !read {
			break
		}
		if readClaudeActivity(rows) == screenWorking {
			return f, since, false
		}
		f.draft = boxHoldsWords(rows, cols)
		foot, mode := parseFooterAndMode(rows, cols)
		f.footer = foot.fullyReadable() && knownModeLine(mode) && !p.dialogLatched()
		_, busy := p.backgroundWorkNow()
		f.work = busy || positive(foot.Shells) || positive(foot.Monitors) || positive(foot.Tasks)
	case p.agentReader() == codexReader:
		f.conversation = true // asked of Codex itself, with the slow facts
		if !read {
			break
		}
		// Silence alone reads as idle elsewhere. Here the free box itself
		// must be seen, with room above it for the row of terminals.
		frame := p.agentFrameFrom(rows)
		if frame.busy || frame.dialog {
			return f, since, false
		}
		f.draft = frame.draft != ""
		f.footer = frame.free() && len(frame.transcript) >= codexRowsAbove && !p.dialogLatched()
		f.work = frame.background > 0
		f.mail = f.mail || frame.native > 0 || len(frame.queued) > 0
	}
	return f, since, true
}

// boxHoldsWords reports that Claude's input box is not empty, whatever its
// first row says. pendingInputText leaves out a row that looks like a dialog's
// option or is blank; a person's draft can begin with "1." or an empty line.
func boxHoldsWords(rows []string, width int) bool {
	if _, scrolled := scrolledBoxRows(rows); scrolled {
		return true // its upper rule is not a plain one, so no frame is found
	}
	_, _, ok := composerFrame(rows, width)
	return ok && submitHasDraft(rows, width)
}

func positive(n *int) bool { return n != nil && *n > 0 }

// sendRunning reports a send typing into the pane at this moment. It never
// waits for one.
func (p *Pane) sendRunning() bool {
	if !p.sendMu.TryLock() {
		return true
	}
	p.sendMu.Unlock()
	return false
}

// modeLinePart is one part of Claude's mode line after its head that says
// nothing of hidden work. "← 2 agents" counts the sessions of the agents
// view: Claude draws it beside the hint it shows only without background work.
var modeLinePart = regexp.MustCompile(`^(\d+ (shell|monitor)s?(, \d+ (shell|monitor)s?)*|← for agents|← \d+ agents?|↓ to manage)$`)

// knownModeLine reports that every part of the mode line is one initech
// knows, so none of them hides work. With its hint the line says there is
// none, and what follows may be cut by a narrow pane.
func knownModeLine(row string) bool {
	parts := strings.Split(strings.TrimSpace(row), " · ")
	if !modeLineHead.MatchString(parts[0]) {
		return false
	}
	if strings.Contains(parts[0], modeLineHint) {
		return true
	}
	for _, part := range parts[1:] {
		if !modeLinePart.MatchString(strings.TrimSpace(part)) {
			return false
		}
	}
	return true
}

// readSlowIdleFacts reads the process list once for all, and for each agent
// its timers on disk and whether its conversation would come back.
func (t *TUI) readSlowIdleFacts(due []idleDue, now time.Time) {
	read := t.idleProcesses
	if read == nil {
		read = func() (*procTree, error) {
			out, err := readProcTable()
			if err != nil {
				return nil, err
			}
			return parseProcTable(out, time.Now()), nil
		}
	}
	tree, err := read()
	if err != nil {
		LogWarn("idle-sleep", "process list not read", "err", err)
		tree = nil
	}
	lookups := 0
	for i := range due {
		d := &due[i]
		// The wake builds its command from initech.yaml as it is then.
		if t.paneConfigBuilder != nil {
			fresh, err := t.paneConfigBuilder(d.pane.name)
			if err != nil {
				continue
			}
			d.cfg = fresh
		}
		d.slow.work, d.slow.processes = tree.jobShells(d.pid, d.engine)
		switch d.engine {
		case EngineClaude:
			d.slow.timer, d.slow.timersUnread = durableTimers(d.cfg.Dir)
			d.slow.comesBack = claudeContinues(d.cfg.Command)
		case EngineCodex:
			if !plainCodex(d.cfg) {
				continue
			}
			if d.slow.work || !d.slow.processes {
				continue // it stays awake for that; no process is started to ask more
			}
			if lookups == maxSuspendPerCycle {
				d.pane = nil // its turn comes at a later tick
				continue
			}
			lookups++
			thread, _ := codexWakeThread(d.cfg, t.codexLookup)
			d.slow.comesBack = thread != ""
		}
	}
}

// putToSleep asks everything again and suspends the agent in the same turn of
// the main loop, so nothing can come between the answer and the sleep.
func (t *TUI) putToSleep(d idleDue, now time.Time) bool {
	if d.pane == nil {
		return false
	}
	p, ok := t.findLocalPane(d.pane.name)
	if !ok || p != d.pane || p.pid != d.pid {
		return false
	}
	if p.outputPending.Load() {
		return false // bytes not drawn yet can be a new turn; asked again next round
	}
	// Codex draws at rest all the time; its frame is read again below.
	if d.engine == EngineClaude && p.writes.Load() != d.writes {
		return false
	}
	b := t.idleBookOf(d.key)
	f, _, resting := t.quickIdleFacts(p, b, now)
	if !resting {
		b.reason = ""
		return false
	}
	if b.shell = d.slow.work; b.shell {
		p.mu.Lock()
		p.rest.work = now
		p.mu.Unlock()
	}
	f.work = f.work || d.slow.work
	f.timer = f.timer || d.slow.timer
	f.timersUnread = f.timersUnread || d.slow.timersUnread
	f.processes, f.comesBack = d.slow.processes, d.slow.comesBack
	if reason := f.staysAwake(); reason != "" {
		if reason == awakeComesBackNew {
			b.refused, b.until = reason, now.Add(idleSleepRetry)
		}
		t.leaveAwake(p, b, reason)
		return false
	}
	if !t.quietLongEnough(p, now) {
		b.reason = ""
		return false
	}
	if err := t.parkPaneRecorded(p); err != nil {
		// It asks for itself once more; its refusal is a screen it could not
		// read or a state that changed.
		var no *ErrNotSuspendable
		if errors.As(err, &no) {
			LogInfo("idle-sleep", "not put to sleep", "agent", p.name, "state", no.State)
		}
		return false
	}
	b.reason, b.sleeper, b.since = "", p, now
	t.noteIdle(EventAgentSuspended, p.name, fmt.Sprintf("%s put to sleep: idle for %s", p.name, shortDuration(t.idleSuspend*time.Duration(max(b.wait, 1)))))
	return true
}

// jobShells reports a shell an agent's command runs in, under the claude or
// codex process of the pane whose process is root. ok is false when that
// process is not in the tree. Claude and Codex run commands in zsh or bash;
// an "sh" is the wrapper of an MCP server, which runs as long as they do.
func (t *procTree) jobShells(root int, engine string) (running, ok bool) {
	if t == nil || root <= 0 {
		return false, false
	}
	agent := 0
	for queue := []int{root}; len(queue) > 0 && agent == 0; queue = queue[1:] {
		if e := t.byPID[queue[0]]; e.claude && engine == EngineClaude || e.codex && engine == EngineCodex {
			agent = queue[0]
		}
		queue = append(queue, t.children[queue[0]]...)
	}
	if agent == 0 {
		return false, false
	}
	below := slices.Clone(t.children[agent])
	for len(below) > 0 {
		pid := below[0]
		below = below[1:]
		if e := t.byPID[pid]; e.jobShell && t.taken.Sub(e.start) >= jobShellMinAge {
			return true, true
		}
		if engine == EngineCodex { // Codex runs them under a helper
			below = append(below, t.children[pid]...)
		}
	}
	return false, true
}

// durableTimers reads the file Claude keeps timers in that outlive its
// process. No file is no timer; one that cannot be read is not.
func durableTimers(dir string) (has, unread bool) {
	raw, err := os.ReadFile(filepath.Join(dir, ".claude", "scheduled_tasks.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, false
	}
	if err != nil {
		return false, true
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		return len(list) > 0, false
	}
	var file struct {
		Tasks *[]json.RawMessage `json:"tasks"`
	}
	if json.Unmarshal(raw, &file) != nil || file.Tasks == nil {
		return false, true
	}
	return len(*file.Tasks) > 0, false
}

// claudeContinues reports that command resumes Claude's conversation, also
// behind a wrapper such as env. A short flag counts only after claude itself:
// "bash -c" is no continue.
func claudeContinues(command []string) bool {
	claude := false
	for _, a := range command {
		if strings.TrimSuffix(filepath.Base(a), ".exe") == "claude" {
			claude = true
			continue
		}
		flag, _, _ := strings.Cut(a, "=")
		if flag == "--continue" || flag == "--resume" {
			return true
		}
		if claude && (a == "-c" || a == "-r") {
			return true
		}
	}
	return false
}

// shortDuration writes 30m0s as 30m and 1h0m0s as 1h.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
