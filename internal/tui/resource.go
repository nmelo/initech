// Package tui resource management.
//
// resource.go is the home for all resource-aware agent lifecycle code:
// memory monitoring, auto-suspend policy, and resume-on-message. All of this
// is gated behind the autoSuspend bool on the TUI struct.
//
// When autoSuspend is false (the default), nothing in this file runs. The
// memory monitor goroutine is never started, the suspend policy never checks,
// and agents are never automatically suspended or resumed.
package tui

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"
)

// resumeGraceDuration is how long after resume a pane is exempt from
// auto-suspend. Prevents the idle detector from immediately re-suspending
// an agent that hasn't had time to start working yet.
const resumeGraceDuration = 2 * time.Minute

// maxSuspendPerCycle caps how many agents can be suspended in a single
// monitor tick. Prevents cascading suspension of many agents at once.
const maxSuspendPerCycle = 2

// ── Feature gate ────────────────────────────────────────────────────

// PressureThreshold returns the configured RSS percentage above which agents
// may be auto-suspended. Returns 85 (the default) when not explicitly set.
func (t *TUI) PressureThreshold() int {
	if t.pressureThreshold > 0 {
		return t.pressureThreshold
	}
	return 85
}

// ── Memory monitor ──────────────────────────────────────────────────

const memoryPollInterval = 10 * time.Second

// startMemoryMonitor launches a goroutine that polls RSS per agent and system
// available memory every 10 seconds. Only called when autoSuspend is true.
func (t *TUI) startMemoryMonitor() {
	// Query total system memory once at startup.
	if total, err := systemMemoryTotal(); err == nil {
		t.systemMemTotal = total
	} else {
		LogWarn("resource", "failed to query total memory", "err", err)
	}

	LogInfo("resource", "memory monitor starting",
		"threshold", t.PressureThreshold(),
		"total_mb", t.systemMemTotal/1024)

	t.safeGo(func() { t.memoryMonitorLoop() })
}

// memoryMonitorLoop is the long-running goroutine body. It ticks every 10s
// and polls each pane's RSS plus system available memory, then evaluates the
// suspend policy.
func (t *TUI) memoryMonitorLoop() {
	ticker := time.NewTicker(memoryPollInterval)
	defer ticker.Stop()

	// Do an initial poll immediately rather than waiting 10s.
	t.pollAllRSS()
	t.checkSuspendPolicy()

	for {
		select {
		case <-ticker.C:
			t.pollAllRSS()
			t.checkSuspendPolicy()
		case <-t.quitCh:
			return
		}
	}
}

// pollAllRSS reads RSS for every pane and updates system available memory.
func (t *TUI) pollAllRSS() {
	// Snapshot pane PIDs and references from the main goroutine.
	type paneSnap struct {
		pane *Pane
		pid  int
	}
	var snaps []paneSnap

	if !t.runOnMain(func() {
		snaps = make([]paneSnap, 0, len(t.panes))
		for _, pv := range t.panes {
			if p, ok := pv.(*Pane); ok && p.pid > 0 {
				snaps = append(snaps, paneSnap{pane: p, pid: p.pid})
			}
		}
	}) {
		return
	}

	if len(snaps) > 0 {
		tree, err := t.processes.sample(time.Time{})
		if err != nil {
			LogWarn("resource", "keeping previous pane memory after process list failure", "err", err)
		} else {
			for _, s := range snaps {
				s.pane.setMemoryRSS(tree.maxRSS(s.pid))
			}
		}
	}

	// Poll system available memory.
	if avail, err := systemMemoryAvail(); err == nil {
		t.systemMemAvail = avail
	}
}

// parkPaneSuspended is THE suspension primitive: the one place a pane enters
// the suspended state, used by the memory-pressure loop and by the operator's
// `initech suspend` alike (ini-zffi).
//
// ONE MECHANISM, NOT TWO. The spec requires a manually suspended agent to be
// indistinguishable from an auto-suspended one, with all three wake paths
// behaving identically against both origins. Two call sites each assembling
// "the same" state is exactly how that guarantee erodes -- the pane carries no
// origin flag precisely so there is nothing to diverge on, and the way to keep
// that true is for there to be one sequence rather than two that agree today.
//
// NOTHING HERE WAITS ON THE PANE (ini-7rd): this runs on the main goroutine,
// and a send in flight into a child that stopped reading held sendMu for as long
// as the child did not read, so a park that took sendMu froze the whole rig.
// closeOffMain ends the pane's input and marks it closing, so a racing send sees
// the close at its next write or check and ends with its message held, rather
// than interleaving with the teardown (the ini-9imx transition race). BOTH
// suspended and activity are set because updateActivity would otherwise see
// alive=false + suspended=false and derive StateDead instead of StateSuspended.
//
// Caller must be on the main goroutine.
func parkPaneSuspended(pane *Pane) {
	pane.closeOffMain()
	pane.mu.Lock()
	pane.suspended = true
	pane.activity = StateSuspended
	pane.mu.Unlock()
}

// parkPaneRecorded is the TUI-level park: THE primitive above, plus the
// fleet-state record that survives restarts. The record is what makes the
// next launch cold-park this agent instead of booting it (persisted
// suspension — north, 2026-08-15: a 39-agent launch spent its storm booting
// agents that memory pressure had deliberately parked, then re-shed them at
// 2 per 10s). Both park call sites — the pressure loop and `initech
// suspend` — go through here, preserving the one-mechanism guarantee.
//
// Caller must be on the main goroutine (same contract as the primitive).
func (t *TUI) parkPaneRecorded(pane *Pane) error {
	// Read the current footer before taking mu. A maintenance tick can
	// precede a new job. Either witness alone must protect the process.
	var footerJob, words bool
	if pane.usesClaudeTurns() && pane.IsAlive() {
		rows, ok := tryScreenRows(pane)
		if !ok {
			return &ErrNotSuspendable{Agent: pane.name, State: "cannot check background jobs"}
		}
		pane.mu.Lock()
		cols := pane.lastEmuCols
		pane.mu.Unlock()
		words = boxHoldsWords(rows, cols)
		f := parseFooter(rows, cols)
		footerJob = f.Shells != nil && *f.Shells > 0 || f.Monitors != nil && *f.Monitors > 0 || f.Tasks != nil && *f.Tasks > 0
	}
	// Codex names its background terminals on its screen only, and they end
	// with its process as a Claude shell does.
	if pane.agentReader() == codexReader && pane.IsAlive() {
		rows, ok := tryScreenRows(pane)
		if !ok {
			return &ErrNotSuspendable{Agent: pane.name, State: "cannot check background jobs"}
		}
		frame := pane.agentFrameFrom(rows)
		footerJob, words = frame.background > 0, frame.draft != ""
	}
	pane.mu.Lock()
	activity := pane.activityLocked()
	var reason string
	switch {
	case pane.suspended:
		reason = "already suspended"
	case !pane.alive:
		reason = "stopped"
	case activity != StateIdle:
		reason = describeActivity(activity)
	case words:
		reason = describeActivity(StatePendingInput)
	case footerJob:
		reason = describeActivity(StateBackground)
	default:
		// Commit to closing under the same lock as journal publication.
		// closeOffMain finishes teardown after we release the lock.
		pane.alive = false
	}
	pane.mu.Unlock()
	if reason != "" {
		return &ErrNotSuspendable{Agent: pane.name, State: reason}
	}
	parkPaneSuspended(pane)
	if err := t.fleetState().SetSuspended(agentKey(pane), true); err != nil {
		// The pane IS parked; only the restart memory failed. Loud, not fatal.
		LogWarn("resource", "suspension not persisted; agent will boot on next launch",
			"agent", pane.name, "err", err)
	}
	return nil
}

// ── Launch planning ─────────────────────────────────────────────────

// spawnMode is an agent's launch decision.
type spawnMode int

const (
	spawnLive      spawnMode = iota // boot now, in the startup loop
	spawnStaggered                  // cold-park now, booted by the stagger walker
	spawnParked                     // cold-park and stay parked (persisted suspension)
)

// startupLiveBatch is how many agents boot synchronously at launch; the rest
// are staggered. Small on purpose: each claude boot wants CPUs and a
// transcript parse, and the operator is watching exactly then.
const startupLiveBatch = 4

// staggerBatch/staggerInterval pace the walker: staggerBatch boots per
// interval. 39 agents ≈ 18s to full fleet instead of one 90ms burst.
const (
	staggerBatch    = 4
	staggerInterval = 2 * time.Second
)

// startupSpawnPlan decides each agent's launch mode. Persisted suspension
// wins over position — a parked agent never boots just because it sorts
// early. The first liveBatch non-suspended agents (config order, so super/pm
// lead) boot immediately; the rest are staggered.
func startupSpawnPlan(names []string, suspended map[string]bool, liveBatch int) []spawnMode {
	plan := make([]spawnMode, len(names))
	live := 0
	for i, n := range names {
		switch {
		case suspended[n]:
			plan[i] = spawnParked
		case live < liveBatch:
			plan[i] = spawnLive
			live++
		default:
			plan[i] = spawnStaggered
		}
	}
	return plan
}

// staggerStartPanes boots cold-parked panes in batches of staggerBatch per
// staggerInterval. Every boot goes through resumePane, the same path as all
// other wakes — so an agent that receives a message mid-stagger wakes
// immediately via resume-on-message, and the walker's later attempt is a
// no-op (resumePane rechecks IsSuspended under the per-name resume lock).
func (t *TUI) staggerStartPanes(pending []*Pane) {
	for i, p := range pending {
		if i%staggerBatch == 0 {
			select {
			case <-t.quitCh:
				return
			case <-time.After(staggerInterval):
			}
		}
		select {
		case <-t.quitCh:
			return
		default:
		}
		if err := t.resumePane(p, "startup stagger"); err != nil {
			LogWarn("resource", "staggered start failed", "agent", p.Name(), "err", err)
		}
	}
	LogInfo("resource", "staggered startup complete", "panes", len(pending))
}

// suspendCandidate holds the data needed to rank and suspend an agent.
// suspendEligible reports whether a pane may be auto-suspended under memory
// pressure. Extracted from the pressure loop so the rules can be asserted
// directly instead of only through a live memory-pressure scenario.
//
// Only a genuinely IDLE agent is eligible, which is what keeps an agent blocked
// on the operator safe: StateWaitingInput is its own state, not a flavour of
// idle, so it fails this test the same way StateRunning does. Suspending an
// agent the operator is about to answer would be a new bug of exactly the kind
// the attention system exists to prevent -- the question would vanish along with
// the process (ini-2x8.1).
func suspendEligible(alive bool, activity ActivityState, bead string, pinned, focused, inGrace bool) bool {
	if !alive || activity == StateSuspended || activity == StateDead {
		return false
	}
	if activity != StateIdle {
		return false
	}
	if bead != "" {
		return false // Never suspend agents with beads.
	}
	if pinned {
		return false
	}
	if focused {
		return false // Never suspend the focused agent.
	}
	if inGrace {
		return false // Recently resumed, give it time.
	}
	return true
}

type suspendCandidate struct {
	pane           *Pane
	lastOutputTime time.Time
	rssKB          int64
}

// checkSuspendPolicy evaluates memory pressure and suspends LRU idle agents
// if usage exceeds the configured threshold. Runs after each RSS poll.
func (t *TUI) checkSuspendPolicy() {
	total := t.systemMemTotal
	avail := t.systemMemAvail
	if total <= 0 || avail < 0 {
		return // Can't compute pressure without valid memory stats.
	}

	threshold := t.PressureThreshold()

	suspended := 0
	for suspended < maxSuspendPerCycle {
		// Recompute pressure each iteration (avail changes after suspend).
		usedPct := int((total - avail) * 100 / total)
		if usedPct <= threshold {
			return // Below threshold, nothing to do.
		}

		// Build candidate list on the main goroutine.
		var candidates []suspendCandidate
		t.runOnMain(func() {
			focused := t.layoutState.Focused
			for _, pv := range t.panes {
				p, ok := pv.(*Pane)
				if !ok {
					continue
				}
				p.mu.Lock()
				alive := p.alive
				activity := p.activityLocked()
				bead := p.primaryBeadLocked()
				pinned := p.protected
				name := p.name
				lot := p.lastOutputTime
				rss := p.memoryRSS
				inGrace := time.Now().Before(p.resumeGrace)
				p.mu.Unlock()

				if !suspendEligible(alive, activity, bead, pinned, name == focused, inGrace) {
					continue
				}
				candidates = append(candidates, suspendCandidate{
					pane:           p,
					lastOutputTime: lot,
					rssKB:          rss,
				})
			}
		})

		if len(candidates) == 0 {
			LogDebug("resource", "pressure high but no suspend candidates",
				"used_pct", usedPct, "threshold", threshold)
			return
		}

		// Sort by lastOutputTime ascending (oldest/most idle first).
		sort.Slice(candidates, func(i, j int) bool {
			return candidates[i].lastOutputTime.Before(candidates[j].lastOutputTime)
		})

		// The candidate can start work or be replaced before this main-loop
		// turn. Skip a refusal without crediting memory or logging a park.
		var victim suspendCandidate
		if !t.runOnMain(func() {
			for _, candidate := range candidates {
				p := candidate.pane
				if current, ok := t.findLocalPane(p.name); !ok || current != p {
					continue
				}
				if t.parkPaneRecorded(p) == nil {
					victim = candidate
					return
				}
			}
		}) || victim.pane == nil {
			return
		}
		freedKB := victim.rssKB
		victimName := victim.pane.name

		// Update available memory estimate (actual poll happens next cycle).
		avail += freedKB

		idleDur := time.Since(victim.lastOutputTime).Truncate(time.Second)
		detail := fmt.Sprintf("Suspended %s (idle %s, freed %s)",
			victimName, idleDur, formatRSSHuman(freedKB))

		LogInfo("resource", "agent suspended",
			"agent", victimName,
			"idle", idleDur,
			"freed_kb", freedKB,
			"used_pct", usedPct,
			"threshold", threshold)

		EmitEvent(t.agentEvents, AgentEvent{
			Type:   EventAgentSuspended,
			Pane:   victimName,
			Detail: detail,
		})

		suspended++
	}
}

// formatRSSHuman formats kilobytes into a human-readable string.
func formatRSSHuman(kb int64) string {
	if kb > 1048576 {
		return fmt.Sprintf("%.1f GB", float64(kb)/1048576)
	} else if kb > 1024 {
		return fmt.Sprintf("%.0f MB", float64(kb)/1024)
	}
	return fmt.Sprintf("%d KB", kb)
}

// ── Message queue for suspended panes ───────────────────────────────

// maxMessageQueue is the count half of the cap on a pane's held mail
// (ini-pt3j, queue_cap.go): at 500 messages, or 1 MiB of text, a new message
// is refused and nothing held is dropped.
const maxMessageQueue = 500

// QueuedMessage is a message's place in a pane's queue: which message, and
// why it waits. On resume, the queue is drained in FIFO order via injectText.
type QueuedMessage struct {
	*Message
	// Since is when THIS hold began. A message that is held again, for another
	// reason or after a wake, waits anew: every limit and every "held since"
	// counts from here, never from the message's arrival.
	Since time.Time
	// HeldForDialog marks a message deferred because a dialog was open
	// (ini-7txh), as opposed to mail queued for a suspended pane. Only held
	// messages are subject to heldMessageDeadline (ini-1898).
	HeldForDialog bool
	HeldForAgent  bool
	// After marks a message held by send --after: it waits for the running
	// turn to end, its own end, and is never ended by emptyBoxHoldBound.
	// Not kept in the held file: restored, it is ordinary agent mail.
	After bool
	// behindBox marks a message held behind an unsent text in the box, or
	// behind such a message: a later one is not steered past it. Not kept in
	// the held file.
	behindBox bool
	// place is where in the queue an urgent resend took it from (putBack).
	place int
	// DND marks a message held because the pane was in do-not-disturb
	// (ini-x432), and Released is when dnd off let it go: from then on it
	// waits for a dialog like held mail, its deadline counted from Released.
	DND      bool
	Released time.Time
	// watchPending holds a watch line in the queue, untyped, until its
	// MarkHanded is on disk; drains stop at it. Never in the held file.
	watchPending bool
	// listed marks a message initech dnd list has shown to its agent, the only
	// kind initech dnd clear takes. Not kept in the held file: a restart asks for
	// a new list.
	listed bool
}

// wireSuspendResume gives a pane its resume-on-message trigger (ini-g7fl):
// when SendText queues for a suspended pane, the TUI resumes it ON A
// GOROUTINE -- resumePane blocks for the full respawn (waitForInit up to
// 30s), and SendText is reachable from the main loop, where an inline resume
// would freeze the display for that long. resumePane serializes triggers on
// the pane NAME and forwards a stale trigger's mail to the live pane
// (ini-x23q); the queue already holds the message, so an async resume
// delivers it exactly as the synchronous IPC path does.
//
// A failure here is a real one -- the spawn failed or the process died --
// and the mail is already re-queued for the next trigger. It is surfaced to
// the operator as a notification, not only a log line: a message that
// silently stays queued is the loss this path exists to prevent (ini-x23q).
//
// Called from every pane-adoption site. If a future adoption site forgets,
// the message still QUEUES (the primitive guards unconditionally) and is
// delivered on the next resume from any trigger -- degraded to delayed, never
// to lost.
func (t *TUI) wireSuspendResume(p *Pane) {
	p.eventQuit = t.quitCh
	p.setHeldHook(t.held) // every pane window 1 owns writes the held file (ini-8rkg)
	p.SetOnSuspendedMessage(func(pane *Pane) {
		run := t.safeGo
		if run == nil {
			run = func(fn func()) { go fn() }
		}
		run(func() {
			if err := t.resumePane(pane, "queued message"); err != nil {
				if isAtCeiling(err) {
					// Held, not stalled: the gate's clearing wakes it.
					LogInfo("resource", "message held at the machine ceiling", "agent", pane.name, "queued", pane.QueuedMessageCount())
					return
				}
				queued := pane.QueuedMessageCount()
				LogError("resource", "resume-on-message failed; messages remain queued",
					"agent", pane.name, "queued", queued, "err", err)
				EmitEvent(t.agentEvents, AgentEvent{
					Type: EventAgentStalled,
					Pane: pane.name,
					Detail: fmt.Sprintf("Resume failed: %v. %d message(s) still queued; the next message retries.",
						err, queued),
					Time: time.Now(),
				})
			}
		})
	})
}

// EnqueueMessage appends a message to the pane's queue. At the cap
// (queue_cap.go) the message is refused and nothing is dropped. Returns true
// if it was refused.
//
// Thread-safe (guards p.mu): called both from the main goroutine (suspended
// resume path) and from the send goroutine (modal-deferred sends, ini-7txh).
func (p *Pane) EnqueueMessage(text string, enter bool) bool {
	return p.EnqueueMessageFrom(text, enter, "")
}

// EnqueueMessageFrom is EnqueueMessage naming the sender, which the held
// file keeps (ini-8rkg).
func (p *Pane) EnqueueMessageFrom(text string, enter bool, from string) bool {
	return p.enqueueOrRefuse(waitingFrom(newMessage(text, from, enter), time.Now()), sendAgainWhenResumes) != ""
}

// enqueue appends m, or refuses it at the cap; it reports whether it refused.
func (p *Pane) enqueue(m QueuedMessage) bool {
	when := sendAgainWhenResumes
	if m.HeldForDialog {
		when = sendAgainWhenDialog
	}
	return p.enqueueOrRefuse(m, when) != ""
}

// enqueueOrRefuse appends m, or at the cap refuses it and returns the
// refusal line naming when to send again; nothing held is ever dropped
// (ini-pt3j).
func (p *Pane) enqueueOrRefuse(m QueuedMessage, when string) string {
	refusal, _ := p.enqueueReceipt(m, when)
	return refusal
}

// enqueueReceipt is enqueueOrRefuse that returns the held message's receipt
// (ini-yjcy); a refused message gets none.
func (p *Pane) enqueueReceipt(m QueuedMessage, when string) (refusal, receipt string) {
	defer p.heldChanged() // the held file follows every change (ini-8rkg)
	p.mu.Lock()
	if limit := p.queueLimitLocked(m); limit != "" {
		LogInfo("queue", "SEND NOT DELIVERED: queue at its limit", "pane", p.name, "queued", len(p.messageQueue), "limit", limit)
		p.mu.Unlock()
		return queueRefusal(p.name, limit, when), ""
	}
	p.messageQueue = append(p.messageQueue, m)
	p.mu.Unlock()
	p.noteReceipt(m, ReceiptHeld)
	return "", m.Receipt
}

// DrainQueue returns all queued messages in FIFO order and clears the queue.
// Called on resume and on modal-close to deliver buffered messages.
//
// Thread-safe (guards p.mu): called both from the main goroutine (resume) and
// from the pane read/drain goroutine (modal-close re-delivery, ini-7txh).
// PopQueuedMessage removes and returns the head of the queue.
//
// Exists so a drain holds ONE message at a time (ini-1z6i). drainModalQueue
// used to pop the whole queue and then release sendMu between sends, so a
// restart mid-drain destroyed everything already popped -- unreachable by the
// carry, because it lived in a local slice. Popping per message bounds the
// loss to the single message actually in flight.
func (p *Pane) PopQueuedMessage() (QueuedMessage, bool) {
	defer p.heldChanged() // the held file follows every change (ini-8rkg)
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.messageQueue) == 0 || p.messageQueue[0].watchPending {
		return QueuedMessage{}, false // a watch line waits for its MarkHanded (ini-kbpo)
	}
	m := p.messageQueue[0]
	p.messageQueue = p.messageQueue[1:]
	return m, true
}

func (p *Pane) DrainQueue() []QueuedMessage {
	defer p.heldChanged() // the held file follows every change (ini-8rkg)
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.messageQueue) == 0 {
		return nil
	}
	msgs := p.messageQueue
	p.messageQueue = nil
	return msgs
}

// QueueLen returns the number of messages waiting in the queue.
func (p *Pane) QueueLen() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.messageQueue)
}

// typeWakeMail types the messages that woke np, in order, each with a gap, and
// then lets the queue go. Everything that came while np started came after them:
// the queue and every new send wait for the last one (wakeMailInHand). When one
// stays in the box, or a dialog is up, the rest waits at the front of the queue.
func (t *TUI) typeWakeMail(np *Pane, msgs []QueuedMessage) {
	for i, msg := range msgs {
		if dialog := paneHasModal(np); dialog || np.boxWaits.Load() {
			np.wakeMailToFront(msgs[i:], dialog)
			break
		}
		np.typingNext() // marked typing in the held file before it goes in
		v := t.injectText(np, msg)
		if np.isQueued(msg.Message) { // held again inside the send, at the end of the queue
			np.wakeMailToFront(msgs[i:], v.Outcome == DeliveryDeferred)
			np.typedOne()
			break
		}
		if v.Receipt == "" {
			np.settleReceipt(msg, v)
		}
		np.typedOne() // after its end is known: in between, the same words again would find neither
		if len(msgs) > 1 {
			time.Sleep(queueDrainInterval)
		}
	}
	np.mu.Lock()
	for i := range np.messageQueue {
		// Until these are typed a new send may not slip in before them.
		np.messageQueue[i].behindBox = true
	}
	waiting := len(np.messageQueue) > 0
	np.mu.Unlock()
	if waiting {
		np.startModalDrain()
	}
}

// isQueued reports whether m waits on the pane's queue.
func (p *Pane) isQueued(m *Message) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(p.messageQueue, func(q QueuedMessage) bool { return q.Message == m })
}

// wakeMailToFront puts what a wake could not type at the front of the queue,
// in its order. At a dialog it waits like all mail there, from now.
func (p *Pane) wakeMailToFront(rest []QueuedMessage, dialog bool) {
	defer p.heldChanged()
	p.mu.Lock()
	defer p.mu.Unlock()
	front := slices.Clone(rest)
	for i := range front {
		front[i].Since, front[i].HeldForDialog, front[i].behindBox = time.Now(), dialog, true
	}
	later := slices.DeleteFunc(p.messageQueue, func(q QueuedMessage) bool {
		return slices.ContainsFunc(rest, func(r QueuedMessage) bool { return r.Message == q.Message })
	})
	p.messageQueue, p.heldInHand, p.heldTyping = append(front, later...), nil, nil
}

// wakeMailInHand reports that a wake still types the mail that caused it.
func (p *Pane) wakeMailInHand() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.heldInHand) > 0 || p.heldTyping != nil
}

// maybeDrainModalQueue re-delivers messages that were deferred while a Claude
// modal was open (ini-7txh), once that modal has closed. Called from readLoop
// after every PTY read; it is cheap when the queue is empty. The actual
// delivery runs in a guarded goroutine so the read loop is never blocked, and a
// single in-flight drain is enforced via p.modalDraining.
func (p *Pane) maybeDrainModalQueue() {
	if p.QueueLen() == 0 || p.InDND() {
		return // nothing to drain, or do-not-disturb holds it (ini-x432).
	}
	if p.boxWaits.Load() {
		return // it waits behind the text in the box, whose end starts the drain
	}
	if p.agentReader() != noAgentReader {
		if !p.readAgentFrame().free() || p.dialogLatched() {
			return
		}
	} else if paneHasModal(p) {
		return // still blocked; wait for the modal to close.
	}
	p.startModalDrain()
}

// startModalDrain runs drainModalQueue on its own goroutine unless one is
// already running for this pane. Every drain trigger (readLoop and the
// maintenance tick) goes through here, so two drains never pop the same
// queue at once (ini-1898).
func (p *Pane) startModalDrain() {
	p.mu.Lock()
	if p.modalDraining {
		p.mu.Unlock()
		return
	}
	p.modalDraining = true
	p.mu.Unlock()

	run := func() {
		defer func() {
			p.mu.Lock()
			p.modalDraining = false
			p.mu.Unlock()
		}()
		p.drainModalQueue()
	}
	if p.safeGo != nil {
		p.safeGo(run)
	} else {
		go run()
	}
}

// drainModalQueue delivers all buffered messages in FIFO order via SendText.
// SendText is modal-aware: if a modal has reopened mid-drain, the remaining
// messages are safely re-enqueued rather than injected into the picker.
// Messages are spaced by queueDrainInterval to give the agent time to process.
func (p *Pane) drainModalQueue() {
	if p.agentReader() != noAgentReader {
		p.drainAgentQueue()
		return
	}
	if paneHasModal(p) {
		return // a modal reopened before the drain ran; leave the queue intact.
	}
	// ONE AT A TIME (ini-1z6i). This used to DrainQueue() the lot and then
	// release sendMu between sends, so a restart part-way through destroyed
	// every message already popped -- they lived in a local slice where
	// restartPane's carry could not reach them. Holding one keeps the rest in
	// the queue, which is the only durable record of mail we have accepted and
	// not yet delivered.
	//
	// STOP WHEN A MESSAGE IS RE-HELD (ini-1898). The dialog is checked before
	// every pop, and a message the send path hands back (the dialog came back
	// between that check and the send) returns to the FRONT of the queue with
	// its original time and ends this drain. Before, it went to the back, the
	// loop popped it again after queueDrainInterval, and a dialog that never
	// closed -- a dead pane's -- spun the drain at 2/s for hours, logging a
	// fresh "deferred" line each pass.
	for {
		// A dead pane's mail is the maintenance tick's to report
		// (resolveHeldMail); handing it to a closed PTY would lose it silently.
		// Do-not-disturb holds the queue until dnd off starts a drain.
		if paneHasModal(p) || !p.IsAlive() || p.InDND() || p.boxWaits.Load() {
			return
		}
		// A pane still starting takes nothing yet (ini-krly, R1): the drain
		// waits for it to be ready, at most until its startup window ends
		// (startedAt + startupGateWindow), when it no longer reads starting.
		// The wait comes before the pop, so the message stays queued and in
		// held.yaml; a pane that closes meanwhile keeps it there.
		p.mu.Lock()
		windowEnd := p.startedAt.Add(startupGateWindow)
		p.mu.Unlock()
		if !p.waitUntilReady(time.Until(windowEnd)) {
			return
		}
		if p.wakeMailInHand() {
			return // its end starts a drain (typeWakeMail)
		}
		m, ok := p.PopQueuedMessage()
		if !ok {
			return
		}
		p.beginRedelivery(m)
		v := p.sendText(m.Text, m.Enter, true, sendOrigin{From: m.From, Msg: m.Message})
		if !p.redeliveryKept() {
			return // re-held at the front: the dialog is back; wait for it.
		}
		if v.Receipt == "" {
			p.settleReceipt(m, v)
		}
		p.endRedelivery() // after its end is known, as in typeWakeMail
		if (m.HeldForDialog || m.DND) && !p.IsSuspended() && v.Outcome == DeliveryDelivered {
			LogInfo("inject", "held message delivered", "pane", p.name, "dnd", m.DND,
				"waited", time.Since(m.Since).Round(time.Second))
		}
		if p.QueuedMessageCount() > 0 {
			time.Sleep(queueDrainInterval)
		}
	}
}

// ── Resume-on-message ───────────────────────────────────────────────

// teardownWaitBound is how long a resume waits for the old pane to stop: the
// two seconds of the busy grace, plus a margin.
const teardownWaitBound = 3 * time.Second

// resumeTimeout is how long to wait for a resumed agent to initialize
// before giving up.
const resumeTimeout = 30 * time.Second

// queueDrainInterval is the delay between delivering queued messages to a
// resumed pane. Gives Claude time to process each message.
const queueDrainInterval = 500 * time.Millisecond

// resumeLockFor returns the per-name resume lock for agentName (ini-x23q).
func (t *TUI) resumeLockFor(agentName string) *sync.Mutex {
	t.resumeLocksMu.Lock()
	defer t.resumeLocksMu.Unlock()
	if t.resumeLocks == nil {
		t.resumeLocks = make(map[string]*sync.Mutex)
	}
	mu, ok := t.resumeLocks[agentName]
	if !ok {
		mu = &sync.Mutex{}
		t.resumeLocks[agentName] = mu
	}
	return mu
}

// resumePane respawns a suspended pane and drains its message queue.
// Called from the IPC send handler when a message targets a suspended agent,
// and from wireSuspendResume's callback when SendText queues on one. Blocks
// until the agent is initialized and all queued messages are delivered, or
// returns an error if the respawn fails. On failure the message queue is
// preserved for the next attempt.
//
// ONE RESUME PER PANE NAME, AND THE LOSER FORWARDS (ini-x23q). Concurrent
// triggers are serialized on the pane's IDENTITY (t.resumeLockFor), not on
// the object: a resume REPLACES the *Pane in t.panes, so a second trigger
// that arrived holding the old pointer -- the IPC lookup, the window pump,
// a SendText callback fired mid-swap -- used to re-check the OLD object's
// suspended flag (never cleared, correctly: its PTY is closed), spawn a
// second process, fail "pane not found in list" and strand whatever it had
// queued on the dead object (qa3, 2026-09-12, shipper). Now, under the name
// lock, the trigger first resolves the CURRENT object for the name: if it is
// a different object, a winner already resumed -- the trigger hands its
// stale queue to the live pane and returns; if it is this object and alive,
// nothing to do; only "this object, still suspended" performs the resume.
func (t *TUI) resumePane(pane *Pane, senderName string) error {
	return t.resumePaneDrain(pane, senderName, false)
}

// resumePaneDrain is resumePane; with asyncDrain the queued mail is typed on
// its own goroutine once the agent is up, so a sender waiting on the wake does
// not also wait for the whole queue behind it (ini-pt3j: 500 queued at 500 ms
// apart would outlast any send reply). The name lock passes to that goroutine,
// so another wake still waits for the delivery to finish.
func (t *TUI) resumePaneDrain(pane *Pane, senderName string, asyncDrain bool) error {
	agentName := pane.name
	lock := t.resumeLockFor(agentName)
	lock.Lock()
	lockPassed := false
	defer func() {
		if !lockPassed {
			lock.Unlock()
		}
	}()

	var current *Pane
	var wasSuspended bool
	if !t.runOnMain(func() {
		for _, pv := range t.panes {
			if lp, ok := pv.(*Pane); ok && lp.name == agentName {
				current = lp
				// A deferred first boot also uses a parked pane. Only a
				// previous process or a recorded suspension has a past.
				wasSuspended = !lp.startedAt.IsZero() || (t.fleet != nil && t.fleet.IsSuspended(agentKey(lp)))
				break
			}
		}
	}) {
		return fmt.Errorf("resume %s: TUI shutting down", agentName)
	}
	if current == nil {
		// Removed from the fleet. The queue on the object is untouched.
		return fmt.Errorf("resume %s: pane not found in list", agentName)
	}
	if current != pane {
		// Stale pointer: the swap already happened. Hand over rather than
		// fail -- the mail is the point of the resume.
		msgs := pane.DrainQueue()
		LogInfo("resource", "resume trigger held a replaced pane; handing its mail to the live pane",
			"agent", agentName, "trigger", senderName, "queued_msgs", len(msgs))
		if current.agentReader() != noAgentReader {
			giveQueueToRestartedPane(current, msgs)
			current.maybeDrainModalQueue()
			return nil
		}
		current.typeInHand(msgs) // seen there by new sends and by the same words again
		for i, m := range msgs {
			current.typingNext()
			// SendText delivers if the live pane is up, or queues and
			// re-triggers (on its own goroutine, which waits on this same
			// name lock) if the winner's process died and it is parked again.
			v := current.sendText(m.Text, m.Enter, true, sendOrigin{From: m.From, Msg: m.Message})
			if v.Receipt == "" {
				current.settleReceipt(m, v)
			}
			current.typedOne()
			if i < len(msgs)-1 {
				time.Sleep(queueDrainInterval)
			}
		}
		if current.QueueLen() > 0 && !current.IsSuspended() {
			current.startModalDrain()
		}
		return nil
	}
	// Re-check: another trigger may have already resumed this very object
	// -- or it was never parked.
	if !pane.IsSuspended() {
		return nil
	}
	// The machine ceiling (ini-49q): every wake asks the one gate here,
	// before anything is spawned. A refusal leaves the pane parked with its
	// queue untouched, and the words on the pane.
	if err := t.admitAgent(pane, agentName, senderName); err != nil {
		return err
	}

	// The old child must be gone before a new one starts on the same session,
	// and a send that ended held has its message on the queue by then.
	if !pane.awaitTeardown(teardownWaitBound) {
		LogWarn("resource", "resuming while the old pane is still stopping", "agent", agentName)
	}

	LogInfo("resource", "resuming agent", "agent", agentName, "trigger", senderName)

	// Get old dimensions with fallback for dead panes.
	rawCols, rawRows := pane.emuSize() // never waits on the pane (ini-psjt)
	cols, rows := rawCols, rawRows
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}

	// Rebuild config from the project to pick up any initech.yaml changes.
	cfg := pane.cfg
	if t.paneConfigBuilder != nil {
		if fresh, err := t.paneConfigBuilder(agentName); err == nil {
			fresh.Env = append(fresh.Env, agentIdentityEnv(agentName, t.sockPath)...)
			cfg = fresh
		}
	}
	// The successor must carry the SAME identity, or the per-name
	// serialization above cannot find it: a config with no Name (tests, an
	// ad-hoc caller) would otherwise swap in a nameless pane and every later
	// trigger for agentName would report it removed.
	if cfg.Name == "" {
		cfg.Name = agentName
	}
	// Create new pane process off-main (may fork/exec).
	LogInfo("resource", "resume spawn size", "agent", agentName,
		"rows", rows, "cols", cols, "emu_h", rawRows, "emu_w", rawCols)
	codex := wasSuspended && plainCodex(cfg)
	var deadline time.Time
	var thread, reason, notice string
	wake := cfg
	if codex {
		deadline = time.Now().Add(resumeTimeout)
		thread, reason = codexWakeThread(cfg, t.codexLookup)
		if thread != "" {
			wake.Command = append(slices.Clone(cfg.Command), "resume", thread)
		}
	}
	var np *Pane
	for {
		var err error
		np, err = t.spawnPane(wake, rows, cols)
		if err != nil {
			LogError("resource", "resume failed", "agent", pane.name, "err", err)
			return fmt.Errorf("resume %s: %w", pane.name, err)
		}
		np.inheritMemory(pane) // before it runs: one memory, one lock
		if !codex {
			break
		}

		// Keep the old pane parked with its mail until we know which
		// child lives. Never save the one-shot selector for restart.
		np.cfg.Command = cfg.Command
		np.codexThread = thread
		np.safeGo = t.safeGo
		np.startTerminal()
		ready := np.codexResumeReady(t.quitCh, deadline)
		if thread != "" && !np.IsAlive() {
			np.Close()
			thread, reason = "", "Codex exited while resuming"
			wake = cfg
			continue // One ordinary start, using only the remaining time.
		}
		if !ready {
			notice = ResumeUnconfirmed(agentName)
		} else if reason != "" {
			notice = fmt.Sprintf("%s is awake with a new session: its earlier conversation could not be continued (%s); re-dispatch its bead", agentName, reason)
		}
		break
	}

	fresh := wakesAnew(cfg.Command, codex && thread == "")
	// Replace the old pane in t.panes on the main goroutine.
	var replaced bool
	var msgs []QueuedMessage
	t.runOnMain(func() {
		for i, p := range t.panes {
			if p == pane {
				np.inheritViewport(pane)
				np.eventCh = t.agentEvents
				t.wireSuspendResume(np)
				np.protected = pane.protected
				if len(pane.beadIDs) > 0 {
					np.beadIDs = make([]string, len(pane.beadIDs))
					copy(np.beadIDs, pane.beadIDs)
				}
				np.beadTitle = pane.beadTitle
				// The override and the derived bead wake with the pane too, so
				// a restart neither forgets an initech bead nor waits a poll to
				// show what bd says (ini-wra.1).
				np.lastNamed = pane.lastNamed
				np.derivedBead, np.derivedTitle = pane.derivedBead, pane.derivedTitle
				np.derivedUpdatedAt, np.derivedSince = pane.derivedUpdatedAt, pane.derivedSince
				np.beadStale = pane.beadStale
				np.lastAnswer = append([]bdBead(nil), pane.lastAnswer...)
				np.answeredOnce = pane.answeredOnce
				// The session-bead record's fields wake too (ini-wra.2): the
				// configured command resumes the session (--continue), so the
				// interval reopens at the wake with the same session id. A
				// fresh session replaces it at its first entry.
				np.derivedFrom, np.overrideSince = pane.derivedFrom, pane.overrideSince
				np.sessionID, np.sessionSince = pane.sessionID, pane.sessionSince
				// The no-bead marker wakes with the pane, as its beads do.
				np.noBeadWork = pane.noBeadWork
				carryFleetIdentity(np, pane)
				// Carried explicitly: the spawn stagger routes EVERY deferred
				// agent through this path, so a dropped field here is no
				// longer an edge case — it is the fleet's default boot path.
				np.idleWithBeadThreshold = pane.idleWithBeadThreshold
				// Clear the persisted suspension: this agent is awake, so the
				// next launch must boot it again.
				if err := t.fleetState().SetSuspended(agentKey(np), false); err != nil {
					LogWarn("resource", "failed to clear persisted suspension", "agent", np.name, "err", err)
				}
				if codex {
					np.startJournal()
				} else {
					np.safeGo = t.safeGo
					np.Start()
				}
				// The window server serves pane OBJECTS; replacePane hands it
				// the successor, or every attached window loses this agent's
				// stream and input on the first wake.
				t.replacePane(i, np)
				if fresh {
					np.forgetWentIn()
				}
				t.applyLayout()
				replaced = true

				// Drain the queue from the old pane while on main. The new
				// pane holds them in hand (the held file keeps them) until
				// each is typed (ini-8rkg).
				msgs = pane.DrainQueue()
				if np.agentReader() != noAgentReader {
					giveQueueToRestartedPane(np, msgs)
					msgs = nil
				} else {
					np.typeInHand(msgs)
				}
				break
			}
		}
	})

	if !replaced {
		// Removed from the fleet between the resolve above and the swap.
		// The queue was only drained inside the found branch, so the mail
		// is still on the object.
		np.Close()
		return fmt.Errorf("resume %s: pane not found in list", pane.name)
	}

	// Set resume grace on the NEW pane to prevent immediate re-suspension.
	np.SetResumeGrace(time.Now().Add(resumeGraceDuration))

	// Codex has used its startup wait already, including any fallback.
	sawOutput := true
	if !codex {
		if err := t.waitForInit(np); err != nil {
			sawOutput = false
			LogWarn("resource", "resume init timeout", "agent", np.name, "err", err)
		}
	}

	// DRAIN ONLY INTO A LIVING PROCESS (ini-g7fl edge, caught by its own
	// test): a respawn whose exec failed leaves a structurally-complete pane
	// with a dead child, and draining into it delivered every queued message
	// to a corpse -- silent loss THROUGH the recovery path, the exact shape
	// the whole fix exists to end. If the new pane is not alive, the messages
	// go back on ITS queue and it is marked suspended, so the next send (any
	// entry point) retriggers resume; the caller gets an error, so the IPC
	// path reports honestly instead of "resumed and delivered".
	// IsAlive alone lags (it flips when readLoop sees EOF); the process
	// itself is the authority. An exec-failed child produces OUTPUT (the
	// shell's error text), so waitForInit returning success proves nothing
	// about health -- signal 0 does.
	// PLATFORM-SPLIT PROBE (ini-uop2). Signal(0) is a liveness check on unix
	// and NOT A CHECK AT ALL on Windows, where Go returns EWINDOWS for every
	// signal but Kill without consulting the process -- so this answered
	// "dead" for every living pane and made wake a one-way door for Windows
	// operators. Unix behaviour is byte-identical to before.
	dead := !np.IsAlive()
	if !dead && np.cmd != nil && np.cmd.Process != nil && !childProcessAlive(np.cmd.Process) {
		dead = true
	}
	if dead {
		np.mu.Lock()
		np.messageQueue = append(slices.Clone(msgs), np.messageQueue...)
		np.heldInHand = nil // on the queue again, ahead of what came meanwhile
		np.suspended = true
		np.activity = StateSuspended
		np.mu.Unlock()
		LogError("resource", "resume produced a dead process; messages re-queued",
			"agent", agentName, "queued", len(msgs))
		return fmt.Errorf("resume %s: process died during startup; %d message(s) remain queued", agentName, len(msgs))
	}

	if notice != "" && senderName != resumeCommand {
		t.sendInitechLine(notice)
	}

	// DELIVER ONLY INTO A LISTENING PROCESS (ini-hbj4, the timing half of
	// g7fl's liveness half): wait for boot output to settle first. Gated on
	// msgs so message-less wakes (startup stagger) pay nothing.
	//
	// ONLY A CHILD THAT SPOKE HAS SOMETHING TO SETTLE (ini-hbj4 round 2,
	// shipper's 9IMX bisect). waitForInit already gave every pane its full
	// 30s to produce a first byte; a pane that produced NONE has no boot
	// output to quiesce, so waiting burns the whole 15s cap for nothing and
	// pushed the auto-resume path from ~31s to ~45s -- past the suspend-guard
	// rig's own deadline. Silent children (the rig's read-echo fixture, and
	// any agent that starts mute) deliver exactly as they did before hbj4.
	//
	// RE-LANDED 2026-09-12 against a darwin instrument that can tell delivered
	// from echoed (the fixture asserts GOT:, content only a reading child can
	// produce). The four August reverts were linux/windows CI reds on the
	// fixtures; those legs are untested by ruling now (ini-ibsm), and the
	// original darwin loss -- live-measured 2/2 on the operator's fleet --
	// is what this closes.
	deliver := func() {
		if np.agentReader() != noAgentReader {
			np.maybeDrainModalQueue()
		}
		// The quiescence wait is part of the delivery, so an async drain's
		// sender is not held by it either (ini-pt3j).
		if len(msgs) > 0 && sawOutput {
			if !t.waitForOutputQuiescence(np, resumeQuiesceStable, resumeQuiesceCap) {
				LogWarn("resource", "delivering queued messages without quiescence (cap or quit)",
					"agent", agentName, "queued", len(msgs))
			}
		}
		t.typeWakeMail(np, msgs)

		// NOT gated on sawOutput, deliberately (ini-hbj4 round 3): the delivery
		// loop above runs unconditionally, so a silent child's messages ARE
		// delivered and the event must say so. sawOutput answers "did the child
		// speak?" (the quiescence wait's question); this line answers "did we
		// deliver?" -- different questions that happened to have textually
		// identical predicates, which is how round 2 gave them one answer
		// (shipper's f5bab05 review). Two questions, two answers.
		detail := fmt.Sprintf("Resumed %s (message from %s)", agentName, senderName)
		if len(msgs) > 0 {
			detail += fmt.Sprintf(", delivered %d queued", len(msgs))
		}

		if notice != "" {
			detail = notice
		}
		LogInfo("resource", "agent resumed",
			"agent", agentName,
			"trigger", senderName,
			"queued_msgs", len(msgs))

		EmitEvent(t.agentEvents, AgentEvent{
			Type:   EventAgentResumed,
			Pane:   agentName,
			Detail: detail,
		})
	}
	if asyncDrain {
		lockPassed = true
		t.safeGo(func() {
			defer lock.Unlock()
			deliver()
		})
		return nil
	}
	deliver()
	if notice != "" && senderName == resumeCommand {
		return errors.New(notice)
	}
	return nil
}

// Quiescence gate for the queued-message drain (ini-hbj4): a wake delivers
// only after the child has stopped producing output for resumeQuiesceStable,
// because "produced its first output" is not "accepting input" -- Claude Code
// with a large --continue transcript renders for seconds and flushes stdin at
// raw-mode entry, eating anything delivered early (live-measured 2/2 loss;
// the same wake delivered fine months of transcript ago). Quiescence over
// chrome-matching: agent-agnostic, no coupling to any footer string.
const (
	resumeQuiesceStable = 600 * time.Millisecond
	resumeQuiesceCap    = 15 * time.Second
)

// waitForOutputQuiescence blocks until the pane has produced no PTY output
// for stable (true), or cap/quit expires (false). Callers deliver either way
// -- a cap expiry is a loud log, never a dropped message.
func (t *TUI) waitForOutputQuiescence(pane *Pane, stable, cap time.Duration) bool {
	return waitForQuiescence(pane.LastOutputTime, stable, cap, t.quitCh)
}

// waitForQuiescence is the ini-hbj4 rule over any output clock: true once the
// clock has stood still for stable, false at cap or when quit closes. A nil
// quit never fires. Shared by the wake drain and the startup send gate
// (ini-i35w) so the two cannot disagree about when a child is listening.
func waitForQuiescence(lastOutput func() time.Time, stable, cap time.Duration, quit <-chan struct{}) bool {
	deadline := time.Now().Add(cap)
	for {
		last := lastOutput()
		if !last.IsZero() && time.Since(last) >= stable {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-quit:
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// spawnPane creates the pane for a wake or hot add: NewPane unless a test
// set t.paneSpawner.
func (t *TUI) spawnPane(cfg PaneConfig, rows, cols int) (*Pane, error) {
	if t.paneSpawner != nil {
		return t.paneSpawner(cfg, rows, cols)
	}
	return NewPane(cfg, rows, cols)
}

// waitForInit polls a newly started pane for signs of initialization.
// Returns nil when PTY output is detected, or an error after resumeTimeout.
func (t *TUI) waitForInit(pane *Pane) error {
	deadline := time.After(resumeTimeout)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()

	for {
		select {
		case <-tick.C:
			if !pane.LastOutputTime().IsZero() {
				return nil // Agent produced output, it's alive.
			}
		case <-deadline:
			return fmt.Errorf("timeout waiting for %s to initialize", pane.name)
		case <-t.quitCh:
			return fmt.Errorf("TUI shutting down")
		}
	}
}

// carryFleetIdentity moves the fleet-canonical number onto a REPLACEMENT pane
// (ini-hbfp).
//
// Respawning replaces the *Pane object, and the replacement is built fresh --
// so every piece of identity the old pane carried has to be moved across by
// hand right here. fleetNum was the one nobody moved: the list above copies
// region, protected, beads and thresholds, and the stamp silently stayed at
// zero.
//
// WHAT THAT COST: an unstamped pane falls into agentsGridNumber's fallback and
// is renumbered AFTER the stamped range, in this window's local pane order. So
// window 1 renumbered every staggered agent it respawned while window 2 --
// which re-derives numbers from the ordered hello_ok list on each connect --
// kept the canonical ones. Number 5 meant a different agent on each monitor,
// which is precisely the harm ini-6m4 canonized against, and grab-by-number
// and number-addressed search both act on it.
//
// A named function rather than one more assignment in the list, because the
// list is what failed: this one has a test, and the next reader looking for
// "what must survive a respawn" has somewhere to add to.
func carryFleetIdentity(np, old *Pane) {
	if np == nil || old == nil {
		return
	}
	np.fleetNum = old.fleetNum
}
