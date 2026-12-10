// reconnect.go manages persistent connections to remote daemon peers with
// automatic reconnection on failure. Each remote peer gets a background
// goroutine that handles the connect/reconnect lifecycle.
package tui

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/nmelo/initech/internal/config"
)

// Reconnect backoff parameters.
const (
	reconnectInitial = 1 * time.Second
	reconnectMax     = 30 * time.Second
)

// backoff returns the next retry delay using exponential backoff with a cap.
// Progression: 1s, 2s, 4s, 8s, 16s, 30s, 30s, 30s...
func backoff(attempt int) time.Duration {
	if attempt >= 30 {
		return reconnectMax // Prevent overflow on large attempt values.
	}
	d := reconnectInitial << uint(attempt)
	if d > reconnectMax {
		return reconnectMax
	}
	return d
}

// peerManager manages the connection lifecycle for all remote peers.
// It owns a goroutine per peer that handles connect/reconnect.
type peerManager struct {
	onAuthority func(string, *AuthorityIdentity)
	// onWindowToken reports, after each attempt to reach window 1, whether
	// it failed for want of the session token file (ini-cxia): the empty
	// viewer then says to start window 1 instead of only "reconnecting".
	onWindowToken func(missing bool)
	project       *config.Project
	// onPanesChanged is called (on any goroutine) when remote panes are
	// added or go offline. The callback receives the peer name and the
	// new set of PaneViews for that peer (nil = all offline).
	// onPanesChanged reports a peer's panes AND whether the peer is currently
	// connected. The flag is explicit because the two facts are independent:
	// a peer can be connected with ZERO agents assigned to this window, which
	// is a perfectly healthy connection that len(panes)==0 cannot distinguish
	// from an offline peer (ini-1ch).
	onPanesChanged func(peerName string, panes []PaneView, connected bool)
	// onPaneAdded is called when a daemon announces a new agent stream
	// mid-session via stream_added (after a configure_agent push). The
	// TUI appends the pane to its existing list for that peer.
	onPaneAdded func(peerName string, pane PaneView)

	// onPaneRemoved is called when a daemon announces an agent's removal
	// (reload --prune), so the TUI drops the pane live.
	onPaneRemoved func(peerName, agentName string)

	activeMu sync.Mutex
	active   map[string]int // Label -> count of live peer goroutines (shutdown diagnostics).
	// onSessionNotice is called when window 1 broadcasts a session-level
	// notice (ini-9ka.8). Session notices describe the session's shape
	// changing -- a window folding back or reattaching -- rather than one
	// agent's activity, so every attached window renders them.
	onSessionNotice func(text string)

	// disconnectPoll is waitForDisconnect's pane-liveness poll. Zero means the
	// production 2s. A FIELD, not a package variable, so a test can shorten it
	// without mutating state a leftover reconnect goroutine reads (ini-u1q7).
	disconnectPoll time.Duration

	// onAgentEvent is called with a serve daemon's delivery report for one of
	// its agents (ini-ei8l), on this peer's event goroutine.
	onAgentEvent func(peerName string, ev ControlResp)

	// onPaneOwnership delivers window 1's ownership decision (ini-x5ob). It is
	// how a secondary learns which panes it renders; it derives nothing
	// itself.
	onPaneOwnership func(owner map[string]string)
	// onAgentOrder delivers window 1's agent order (ini-vlq4); lastOrder is
	// each peer's latest, kept so a callback set after the order arrived
	// still gets it. Both under cbMu.
	onAgentOrder func(peerName string, names []string)
	lastOrder    map[string][]string
	// onEvicted is called AT MOST ONCE, when this client concludes another
	// process has taken over its window identity -- either by the server's
	// explicit verdict or by inference from consecutive immediate evictions
	// (ini-jhm6). The manager's loop for that peer has already exited
	// permanently when this fires: eviction is terminal, not a disconnect.
	//
	// Guarded by cbMu: newPeerManager starts the manager goroutines before
	// SetOnEvicted runs, so an unsynchronized set-then-read is a data race
	// (caught by -race on the war tests, and production wires it in the same
	// order). The other Set* callbacks are registered before any connection
	// can complete, which bounds them in practice, but this one is read on
	// the teardown path that a fast eviction reaches immediately.
	cbMu      sync.Mutex
	onEvicted func(peerName, reason string)
	// onAgentStatus is called when window 1 broadcasts an agent's observed
	// state (ini-9ka.11). primary is AgentStatus.Bead, used only when beads is
	// empty because the peer predates the plural field.
	onAgentStatus func(name string, beads []string, primary, noBead, desc string, ws WaitingState, suspended bool)
	// onAgentBackground is called with the same agent_status message's
	// background work (nil when none), ini-pi8p.
	onAgentBackground func(name string, bg *AgentBackground)
	// onForwardSend is called when a daemon pushes a forward_send command
	// through the control stream. The TUI delivers the message to the
	// local pane named by target. Returns the send's verdict (ini-69fy), or
	// an error if the pane doesn't exist or refuses.
	onForwardSend func(target, text string, enter bool, o sendOrigin) (SendVerdict, error)
	quit          chan struct{}
	wg            sync.WaitGroup

	// runs holds one entry per remote being managed, so a remote can be
	// stopped alone when it leaves initech.yaml (ini-7op8). runsMu also
	// serializes reconcile, so two reloads never interleave their removes
	// and adds.
	runsMu sync.Mutex
	runs   map[string]*peerRun
	closed bool // Set by wait: nothing starts after shutdown begins waiting.
}

// peerRun is one remote's manager goroutine: the remote it was started with
// (its token resolved), a stop of its own, and done, closed once the
// goroutine has returned and every callback it made has finished.
type peerRun struct {
	remote config.Remote
	stop   chan struct{}
	done   chan struct{}
}

// answerForwardSend is the answer to a forward_send request from a daemon:
// the message is delivered to the local pane it names, and the send's
// verdict rides the answer (ini-69fy). The deferral text is this TUI's own,
// so a deferred answer carries the outcome with a plain deferral line.
func (pm *peerManager) answerForwardSend(peerName string, req ControlResp) ControlResp {
	if (req.Action != "forward_send" && req.Action != "forward_send_after" && req.Action != "forward_withdraw") || pm.onForwardSend == nil {
		return ControlResp{Error: "unknown action"}
	}
	LogInfo("remote", "forward_send request", "peer", peerName, "target", req.Target)
	v, err := pm.onForwardSend(req.Target, req.Text, req.Enter, sendOrigin{From: req.From, Urgent: req.Urgent, After: req.Action == "forward_send_after", Withdraw: req.Action == "forward_withdraw"})
	if err != nil {
		return ControlResp{Error: err.Error()}
	}
	return verdictControlResp(v, "deferred to "+req.Target+" — modal open")
}

// newPeerManager creates a manager and starts a goroutine per remote peer.
// All connections (initial and reconnect) happen in the background so the
// TUI renders immediately without blocking on network I/O.
func newPeerManager(project *config.Project, onChange func(string, []PaneView, bool), onFwd func(string, string, bool, sendOrigin) (SendVerdict, error), quit chan struct{}, onAuthority ...func(string, *AuthorityIdentity)) *peerManager {
	pm := &peerManager{
		project:        project,
		onPanesChanged: onChange,
		onForwardSend:  onFwd,
		quit:           quit,
	}
	if len(onAuthority) > 0 {
		pm.onAuthority = onAuthority[0]
	}
	pm.runsMu.Lock()
	for peerName, remote := range project.Remotes {
		pm.startPeerLocked(peerName, effectiveRemote(remote, project), project)
	}
	pm.runsMu.Unlock()
	return pm
}

// effectiveRemote is remote with the token it connects with filled in: its
// own, or the project's. Two entries that connect the same way compare equal.
func effectiveRemote(remote config.Remote, project *config.Project) config.Remote {
	if remote.Token == "" && project != nil {
		remote.Token = project.Token
	}
	return remote
}

// startPeerLocked starts the manager goroutine for one remote, connecting
// and pushing roles with project (the config as read when it was started).
// The caller holds runsMu.
func (pm *peerManager) startPeerLocked(name string, remote config.Remote, project *config.Project) {
	if pm.closed {
		return
	}
	if pm.runs == nil {
		pm.runs = map[string]*peerRun{}
	}
	run := &peerRun{remote: remote, stop: make(chan struct{}), done: make(chan struct{})}
	pm.runs[name] = run
	pm.wg.Add(1)
	go func() {
		defer close(run.done)
		pm.managePeerWith(name, remote, project, run.stop)
	}()
}

// stopPeerLocked stops one remote's goroutine and waits until it has
// returned: its connection closed and its last callback finished, so nothing
// it does can land after the caller moves on. The caller holds runsMu.
func (pm *peerManager) stopPeerLocked(name string) {
	run, ok := pm.runs[name]
	if !ok {
		return
	}
	delete(pm.runs, name)
	close(run.stop)
	select {
	case <-run.done:
	case <-pm.quit:
	}
}

// remotesChange is what a reload does to the running remotes: the names it
// stops, the names it stops and starts again under a new addr or token, and
// the names it starts. Each is sorted.
type remotesChange struct {
	Removed, Changed, Added []string
}

// Empty reports whether the change does nothing.
func (c remotesChange) Empty() bool {
	return len(c.Removed)+len(c.Changed)+len(c.Added) == 0
}

// diffRemotes compares the running remotes with the wanted ones. Only the
// address and the token count as a change; roles and root take effect at the
// next start.
func diffRemotes(running, wanted map[string]config.Remote) remotesChange {
	var c remotesChange
	for name, old := range running {
		w, ok := wanted[name]
		switch {
		case !ok:
			c.Removed = append(c.Removed, name)
		case w.Addr != old.Addr || w.Token != old.Token:
			c.Changed = append(c.Changed, name)
		}
	}
	for name := range wanted {
		if _, ok := running[name]; !ok {
			c.Added = append(c.Added, name)
		}
	}
	sort.Strings(c.Removed)
	sort.Strings(c.Changed)
	sort.Strings(c.Added)
	return c
}

// reconcile makes the running remotes those of project: a removed remote is
// stopped, a changed one stopped and then started again under the same name,
// a new one started. onRemoved runs for every remote stopped, after its
// goroutine has returned and before any start, so its panes leave before a
// changed remote's return. It blocks while a remote stops, so it never runs
// on the main goroutine.
func (pm *peerManager) reconcile(project *config.Project, onRemoved func(name string, changed bool)) remotesChange {
	wanted := make(map[string]config.Remote, len(project.Remotes))
	for name, r := range project.Remotes {
		wanted[name] = effectiveRemote(r, project)
	}
	pm.runsMu.Lock()
	defer pm.runsMu.Unlock()
	running := make(map[string]config.Remote, len(pm.runs))
	for name, run := range pm.runs {
		running[name] = run.remote
	}
	c := diffRemotes(running, wanted)
	for _, name := range c.Removed {
		pm.stopPeerLocked(name)
		if onRemoved != nil {
			onRemoved(name, false)
		}
	}
	for _, name := range c.Changed {
		pm.stopPeerLocked(name)
		if onRemoved != nil {
			onRemoved(name, true)
		}
	}
	select {
	case <-pm.quit:
		return c
	default:
	}
	for _, name := range append(append([]string(nil), c.Changed...), c.Added...) {
		pm.startPeerLocked(name, wanted[name], project)
	}
	return c
}

// stopped reports whether ch is closed.
func stopped(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// SetOnPaneAdded registers the callback fired when a daemon announces a
// stream-on-create (configure_agent → stream_added) mid-session.
func (pm *peerManager) SetOnPaneAdded(fn func(peerName string, pane PaneView)) {
	pm.onPaneAdded = fn
}

// SetOnPaneRemoved registers the removal twin of SetOnPaneAdded.
func (pm *peerManager) SetOnPaneRemoved(fn func(peerName, agentName string)) {
	pm.onPaneRemoved = fn
}

// wait blocks until all peer goroutines have exited.
// quickEvictionWindow and quickEvictionLimit calibrate the lost-verdict
// inference (ini-jhm6 edge 1). The measured war cycled about once per second,
// so a genuine takeover loss dies well inside 5s of connecting; a session that
// lives longer was real and resets the count. Two in a row rather than one,
// because a single quick death has innocent causes (window 1 restarting the
// instant after accepting); two consecutive is the war's signature.
const (
	quickEvictionWindow = 5 * time.Second
	quickEvictionLimit  = 2
)

// sweepEvictionVerdict drains the control mux after a session ends, looking
// for an identity_taken_over that arrived too late for consumeEvents. The
// mux's reader keeps delivering already-received frames after the close;
// Done() marks the reader finished, after which one final non-blocking sweep
// catches anything still buffered.
func (pm *peerManager) sweepEvictionVerdict(pc *peerConn, budget time.Duration) {
	if pc == nil || pc.mux == nil || pc.evicted.Load() {
		return
	}
	deadline := time.After(budget)
	for {
		select {
		case ev := <-pc.mux.Events():
			if ev.Action == identityTakenOverAction {
				pc.evicted.Store(true)
				return
			}
		case <-pc.mux.Done():
			for {
				select {
				case ev := <-pc.mux.Events():
					if ev.Action == identityTakenOverAction {
						pc.evicted.Store(true)
						return
					}
				default:
					return
				}
			}
		case <-deadline:
			return
		}
	}
}

// concludeEvicted reports the terminal eviction upward exactly once.
func (pm *peerManager) concludeEvicted(peerName, reason string) {
	LogWarn("remote", "eviction is terminal; not reconnecting", "peer", peerName, "reason", reason)
	pm.cbMu.Lock()
	fn := pm.onEvicted
	pm.cbMu.Unlock()
	if fn != nil {
		fn(peerName, reason)
	}
}

func (pm *peerManager) wait() {
	pm.runsMu.Lock()
	pm.closed = true
	pm.runsMu.Unlock()
	pm.wg.Wait()
}

// activeLabels returns the labels of peer goroutines still running — logged
// when the shutdown wait times out, so a slow quit names its hostages instead
// of being re-diagnosed by guesswork (the 9gvn observability rule, applied to
// our own teardown).
func (pm *peerManager) activeLabels() []string {
	pm.activeMu.Lock()
	defer pm.activeMu.Unlock()
	var out []string
	for l, n := range pm.active {
		out = append(out, fmt.Sprintf("%s x%d", l, n))
	}
	sort.Strings(out)
	return out
}

func (pm *peerManager) trackActive(label string) func() {
	pm.activeMu.Lock()
	if pm.active == nil {
		pm.active = map[string]int{}
	}
	pm.active[label]++
	pm.activeMu.Unlock()
	return func() {
		pm.activeMu.Lock()
		pm.active[label]--
		if pm.active[label] <= 0 {
			delete(pm.active, label)
		}
		pm.activeMu.Unlock()
	}
}

// managePeer runs the connect/reconnect loop for a single remote peer.
// It exits when pm.quit is closed, or when stop is: the remote left
// initech.yaml. A stopped peer reports nothing more; the caller drops its
// panes.
func (pm *peerManager) managePeer(peerName string, remote config.Remote, stop <-chan struct{}) {
	pm.managePeerWith(peerName, remote, pm.project, stop)
}

// managePeerWith is managePeer connecting with project rather than the
// manager's start-time one.
func (pm *peerManager) managePeerWith(peerName string, remote config.Remote, project *config.Project, stop <-chan struct{}) {
	defer pm.wg.Done()
	defer pm.trackActive("managePeer:" + peerName)()

	attempt := 0
	// Consecutive immediate evictions infer a lost takeover verdict
	// (ini-jhm6): a session that is accepted and then dies within
	// quickEvictionWindow looks like losing a war; one that survives longer
	// was a real session and resets the count. DIAL FAILURES NEVER COUNT --
	// window 1 being down is connection-refused, and inferring takeover from
	// it would turn every window-1 restart into a false eviction.
	quickDeaths := 0

	for {
		// Try to connect.
		pc, err := connectPeerStop(peerName, remote, project, stop)
		if stopped(stop) {
			if pc != nil {
				pc.Close()
			}
			return
		}
		pm.noteWindowToken(peerName, err)
		if err != nil {
			LogWarn("remote", "connection failed", "peer", peerName, "attempt", attempt, "err", err)
			pm.onPanesChanged(peerName, nil, false)

			delay := backoff(attempt)
			attempt++
			select {
			case <-time.After(delay):
				continue
			case <-pm.quit:
				return
			case <-stop:
				return
			}
		}

		// Connected successfully.
		attempt = 0
		connectedAt := time.Now()
		LogInfo("remote", "connected", "peer", peerName, "agents", len(pc.panes))
		// OWNERSHIP BEFORE PANES (ini-x5ob). A window renders only what it has
		// been served, so applying the handshake's ownership map first is what
		// lets it plan its agents on the very first frame. Handing over the
		// panes first would leave a frame with panes and no ownership -- zero
		// planned panes, which is the state that armed the ini-w6z replay
		// crash and the guarantee ini-6m4 bought.
		if pm.onPaneOwnership != nil && pc.helloOwner != nil {
			LogInfo("remote", "pane ownership at handshake", "peer", peerName, "agents", len(pc.helloOwner))
			pm.onPaneOwnership(pc.helloOwner)
		}
		if pm.onAuthority != nil {
			pm.onAuthority(peerName, pc.authority)
		}
		pm.onPanesChanged(peerName, pc.panes, true)

		// Start heartbeat: ping every 30s. On failure, close the session
		// to unblock all stream.Read calls (yamux ignores SetReadDeadline).
		heartbeatDone := make(chan struct{})
		go pm.heartbeat(peerName, pc, heartbeatDone)

		// Register request handler for forward_send with delivery confirmation.
		// When the daemon sends a forward_send WITH an ID, the mux dispatches
		// it here. We deliver to the local pane and respond with OK or error.
		pc.mux.SetRequestHandler(func(req ControlResp) ControlResp {
			return pm.answerForwardSend(peerName, req)
		})

		// Consume unsolicited events from the control stream (backward compat
		// for id-less events from older daemons).
		go pm.consumeEvents(peerName, pc, heartbeatDone)

		// Monitor connection health: wait for all RemotePanes to go dead,
		// which signals the yamux session died (either naturally or via
		// heartbeat closing the session).
		pm.waitForDisconnectOr(peerName, pc, stop)
		close(heartbeatDone)

		// Close the yamux session and control mux to release goroutines,
		// file descriptors, and the TCP connection.
		pc.Close()

		// Removed from initech.yaml: the caller drops the panes and says
		// so; this is not a disconnect, and nothing is redialled.
		if stopped(stop) {
			LogInfo("remote", "stopped: removed from initech.yaml", "peer", peerName)
			return
		}

		LogWarn("remote", "disconnected", "peer", peerName)
		pm.onPanesChanged(peerName, nil, false)

		// OUR OWN QUIT is not an eviction investigation. The verdict sweep
		// below is a mandatory 1-second wait built for real disconnects; on
		// shutdown it was a third of the measured 3s quit tax, spent reading
		// tea leaves about a session WE closed on purpose (ini-ap3i).
		select {
		case <-pm.quit:
			return
		default:
		}

		// Sweep for a verdict that raced the teardown (ini-jhm6): the verdict
		// is written just before the server closes the session, so it can sit
		// parsed-but-undelivered in the mux's event buffer at the moment
		// consumeEvents exits on heartbeatDone -- the flag never sets and the
		// eviction reads as transient. MEASURED by the war test: the verdict
		// path redialed once before this sweep existed. Bounded, not polite:
		// the reader has already seen the bytes or never will.
		func() {
			defer pm.trackActive("sweepEvictionVerdict:" + peerName)()
			pm.sweepEvictionVerdict(pc, time.Second)
		}()

		// EVICTION IS TERMINAL (ini-jhm6). Two exits, one conclusion:
		// the server's explicit verdict, or -- because the verdict is a
		// best-effort write racing a close -- the inference that being
		// accepted and then dropped almost immediately, twice in a row, means
		// losing a takeover war. Either way this loop ENDS: retrying is what
		// turned one stale process into an all-afternoon 1-second flap.
		if pc.evicted.Load() {
			pm.concludeEvicted(peerName, "another "+peerName+" client took over this identity")
			return
		}
		if time.Since(connectedAt) < quickEvictionWindow {
			quickDeaths++
			if quickDeaths >= quickEvictionLimit {
				pm.concludeEvicted(peerName, fmt.Sprintf(
					"connection accepted and dropped within %s, %d times in a row -- concluding another client took over (eviction verdict lost in flight)",
					quickEvictionWindow, quickDeaths))
				return
			}
		} else {
			quickDeaths = 0
		}

		// Brief pause before reconnecting.
		select {
		case <-time.After(reconnectInitial):
		case <-pm.quit:
			return
		case <-stop:
			return
		}
	}
}

// heartbeat sends a ping control command every 30s and expects a pong
// within 5s. If the ping fails or times out, it closes the yamux session
// to force all stream.Read calls to return, triggering disconnect detection.
// This is the reliable liveness check: it tests actual end-to-end reachability,
// not TCP/yamux internals that may buffer writes to a dead peer.
func (pm *peerManager) heartbeat(peerName string, pc *peerConn, done chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			resp, err := pc.mux.Request(ControlCmd{Action: "ping"})
			if err != nil || !resp.OK {
				LogWarn("remote", "heartbeat failed, closing session", "peer", peerName)
				pc.session.Close()
				return
			}
		case <-done:
			return
		case <-pm.quit:
			return
		}
	}
}

// consumeEvents drains unsolicited events from the ControlMux and handles:
//   - forward_send: delivers a message to a local pane
//   - stream_added: accepts a new yamux stream and creates a RemotePane via
//     onPaneAdded (stream-on-create from configure_agent push)
//
// Exits when mux.Done, the local done chan, or pm.quit fires.
func (pm *peerManager) consumeEvents(peerName string, pc *peerConn, done chan struct{}) {
	pc.binder = newStreamBinder(peerName, func(name string, stream net.Conn) {
		pm.attachPushedStream(peerName, pc, name, stream)
	})
	// Streams are paired on THIS goroutine, like announcements and removals,
	// so a pane can never be created after the removal that followed it.
	accepted := make(chan *yamux.Stream)
	stop := make(chan struct{})
	defer close(stop)
	defer pc.binder.close()
	if pc.session != nil {
		go acceptPushedStreams(pc.session, accepted, stop)
	}
	for {
		select {
		case s := <-accepted:
			pc.binder.offerStream(s.StreamID(), s)
		case <-pc.mux.Announcements():
			pm.takeAnnouncements(peerName, pc)
		case ev := <-pc.mux.Events():
			// Announcements first: an agent_removed queued after a
			// stream_added for the same agent must find it already handled.
			pm.takeAnnouncements(peerName, pc)
			switch ev.Action {
			case "forward_send":
				if pm.onForwardSend != nil {
					LogInfo("remote", "forward_send event (id-less)", "peer", peerName, "target", ev.Target)
					pm.onForwardSend(ev.Target, ev.Text, ev.Enter, sendOrigin{From: ev.From, Urgent: ev.Urgent}) //nolint:errcheck // id-less events have no caller to report to
				}
			case agentStatusAction:
				if pm.onAgentStatus != nil {
					pm.onAgentStatus(ev.Name, ev.Beads, ev.Bead, ev.NoBead, ev.Text, ev.WaitingState, ev.Suspended)
				}
				if pm.onAgentBackground != nil {
					pm.onAgentBackground(ev.Name, ev.BackgroundWork)
				}
			case identityTakenOverAction:
				LogWarn("remote", "identity taken over", "peer", peerName, "reason", ev.Text)
				pc.evicted.Store(true)
				// Close now so waitForDisconnect returns promptly; managePeer
				// reads the flag and terminates instead of redialing.
				pc.Close()
			case paneOwnershipAction:
				if pm.onPaneOwnership != nil {
					LogInfo("remote", "pane ownership from window 1", "peer", peerName, "agents", len(ev.Owner))
					pm.onPaneOwnership(ev.Owner)
				}
			case sessionNoticeAction:
				if pm.onSessionNotice != nil {
					LogInfo("remote", "session notice from window 1", "peer", peerName, "text", ev.Text)
					pm.onSessionNotice(ev.Text)
				}
			case agentEventAction:
				if pm.onAgentEvent != nil {
					pm.onAgentEvent(peerName, ev)
				}
			case streamAddedAction:
				pm.handleStreamAdded(peerName, pc, ev)
			case "agent_removed":
				pm.handleAgentRemoved(peerName, pc, ev)
			}
		case <-pc.mux.Done():
			return
		case <-done:
			return
		case <-pm.quit:
			return
		}
	}
}

// takeAnnouncements hands every queued stream_added to handleStreamAdded,
// in arrival order.
func (pm *peerManager) takeAnnouncements(peerName string, pc *peerConn) {
	for _, ev := range pc.mux.TakeAnnouncements() {
		if ev.Action == stripAction {
			pc.applyStrip(ev.Name, ev.Items)
			continue
		}
		if ev.Action == agentOrderAction {
			pm.deliverAgentOrder(peerName, ev.Names)
			continue
		}
		pm.handleStreamAdded(peerName, pc, ev)
	}
}

// handleStreamAdded hands a stream_added to the binder, which pairs it with
// the stream of the same id (ini-c5jv); the pane is created when both are in.
func (pm *peerManager) handleStreamAdded(peerName string, pc *peerConn, ev ControlResp) {
	if pm.onPaneAdded == nil {
		LogWarn("remote", "stream_added but no onPaneAdded callback", "peer", peerName)
		return
	}
	pc.binder.announce(ev.StreamID, ev.Name)
}

// acceptPushedStreams hands every stream window 1 opens after the
// handshake to consumeEvents, until the session ends or stop closes.
func acceptPushedStreams(session *yamux.Session, accepted chan<- *yamux.Stream, stop <-chan struct{}) {
	for {
		s, err := session.AcceptStream()
		if err != nil {
			return
		}
		select {
		case accepted <- s:
		case <-stop:
			s.Close()
			return
		}
	}
}

// attachPushedStream creates the RemotePane for a paired stream and calls
// onPaneAdded so the TUI inserts it into the live grid.
func (pm *peerManager) attachPushedStream(peerName string, pc *peerConn, name string, stream net.Conn) {
	if pc.hidden != nil && pc.hidden(name) {
		discardStream(stream)
		return
	}
	rp := NewRemotePane(name, peerName, stream, pc.mux, 80, 24)
	rp.SetStrip(pc.stripFor(name))
	rp.Start()
	pc.panesMu.Lock()
	pc.panes = append(pc.panes, rp)
	pc.panesMu.Unlock()
	LogInfo("remote", "stream-on-create attached", "peer", peerName, "agent", name)
	pm.onPaneAdded(peerName, rp)
}

// handleAgentRemoved drops the named RemotePane after the daemon pruned it —
// the removal twin of handleStreamAdded. The pane closes and the TUI callback
// removes it from the live grid; no reconnect required.
func (pm *peerManager) handleAgentRemoved(peerName string, pc *peerConn, ev ControlResp) {
	if ev.Name == "" {
		LogWarn("remote", "agent_removed missing name", "peer", peerName)
		return
	}
	if pc.binder != nil {
		pc.binder.forget(ev.Name)
	}
	pc.panesMu.Lock()
	var removed PaneView
	for i, rp := range pc.panes {
		if rp.Name() == ev.Name {
			removed = rp
			pc.panes = append(pc.panes[:i], pc.panes[i+1:]...)
			break
		}
	}
	pc.panesMu.Unlock()
	if c, ok := removed.(interface{ Close() }); ok && removed != nil {
		c.Close()
	}
	LogInfo("remote", "agent removed by daemon", "peer", peerName, "agent", ev.Name)
	if pm.onPaneRemoved != nil {
		pm.onPaneRemoved(peerName, ev.Name)
	}
}

// waitForDisconnect blocks until all panes from a peer are dead (yamux
// session closed) or pm.quit fires.
func (pm *peerManager) waitForDisconnect(peerName string, pc *peerConn) {
	pm.waitForDisconnectOr(peerName, pc, nil)
}

// waitForDisconnectOr is waitForDisconnect that also returns when stop
// closes (a nil stop never does).
func (pm *peerManager) waitForDisconnectOr(peerName string, pc *peerConn, stop <-chan struct{}) {
	defer pm.trackActive("waitForDisconnect:" + peerName)()
	poll := pm.disconnectPoll
	if poll <= 0 {
		poll = 2 * time.Second
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	// The yamux session is the authority on whether the CONNECTION is alive.
	// Pane liveness is a proxy for it, and a proxy that lies when the set is
	// empty (ini-1ch): "every pane is dead" is VACUOUSLY TRUE with no panes, so
	// a window that has been assigned no agents tore down a perfectly healthy
	// session on the first tick, reconnected, and tore it down again -- against
	// a window 1 that was alive the whole time, which is exactly what the
	// operator saw. Watching the session directly is both correct for the empty
	// case and a better signal than the proxy in every other case.
	var closed <-chan struct{}
	if pc != nil && pc.session != nil {
		closed = pc.session.CloseChan()
	}

	for {
		select {
		case <-closed:
			return
		case <-stop:
			return
		case <-pm.quit:
			// The doc above always promised this exit; the select never had it
			// (ini-ap3i). Without it, quit drained every goroutine except this
			// one, pm.wait() could never succeed, and EVERY quit burned the
			// full 3s forced-exit timeout — 24 of 24 in one evening's log.
			return
		case <-ticker.C:
			pc.panesMu.Lock()
			panes := append([]PaneView(nil), pc.panes...)
			pc.panesMu.Unlock()
			// No panes is not evidence of anything. Only a non-empty set whose
			// members have ALL died says the peer is gone.
			if len(panes) == 0 {
				continue
			}
			allDead := true
			for _, p := range panes {
				if p.IsAlive() {
					allDead = false
					break
				}
			}
			if allDead {
				return
			}
		case <-pm.quit:
			return
		}
	}
}

// SetOnSessionNotice registers the callback fired when window 1 broadcasts a
// session-level notice, so the attached window can surface it locally
// (ini-9ka.8).
// SetOnEvicted registers the terminal-eviction callback (ini-jhm6).
func (pm *peerManager) SetOnEvicted(fn func(peerName, reason string)) {
	pm.cbMu.Lock()
	pm.onEvicted = fn
	pm.cbMu.Unlock()
}

func (pm *peerManager) SetOnSessionNotice(fn func(text string)) {
	pm.onSessionNotice = fn
}

// SetOnAgentEvent registers the delivery-report callback (ini-ei8l).
func (pm *peerManager) SetOnAgentEvent(fn func(peerName string, ev ControlResp)) {
	pm.onAgentEvent = fn
}

// SetOnAgentOrder registers the callback fired when window 1 sends its agent
// order (ini-vlq4). An order that arrived before the callback was set (the
// manager connects as soon as it is made) is delivered now, so the order sent
// at connect is never lost to the wiring order.
func (pm *peerManager) SetOnAgentOrder(fn func(peerName string, names []string)) {
	pm.cbMu.Lock()
	pm.onAgentOrder = fn
	pending := make(map[string][]string, len(pm.lastOrder))
	for peer, names := range pm.lastOrder {
		pending[peer] = names
	}
	pm.cbMu.Unlock()
	if fn == nil {
		return
	}
	for peer, names := range pending {
		fn(peer, names)
	}
}

// deliverAgentOrder keeps a peer's latest order and hands it to the callback
// when one is set.
func (pm *peerManager) deliverAgentOrder(peerName string, names []string) {
	pm.cbMu.Lock()
	if pm.lastOrder == nil {
		pm.lastOrder = make(map[string][]string)
	}
	pm.lastOrder[peerName] = names
	fn := pm.onAgentOrder
	pm.cbMu.Unlock()
	if fn != nil {
		fn(peerName, names)
	}
}

// SetOnPaneOwnership registers the callback fired when window 1 serves its
// ownership decision (ini-x5ob).
func (pm *peerManager) SetOnPaneOwnership(fn func(owner map[string]string)) {
	pm.onPaneOwnership = fn
}

// SetOnAgentStatus registers the callback fired when window 1 broadcasts an
// agent's bead/description state (ini-9ka.11) and its needs-input state
// (ini-35ak).
func (pm *peerManager) SetOnAgentStatus(fn func(name string, beads []string, primary, noBead, desc string, ws WaitingState, suspended bool)) {
	pm.onAgentStatus = fn
}

// SetOnAgentBackground registers the handler for an agent_status message's
// background work (ini-pi8p).
func (pm *peerManager) SetOnAgentBackground(fn func(name string, bg *AgentBackground)) {
	pm.onAgentBackground = fn
}

// SetOnWindowToken registers the callback told, after each attempt to reach
// window 1, whether it failed for want of the session token file.
func (pm *peerManager) SetOnWindowToken(fn func(missing bool)) { pm.onWindowToken = fn }

// noteWindowToken reports one connect attempt's outcome to onWindowToken.
// Only the window-1 peer has a token file; other peers are not reported.
func (pm *peerManager) noteWindowToken(peerName string, err error) {
	if pm.onWindowToken == nil || peerName != WindowOnePeerName {
		return
	}
	pm.onWindowToken(errors.Is(err, errNoWindowToken))
}
