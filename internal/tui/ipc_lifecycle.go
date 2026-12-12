// ipc_lifecycle.go contains IPC handlers for pane lifecycle operations:
// stop, start, restart, add, and remove. These handlers create, replace,
// or destroy panes in the running TUI session.
//
// Separated from ipc.go (which owns the socket server, router, and
// message-oriented handlers) to reduce merge conflicts when lifecycle
// and messaging logic are edited concurrently.
package tui

import (
	"fmt"
	"net"
	"os"
	"regexp"
	"slices"
	"sync"
	"time"
)

// agentNameRe mirrors config.roleNameRe: letters, digits, hyphens, underscores.
var agentNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

const maxAgentNameLen = 64

// handleIPCReload forwards reload_agents to a connected peer's daemon: the
// bounce-free "your config changed, spawn the new roles" verb (ini-ap3i).
// Target is the PEER name (machine), not an agent.
func (t *TUI) handleIPCReload(conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required (a peer name, e.g. support)"})
		return
	}
	var mux *ControlMux
	if !t.runOnMain(func() {
		for _, p := range t.panes {
			if rp, ok := p.(*RemotePane); ok && paneIsRemoteMachine(rp) && rp.Host() == req.Target {
				mux = rp.Mux()
				return
			}
		}
	}) {
		writeIPCResponse(conn, IPCResponse{Error: "TUI shutting down"})
		return
	}
	if mux == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf(
			"reload %q: no connected agents from that peer — the machine is unreachable or has never attached, nothing was done", req.Target)})
		return
	}
	LogInfo("remote-lifecycle", "forwarding", "action", "reload", "machine", req.Target)
	resp, err := mux.RequestRaw(struct {
		Action string `json:"action"`
		Prune  bool   `json:"prune,omitempty"`
	}{"reload_agents", req.Prune})
	LogInfo("remote-lifecycle", "response", "action", "reload", "machine", req.Target, "ok", err == nil && resp.OK, "err", fmt.Sprint(err), "remoteErr", resp.Error)
	if err != nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("reload on machine %q: %v", req.Target, err)})
		return
	}
	if !resp.OK {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("machine %q: %s", req.Target, resp.Error)})
		return
	}
	writeIPCResponse(conn, IPCResponse{OK: true, Data: fmt.Sprintf("machine %s: %s", req.Target, resp.Target)})
}

// remoteLifecycleIfRemote forwards a lifecycle action to the owning peer's
// daemon when the target names a remote-machine agent (support:super). Returns
// true if the target was remote and a response was written — the caller stops
// either way. The daemon side has carried stop_agent/restart_agent for its
// zero-config flow all along (daemon_agent_ctrl.go); this is the hub-side
// routing that was missing: "initech restart support:super" said pane-not-
// found while the wire underneath spoke the verb fluently (ini-ap3i's
// operator-verified session, 2026-08-15).
//
// Honesty rules (ini-om0's lesson, one command over): a disconnected peer or a
// remote rejection is an ERROR named to the operator, never a silent success —
// and every success names WHICH MACHINE acted, because a lifecycle verb that
// might act locally or an ocean away must never leave that ambiguous.
func (t *TUI) remoteLifecycleIfRemote(conn net.Conn, req IPCRequest, action string) bool {
	var rp *RemotePane
	if !t.runOnMain(func() {
		for _, p := range t.panes {
			r, ok := p.(*RemotePane)
			if ok && paneIsRemoteMachine(r) && paneDisplayName(r) == req.Target {
				rp = r
				return
			}
		}
	}) {
		writeIPCResponse(conn, IPCResponse{Error: "TUI shutting down"})
		return true
	}
	if rp == nil {
		return false // Not a remote target; caller proceeds locally.
	}
	host := rp.Host()
	mux := rp.Mux()
	if mux == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf(
			"%s %q: peer %q is not connected — the remote daemon is unreachable, nothing was done", action, req.Target, host)})
		return true
	}
	var cmd any
	switch action {
	case "stop":
		cmd = StopAgentCmd{Action: "stop_agent", Name: rp.Name()}
	case "restart":
		cmd = RestartAgentCmd{Action: "restart_agent", Name: rp.Name()}
	default:
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf(
			"%s %q: remote daemons support stop and restart only (no start_agent on the wire) — use restart to respawn", action, req.Target)})
		return true
	}
	LogInfo("remote-lifecycle", "forwarding", "action", action, "agent", rp.Name(), "machine", host)
	resp, err := mux.RequestRaw(cmd)
	LogInfo("remote-lifecycle", "response", "action", action, "machine", host, "ok", err == nil && resp.OK, "err", fmt.Sprint(err), "remoteErr", resp.Error)
	if err != nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf(
			"%s %q on machine %q: send failed: %v", action, req.Target, host, err)})
		return true
	}
	if !resp.OK {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf(
			"%s %q: machine %q refused: %s", action, req.Target, host, resp.Error)})
		return true
	}
	writeIPCResponse(conn, IPCResponse{OK: true, Data: fmt.Sprintf("%s %s on machine %s", action, rp.Name(), host)})
	return true
}

func (t *TUI) handleIPCStop(conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required"})
		return
	}
	if t.remoteLifecycleIfRemote(conn, req, "stop") {
		return
	}
	var pane *Pane
	if !t.runOnMain(func() { pane = t.findPane(req.Target) }) {
		writeIPCResponse(conn, IPCResponse{Error: "TUI shutting down"})
		return
	}
	if pane == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q not found", req.Target)})
		return
	}
	// Wait for any in-flight send to finish before closing.
	pane.cutWakeProof()
	pane.sendMu.Lock()
	defer pane.sendMu.Unlock()
	if !pane.IsAlive() {
		writeIPCResponse(conn, IPCResponse{OK: true, Data: "already stopped"})
		return
	}
	pane.closeHoldingSendMu() // sendMu is held above.
	EmitEvent(t.agentEvents, AgentEvent{
		Type:   EventAgentStopped,
		Pane:   req.Target,
		Detail: "Stopped " + req.Target,
	})
	writeIPCResponse(conn, IPCResponse{OK: true})
}

func (t *TUI) handleIPCStart(conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required"})
		return
	}
	if t.remoteLifecycleIfRemote(conn, req, "start") {
		return
	}
	// Find the pane pointer and index on main to avoid races on t.panes.
	var old *Pane
	var oldIdx int
	if !t.runOnMain(func() {
		for i, p := range t.panes {
			if p.Name() == req.Target {
				if lp, ok := p.(*Pane); ok {
					old = lp
					oldIdx = i
				}
				return
			}
		}
	}) {
		writeIPCResponse(conn, IPCResponse{Error: "TUI shutting down"})
		return
	}
	if old == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q not found. To create a new pane, use: initech add %s", req.Target, req.Target)})
		return
	}
	// A SUSPENDED agent is not a stopped one (ini-i35w). Its process is gone,
	// so it fails IsAlive below and start used to cold-spawn it -- dropping
	// the mail queued while it was parked and the bead ids, both of which
	// resume carries over. Refused, and the right verb named, rather than
	// silently resumed: start's contract is stopped agents, and a start that
	// quietly resumed would also deliver queued mail the caller never asked
	// about.
	if old.IsSuspended() {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("%s is suspended — use initech resume %s", req.Target, req.Target)})
		return
	}
	if old.IsAlive() {
		writeIPCResponse(conn, IPCResponse{OK: true, Data: "already running"})
		return
	}
	if err := t.admitAgent(old, req.Target, "start"); err != nil {
		writeIPCResponse(conn, IPCResponse{Error: err.Error()})
		return
	}
	// Create the new pane off-main (may fork/exec).
	cols, rows := old.emuSize() // never waits on the pane (ini-psjt)
	// Dead panes may report zero dimensions; use sensible defaults.
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	// Rebuild config from the project to pick up any initech.yaml changes.
	cfg := old.cfg
	if t.paneConfigBuilder != nil {
		if fresh, err := t.paneConfigBuilder(req.Target); err == nil {
			fresh.Env = append(fresh.Env, agentIdentityEnv(req.Target, t.sockPath)...)
			cfg = fresh
		}
	}
	np, err := NewPane(cfg, rows, cols)
	if err != nil {
		LogError("pane", "start failed", "name", req.Target, "err", err)
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("start failed: %v", err)})
		return
	}
	np.eventCh = t.agentEvents
	t.wireSuspendResume(np)
	np.safeGo = t.safeGo
	np.protected = old.IsProtected()
	// Replace in t.panes on main; re-verify index is still valid.
	if !t.runOnMain(func() {
		if oldIdx < len(t.panes) && t.panes[oldIdx] == old {
			np.inheritViewport(old)
			np.Start()
			t.replacePane(oldIdx, np)
			t.applyLayout()
		} else {
			np.Close() // Index shifted; discard new pane.
		}
	}) {
		np.Close() // TUI shutting down; clean up the new pane.
	}
	LogInfo("pane", "started", "name", req.Target)
	EmitEvent(t.agentEvents, AgentEvent{
		Type:   EventAgentStarted,
		Pane:   req.Target,
		Detail: "Started " + req.Target,
	})
	writeIPCResponse(conn, IPCResponse{OK: true})
}

func (t *TUI) handleIPCRestart(conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required"})
		return
	}
	if t.remoteLifecycleIfRemote(conn, req, "restart") {
		return
	}
	// Find the pane pointer and index on main to avoid races on t.panes.
	var old *Pane
	var oldIdx int
	if !t.runOnMain(func() {
		for i, p := range t.panes {
			if p.Name() == req.Target {
				if lp, ok := p.(*Pane); ok {
					old = lp
					oldIdx = i
				}
				return
			}
		}
	}) {
		writeIPCResponse(conn, IPCResponse{Error: "TUI shutting down"})
		return
	}
	if old == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q not found", req.Target)})
		return
	}
	// Rebuild config from the project to pick up any initech.yaml changes
	// (e.g. role_overrides.command added after initial spawn).
	cfg := old.cfg
	if t.paneConfigBuilder != nil {
		if fresh, err := t.paneConfigBuilder(req.Target); err == nil {
			fresh.Env = append(fresh.Env, agentIdentityEnv(req.Target, t.sockPath)...)
			cfg = fresh
		}
	}
	n, err := t.restartOffMain(old, oldIdx, cfg)
	notice, live := err.(*codexNotice)
	if err != nil && !live {
		writeIPCResponse(conn, IPCResponse{Error: err.Error()})
		return
	}
	LogInfo("pane", "restarted", "name", req.Target, "carried", n)
	detail, data := "Restarted "+req.Target, ""
	if n > 0 {
		data = fmt.Sprintf("carried %d held message(s)", n)
		detail += " (" + data + ")"
	}
	if live {
		detail = notice.Error()
		if notice.cleared {
			if data != "" {
				detail += "; " + data
			}
			data = detail
		}
	}
	EmitEvent(t.agentEvents, AgentEvent{
		Type:   EventAgentRestarted,
		Pane:   req.Target,
		Detail: detail,
	})
	if live && !notice.cleared {
		writeIPCResponse(conn, IPCResponse{Error: detail, Data: data, RestartFresh: notice.reason != ""})
		return
	}
	writeIPCResponse(conn, IPCResponse{OK: true, Data: data})
}

// restartOffMain stops old and swaps in a pane running cfg, carrying its held
// mail, and returns how many messages it carried. It is the one restart: it
// runs off the main goroutine, because taking sendMu and stopping a child can
// both wait, and it hops onto main only for the swap.
func (t *TUI) restartOffMain(old *Pane, oldIdx int, cfg PaneConfig) (int, error) {
	codex := plainCodex(cfg)
	if codex {
		// A message can already be waking this same parked seat.
		lock := t.resumeLockFor(old.name)
		lock.Lock()
		defer lock.Unlock()
		var current *Pane
		if !t.runOnMain(func() { current, _ = t.findLocalPane(old.name) }) || current != old {
			return 0, fmt.Errorf("restart of %s: the pane changed during restart", old.name)
		}
	}
	// The machine ceiling asks first, before the old pane is touched: a
	// refused restart leaves the running agent running (ini-49q).
	if err := t.admitAgent(old, old.Name(), "restart"); err != nil {
		return 0, err
	}
	// A send in flight ends now, and what it held is on the queue below.
	old.markClosing()
	old.sendMu.Lock()
	var carried []QueuedMessage
	if codex {
		// Leave the saved queue in place through lookup and both starts.
		// Maintenance must not see a dead seat with undeliverable mail.
		old.mu.Lock()
		carried, old.messageQueue = old.messageQueue, nil
		old.mu.Unlock()
	} else {
		carried = old.DrainQueue()
	}
	cols, rows := old.emuSize() // never waits on the pane (ini-psjt)
	// Dead panes may report zero dimensions; use sensible defaults.
	if cols < 1 {
		cols = 80
	}
	if rows < 1 {
		rows = 24
	}
	old.closeHoldingSendMu()
	old.sendMu.Unlock()
	// Create new pane off-main (may fork/exec).
	np, notice, err := t.spawnPane(cfg, rows, cols, codex, time.Time{})
	if err != nil {
		LogError("pane", "restart failed", "name", old.Name(), "err", err)
		restoreQueueAfterFailedRestart(old, carried)
		return 0, fmt.Errorf("restart failed: %w", err)
	}
	np.eventCh = t.agentEvents
	t.wireSuspendResume(np)
	np.protected = old.IsProtected()
	if !codex {
		np.safeGo = t.safeGo
	}
	// The slot may change while Codex is starting. Transfer the queue
	// only on installation. A shutdown racing a queued callback leaves
	// exactly one owner, as for a hot add.
	var commit sync.Once
	replaced := false
	install := func() {
		if codex {
			// The grid can move this pane during the startup wait.
			// Follow the object, never a new occupant of its old slot.
			oldIdx = slices.Index(t.panes, PaneView(old))
		}
		if oldIdx < 0 || oldIdx >= len(t.panes) || t.panes[oldIdx] != old {
			return
		}
		np.inheritViewport(old)
		if codex && len(carried) > 0 {
			t.held.moveRestartMail(old, np)
		}
		giveQueueToRestartedPane(np, carried)
		if codex {
			np.startJournal()
		} else {
			np.Start()
		}
		t.replacePane(oldIdx, np)
		t.applyLayout()
		replaced = true
	}
	if !t.runOnMain(func() { commit.Do(install) }) {
		commit.Do(func() {})
	}
	if !replaced {
		restoreQueueAfterFailedRestart(old, carried)
		np.Close()
		return 0, fmt.Errorf("restart of %s did not replace the pane (the pane list changed or the TUI is shutting down)", old.Name())
	}
	n := len(carried)
	if notice != nil {
		return n, notice
	}
	return n, nil
}

func (t *TUI) handleIPCAdd(conn net.Conn, req IPCRequest) {
	detail, err := t.addPaneWithDetail(req.Target)
	if err != nil {
		writeIPCResponse(conn, IPCResponse{Error: err.Error()})
		return
	}
	writeIPCResponse(conn, IPCResponse{OK: true, Data: detail})
}

func (t *TUI) handleIPCRemove(conn net.Conn, req IPCRequest) {
	if err := t.removePane(req.Target); err != nil {
		writeIPCResponse(conn, IPCResponse{Error: err.Error()})
		return
	}
	writeIPCResponse(conn, IPCResponse{OK: true})
}

// addPaneWithDetail creates a new pane for the given role name and integrates it into
// the running TUI. The workspace directory must already exist on disk.
// Returns an error if the name is empty, already exists, or has no workspace.
func (t *TUI) addPaneWithDetail(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("name is required")
	}
	if len(name) > maxAgentNameLen {
		return "", fmt.Errorf("agent name too long (max %d chars)", maxAgentNameLen)
	}
	if !agentNameRe.MatchString(name) {
		return "", fmt.Errorf("invalid agent name %q: must contain only letters, digits, hyphens, or underscores", name)
	}
	// Check name uniqueness on main (reads t.panes).
	var existsErr error
	if !t.runOnMain(func() {
		if t.findPaneByName(name) != nil {
			existsErr = fmt.Errorf("agent %q already exists", name)
		}
	}) {
		return "", fmt.Errorf("TUI shutting down")
	}
	if existsErr != nil {
		return "", existsErr
	}

	if t.paneConfigBuilder == nil {
		return "", fmt.Errorf("add not available: no config builder (was TUI started via 'initech'?)")
	}

	cfg, err := t.paneConfigBuilder(name)
	if err != nil {
		return "", fmt.Errorf("build config for %q: %w", name, err)
	}

	// Verify the workspace directory exists.
	if _, err := os.Stat(cfg.Dir); os.IsNotExist(err) {
		return "", fmt.Errorf("workspace %s/ not found. Create it first (e.g. mkdir -p %s && cp <agent>/CLAUDE.md %s/)", name, cfg.Dir, cfg.Dir)
	}

	// Inject runtime env vars the TUI manages.
	cfg.Env = append(cfg.Env, agentIdentityEnv(name, t.sockPath)...)

	// A live/focus layout can omit the new seat entirely. Give it a
	// usable terminal from its first instruction, even without a viewport.
	cols := 80
	if t.screen != nil {
		w, _ := t.screen.Size()
		if w/2 >= 10 {
			cols = w / 2
		}
	}

	if err := t.admitAgent(nil, name, "add"); err != nil {
		return "", err
	}
	// Create the pane off-main (may fork/exec).
	p, _, err := t.spawnPane(cfg, shortTileTerminalRows, cols, false, time.Time{})
	if err != nil {
		LogError("pane", "hot-add launch failed", "name", name, "err", err)
		return "", fmt.Errorf("create pane %q: %w", name, err)
	}
	p.eventCh = t.agentEvents
	t.wireSuspendResume(p)
	p.safeGo = t.safeGo

	// Append to t.panes on main; re-verify uniqueness in case of concurrent add.
	var detail string
	var finalErr error
	var commit sync.Once
	install := func() {
		if t.findPaneByName(name) != nil {
			finalErr = fmt.Errorf("agent %q already exists (added concurrently)", name)
			return
		}
		t.insertPane(p)
		detail, finalErr = p.addTileDetail()
		if finalErr != nil {
			t.removePaneAt(len(t.panes) - 1)
			t.recalcGrid()
			return
		}
		p.Start()
		t.saveLayoutIfConfigured()
	}
	if !t.runOnMain(func() { commit.Do(install) }) {
		// On shutdown a queued callback may still run. Whichever side
		// claims the pane owns it until installation or cancellation ends.
		commit.Do(func() { finalErr = fmt.Errorf("TUI shutting down") })
	}
	if finalErr != nil {
		p.Close()
		return "", finalErr
	}
	LogInfo("pane", "added", "name", name)
	EmitEvent(t.agentEvents, AgentEvent{
		Type:   EventAgentAdded,
		Pane:   name,
		Detail: "Added " + name + " to session",
	})
	return detail, nil
}

// insertPane appends a pane to the fleet and re-plans the layout.
// Main goroutine only. Split from addPane so the layout contract can be
// tested without a PTY.
func (t *TUI) insertPane(p PaneView) {
	oldLen := len(t.panes)
	t.appendPane(p)
	t.logPanesMutation("hot-add", oldLen)
	t.recalcGrid()
}

// addTileDetail verifies the short terminal before the add is published as
// successful. With no assigned tile the child keeps its initial full size.
func (p *Pane) addTileDetail() (string, error) {
	cols, rows := p.region.TerminalSize()
	if rows >= shortPaneRows {
		return "", nil
	}
	terminal := p.ptyHandle()
	if terminal == nil {
		return "", fmt.Errorf("no terminal for %s", p.name)
	}
	width, height, err := terminal.Size()
	if err != nil {
		return "", fmt.Errorf("read terminal size for %s: %w", p.name, err)
	}
	placed := p.region.W > 0 && p.region.H > 0
	if height != shortTileTerminalRows || width < 1 || (placed && width != effectiveEmuCols(cols)) {
		return "", fmt.Errorf("could not size the terminal for %s: got %dx%d", p.name, width, height)
	}
	if !placed {
		return fmt.Sprintf("no visible tile; its terminal is %d rows", height), nil
	}
	return fmt.Sprintf("a %d-row tile; its terminal is %d rows", rows, height), nil
}

// removePane kills the named pane and removes it from the running TUI.
// The workspace directory is NOT deleted. Returns an error if the name is
// empty, not found, or is the last pane (at least one must remain).
func (t *TUI) removePane(name string) error {
	if name == "" {
		return fmt.Errorf("name is required")
	}
	var removeErr error
	t.runOnMain(func() {
		idx := -1
		for i, p := range t.panes {
			if agentKey(p) == name || p.Name() == name {
				idx = i
				break
			}
		}
		if idx < 0 {
			removeErr = fmt.Errorf("agent %q not found", name)
			return
		}
		if len(t.panes) == 1 {
			removeErr = fmt.Errorf("cannot remove last agent")
			return
		}

		p := t.panes[idx]
		pk := agentKey(p)
		nextFocus := t.focusAfterRemoving(pk)
		// Mail the pane still holds goes nowhere once it is removed: report
		// it rather than drop it with the pane (ini-1898).
		if lp, ok := p.(*Pane); ok {
			lp.surfaceHeldMail(lp.takeQueued(func(QueuedMessage) bool { return true }),
				"the agent was removed", time.Now())
			lp.closeOffMain() // This closure runs on the main goroutine.
		} else {
			p.Close()
		}

		// Remove from slice without leaving gaps.
		oldLen := len(t.panes)
		t.removePaneAt(idx)
		t.logPanesMutation("remove-pane", oldLen)
		// Keep the agents-modal selection state valid against the shrunk pane
		// set so a stale filtered/selected index can't crash the TUI
		// (ini-w7ym / ini-t3ov).
		t.agentsReconcile()
		// Drop the top modal's cached rows so it stops drawing the removed
		// agent (ini-6gjg).
		t.topReconcile()

		// Clean up global state for the departing pane. Hidden is fleet-wide
		// (ini-9ka.10), so a removed agent must be unhidden for every window,
		// not just this one's projection -- otherwise its key lingers in the
		// store and a re-added agent of the same name comes back hidden.
		if err := t.setHidden(pk, false); err != nil {
			LogWarn("fleet", "could not clear hidden state for removed pane", "pane", pk, "err", err)
		}
		// If this was the focused pane (the focused, zoomed or left pane),
		// focus moves to the next pane; the mode stays (ini-2p91).
		if t.layoutState.Focused == pk {
			t.layoutState.Focused = nextFocus
		}

		t.recalcGrid()
		t.saveLayoutIfConfigured()
	})
	if removeErr == nil && t.strips != nil {
		// Removing the agent removes its list (D3).
		if err := t.strips.set(name, nil); err != nil {
			LogWarn("strip", "removed agent's strip could not be dropped from the file", "agent", name, "err", err)
		}
	}
	if removeErr != nil {
		return removeErr
	}
	LogInfo("pane", "removed", "name", name)
	EmitEvent(t.agentEvents, AgentEvent{
		Type:   EventAgentRemoved,
		Pane:   name,
		Detail: "Removed " + name + " from session",
	})
	return nil
}

// focusAfterRemoving names the pane focus moves to when key is removed: the
// next visible pane after it in display order, wrapping to the first. Empty
// when key is the only visible pane; applyLayout then snaps to the first.
// Main goroutine only; call before key leaves t.panes.
func (t *TUI) focusAfterRemoving(key string) string {
	var visible []string
	at := -1
	for _, p := range t.visiblePanesForWindow() {
		k := agentKey(p)
		if k == key {
			at = len(visible)
		}
		if k == key || !t.layoutState.Hidden[k] {
			visible = append(visible, k)
		}
	}
	if at < 0 || len(visible) < 2 {
		return ""
	}
	return visible[(at+1)%len(visible)]
}

// handleIPCInterrupt sends a raw control byte (Escape or Ctrl+C) to
// the target agent's PTY. Unlike send, this bypasses bracketed paste
// so the byte is interpreted as a control signal, not as text input.
func (t *TUI) handleIPCInterrupt(conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required"})
		return
	}

	// Cross-machine routing.
	if req.Host != "" {
		localPeerName := ""
		if t.project != nil {
			localPeerName = t.project.PeerName
		}
		if req.Host != localPeerName {
			t.forwardInterruptToRemote(conn, req)
			return
		}
	}

	b := byte(0x1B) // Escape
	if req.Text == "hard" {
		b = byte(0x03) // Ctrl+C
	}

	var pane *Pane
	if !t.runOnMain(func() {
		pv := t.findPaneByName(req.Target)
		if pv == nil {
			return
		}
		if lp, ok := pv.(*Pane); ok {
			pane = lp
		}
	}) {
		writeIPCResponse(conn, IPCResponse{Error: "TUI shutting down"})
		return
	}
	if pane == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("agent %q not found", req.Target)})
		return
	}

	// Suspension named FIRST (ini-g7fl): the pre-fix shape reported OK for an
	// interrupt against a nonexistent process (closed-but-not-nil ptmx passed
	// the guard and the write vanished). With suspension distinct from death,
	// the sender learns the actual state and the actual remedy.
	if pane.IsSuspended() {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf(
			"agent %q is suspended; nothing to interrupt (it resumes on message: initech send %s ...)",
			req.Target, req.Target)})
		return
	}
	pane.cutWakeProof()
	pane.sendMu.Lock()
	if pane.ptmx == nil {
		pane.sendMu.Unlock()
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("agent %s is not running", req.Target)})
		return
	}
	wrote, _ := pane.writeInputWait([]byte{b})
	pane.sendMu.Unlock()
	if wrote != childWritten {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("agent %s is not reading its input", req.Target)})
		return
	}

	writeIPCResponse(conn, IPCResponse{OK: true})
}

// handleIPCEmitEvent injects a typed event into the TUI event system.
// Used by CLI commands (assign, deliver) to create toast + log entries.
// Encoding: Target=agent, Host=bead ID, Text="type|detail" (pipe-separated).
func (t *TUI) handleIPCEmitEvent(conn net.Conn, req IPCRequest) {
	var evTypeStr, detail string
	if idx := indexOf(req.Text, '|'); idx >= 0 {
		evTypeStr = req.Text[:idx]
		detail = req.Text[idx+1:]
	} else {
		evTypeStr = req.Text
	}

	evType := parseEventType(evTypeStr)
	t.runOnMain(func() {
		t.handleAgentEvent(AgentEvent{
			Type:   evType,
			Pane:   req.Target,
			BeadID: req.Host,
			Detail: detail,
			Time:   time.Now(),
		})
	})
	writeIPCResponse(conn, IPCResponse{OK: true})
}

func indexOf(s string, ch byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == ch {
			return i
		}
	}
	return -1
}

// parseEventType converts a string event type to EventType.
func parseEventType(s string) EventType {
	switch s {
	case "bead_assigned":
		return EventBeadAssigned
	case "bead_delivered":
		return EventBeadDelivered
	default:
		return EventType(-1)
	}
}
