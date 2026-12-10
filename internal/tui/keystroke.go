package tui

import (
	"fmt"
	"net"
	"runtime"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// keystrokeKeys is every key initech keystroke can deliver, by the name the
// command takes, and the exact bytes written to the pane for it: one write,
// nothing before or after it (no bracketed paste, no stash, no Enter). The
// arrows are CSI sequences, which Claude Code, Codex and agy read in either
// cursor-key mode.
var keystrokeKeys = map[string]string{
	"enter":     "\r",
	"esc":       "\x1b",
	"ctrl-c":    "\x03",
	"y":         "y",
	"n":         "n",
	"up":        "\x1b[A",
	"down":      "\x1b[B",
	"right":     "\x1b[C",
	"left":      "\x1b[D",
	"tab":       "\t",
	"space":     " ",
	"backspace": "\x7f",
	"0":         "0", "1": "1", "2": "2", "3": "3", "4": "4",
	"5": "5", "6": "6", "7": "7", "8": "8", "9": "9",
}

// KeystrokeKeyNames is the key names initech keystroke takes, in the order
// its help and refusal line give them.
var KeystrokeKeyNames = []string{"enter", "esc", "ctrl-c", "y", "n", "up", "down", "left", "right", "tab", "space", "backspace",
	"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}

// KeystrokeMaxKeys is the most keys one call carries (L9).
const KeystrokeMaxKeys = 8

// KeystrokeKnown reports whether name is a key initech keystroke delivers:
// the exact name, nothing folded or trimmed (L17).
func KeystrokeKnown(name string) bool {
	_, ok := keystrokeKeys[name]
	return ok
}

// KeystrokeUnknownReason is the refusal for a key name outside the table.
// The name is quoted, so no byte of it reaches a line raw (L18).
func KeystrokeUnknownReason(name string) string {
	return fmt.Sprintf("unknown key %q; keys are enter, esc, ctrl-c, y, n, up, down, left, right, tab, space, backspace and 0-9", name)
}

// KeystrokeCheck is why a call's keys are refused whole, before the first is
// typed (L9, L17, F7), or "": one to KeystrokeMaxKeys names, each exactly one
// of the table's.
func KeystrokeCheck(keys []string) string {
	switch {
	case len(keys) == 0:
		return "no key given"
	case len(keys) > KeystrokeMaxKeys:
		return fmt.Sprintf("%d keys in one call; the most is %d", len(keys), KeystrokeMaxKeys)
	}
	for _, k := range keys {
		if !KeystrokeKnown(k) {
			return KeystrokeUnknownReason(k)
		}
	}
	return ""
}

// keystrokeDNDReason is why an agent's key to a pane in do-not-disturb is not
// delivered: a key is about the screen now, so it is never queued.
func keystrokeDNDReason(name string, age time.Duration) string {
	return fmt.Sprintf("%s is in do-not-disturb (%s); a key is never queued", name, shortAge(age))
}

// keystrokeDialogReason is why an agent's key to a pane with a dialog open is
// not delivered, super --urgent included: answering a dialog (a permission
// prompt above all) is the operator's, never another agent's.
const keystrokeDialogReason = "a dialog is open; only the operator may answer it"

// keystrokeAgentTrustReason is why an agent's key to a Codex or agy seat at
// its folder trust prompt is not delivered: trusting a folder is the
// operator's decision, as at Claude Code's.
const keystrokeAgentTrustReason = "a folder trust prompt is up; only the operator may answer it"

// keystrokeUnreadReason is why an agent's key to a Codex or agy seat whose
// screen could not be read is not delivered: unread, the screen could be its
// folder trust prompt.
func keystrokeUnreadReason(name string) string {
	return name + "'s screen could not be read, and it may be a folder trust prompt; only the operator may send a key unread"
}

// keystrokeScreenBudget bounds how long a key tries to read the pane's screen
// for the trust prompt: long enough to outlast a render, short enough that a
// wedged emulator costs an operator's key only this.
var keystrokeScreenBudget = 100 * time.Millisecond

// keystrokeTrustReason is why a key is not delivered at Claude Code's folder
// trust prompt, or "" when it goes in. MEASURED on 2.1.316 (Haiku): Enter
// confirms the highlighted row and "No, exit" is highlighted by default, so
// the process ends; Esc ends it whichever row is highlighted; a second Ctrl-C
// inside its window ends it, and two taps can beat the repaint that shows the
// first was armed, so Ctrl-C is refused outright (one press has no use there);
// y and n do nothing there and go in. Enter on Yes is refused too: trusting a
// folder is a decision taken in the pane. Any other sender gets the dialog
// words, the armed footer being one the dialog guard cannot read.
//
// A screen that cannot be read inside the budget, and a pane no longer alive
// (its last screen can still show the prompt), answer "": the existing verdict
// stands. So a key sent at the instant the screen is held is not guarded.
func keystrokeTrustReason(p *Pane, key string, o sendOrigin) string {
	if !p.IsAlive() {
		return ""
	}
	rows, ok := keystrokeScreen(p)
	if !ok {
		return ""
	}
	cursor := trustPromptCursor(strings.Join(liveDialogRows(rows), "\n"))
	if cursor == trustNotShown {
		return ""
	}
	if o.From != operatorSender {
		return keystrokeDialogReason
	}
	const ask = "; open the pane to answer it"
	switch key {
	case "enter":
		if cursor == trustOnYes {
			return "the folder trust prompt is up and Enter would choose Yes, I trust this folder" + ask
		}
		return "the folder trust prompt is up and Enter would choose No, exit" + ask
	case "esc":
		return "the folder trust prompt is up and Esc would exit Claude" + ask
	case "ctrl-c":
		return "the folder trust prompt is up and Ctrl-C twice would exit Claude" + ask
	}
	return ""
}

// keystrokeScreen reads p's screen inside keystrokeScreenBudget; ok is false
// (and the skip recorded) when it could not be read in time.
func keystrokeScreen(p *Pane) ([]string, bool) {
	deadline := time.Now().Add(keystrokeScreenBudget)
	for {
		if rows, ok := tryScreenRows(p); ok {
			return rows, true
		}
		if !time.Now().Before(deadline) {
			p.noteScreenSkipped(time.Now(), "keystroke")
			return nil, false
		}
	}
}

// keystrokePane writes one key to p: keystrokeSequence with one key.
func keystrokePane(p *Pane, key string, o sendOrigin) SendVerdict {
	return keystrokeSequence(p, []string{key}, o)
}

// keystrokeSequence writes keys to p in order and says what became of them:
// delivered when every key reached the PTY; otherwise not delivered, naming
// how many went in and why the next was refused. Refused whole, before any
// key: a bad name or count, a suspended pane (never woken by a key), a pane
// in do-not-disturb (except the operator and super --urgent, by send's own
// rule, dndOrigin), a pane not running, or a sender over its rate.
//
// o.From is the VERIFIED sender (handleIPCKeystroke, ini-lzbu): the
// operator, or an agent of this rig. The operator's keys are judged as
// before: a key is how a dialog is answered, so it goes into whatever is on
// screen, except at Claude Code's folder trust prompt, where a blind key
// would end the agent (keystrokeTrustReason). An agent's keys are judged one
// by one on a current screen (keystroke_judge.go): super may answer the
// account dialog with its named answer; any agent may press Enter on a box
// holding a send's own untaken text; nothing else. The send lock is held
// from the first read to the last write, so no send and no other key lands
// in between (L8, L16).
func keystrokeSequence(p *Pane, keys []string, o sendOrigin) SendVerdict {
	if reason := KeystrokeCheck(keys); reason != "" {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: reason}
	}
	names := strings.Join(keys, ",")
	if p.IsSuspended() {
		return keystrokeRefused(p, o, names, kindUnknown, kindUnknown, p.name+" is suspended; a key does not wake it")
	}
	// Do-not-disturb by send's own rule; where a send would be held, a key
	// is not delivered: it is about the screen now, so it is never queued.
	var broke bool
	switch r, v := p.dndOrigin(o, &broke); r {
	case dndOriginRefused:
		keystrokeLog(p, o, names, "-", "-", "refused: "+v.Reason)
		return v
	case dndOriginWaits:
		age, _ := p.dndAge(time.Now())
		return keystrokeRefused(p, o, names, "-", "-", keystrokeDNDReason(p.name, age))
	}
	operator := o.From == operatorSender
	if !operator {
		if reason, first := p.keystrokeRateRefusal(o.From, len(keys), time.Now()); reason != "" {
			if first {
				keystrokeLog(p, o, names, "-", "-", "refused: "+reason)
			}
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: reason}
		}
	}
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if p.ptmx == nil {
		return keystrokeRefused(p, o, names, "-", "-", p.name+" is not running")
	}
	before := keystrokeKind("-")
	var wrote time.Time
	for i, key := range keys {
		var reason string
		if operator {
			reason = keystrokeTrustReason(p, key, o)
		} else {
			var kind keystrokeKind
			kind, reason = keystrokeAgentKey(p, key, o.From == superPaneName, wrote)
			if i == 0 {
				before = kind
			}
		}
		if reason != "" {
			if len(keys) > 1 {
				reason = fmt.Sprintf("%d of %d keys went in; %s was refused: %s", i, len(keys), key, reason)
			}
			return keystrokeRefused(p, o, names, before, keystrokeAfter(p, operator, wrote), reason)
		}
		if wrote, err := p.writeInputWait([]byte(keystrokeKeys[key])); err != nil {
			return keystrokeRefused(p, o, names, before, "-", fmt.Sprintf("%s: %v", p.name, err))
		} else if wrote != childWritten {
			return keystrokeRefused(p, o, names, before, "-", p.name+" is not reading its input")
		}
		wrote = time.Now()
	}
	keystrokeLog(p, o, names, before, keystrokeAfter(p, operator, wrote), fmt.Sprintf("delivered %d/%d", len(keys), len(keys)))
	return SendVerdict{Outcome: DeliveryDelivered}
}

// keystrokeAgentKey judges one agent key on p's current screen: the screen's
// kind, and why the key is refused or "". The operator typing in that pane
// refuses it (F3); so does a screen that will not settle (L15).
func keystrokeAgentKey(p *Pane, key string, super bool, wrote time.Time) (keystrokeKind, string) {
	if since, typed := p.sinceOperatorKey(p.holdClockOrReal().Now()); typed && since < keystrokeOperatorQuiet() {
		return "-", "the operator is typing in " + p.name + "; a key is never sent into their typing"
	}
	if !keystrokeSettled(p, wrote) {
		return kindUnknown, p.name + "'s screen kept changing; a key is judged only on a settled screen"
	}
	s := keystrokeClassify(p)
	return s.kind, keystrokeJudge(p, s, key, super)
}

// keystrokeOperatorQuiet is how recently the operator's last key must be for
// an agent's key to wait out their typing: the typing hold's pause, or its
// default when the hold is off.
func keystrokeOperatorQuiet() time.Duration {
	if q := currentTypingHold().quiet; q > 0 {
		return q
	}
	return time.Duration(config.DefaultTypingHoldQuietS) * time.Second
}

// keystrokeAfter is the screen's kind once the keys went in, for the log;
// "-" for the operator, whose keys are not judged on it.
func keystrokeAfter(p *Pane, operator bool, wrote time.Time) keystrokeKind {
	if operator || !keystrokeSettled(p, wrote) {
		return "-"
	}
	return keystrokeClassify(p).kind
}

// keystrokeRefused logs a refused call and returns its verdict.
func keystrokeRefused(p *Pane, o sendOrigin, names string, before, after keystrokeKind, reason string) SendVerdict {
	keystrokeLog(p, o, names, before, after, "refused: "+reason)
	return SendVerdict{Outcome: DeliveryNotDelivered, Reason: reason}
}

// keystrokeLog is the one line every call writes (item 5, L12, L18): who, to
// whom, the key names (already checked against the table), and the screen's
// kind before and after, never its text.
func keystrokeLog(p *Pane, o sendOrigin, names string, before, after keystrokeKind, result string) {
	LogInfo("keystroke", "keys", "from", o.From, "to", p.name, "keys", names, "before", string(before), "after", string(after), "result", result)
}

// keystrokeResponse is the IPC reply for a key's verdict.
func keystrokeResponse(v SendVerdict) IPCResponse {
	if v.Outcome == DeliveryDelivered {
		return IPCResponse{OK: true, Delivery: DeliveryDelivered}
	}
	return IPCResponse{Error: v.Reason, Delivery: DeliveryNotDelivered}
}

// keystrokeForwarder is a host that can carry a key to an agent another
// initech runs: the TUI, for a peer (host:agent) or another window's pane.
type keystrokeForwarder interface {
	keystrokeHostIsPeer(host string) bool
	forwardKeystroke(conn net.Conn, req IPCRequest, rp *RemotePane)
}

// handleIPCKeystroke is the keystroke action, shared by the TUI and the serve
// daemon: Text is the key name, Target the agent, From and Urgent the sender
// as a send carries them. A bad key name is refused before any lookup.
func handleIPCKeystroke(h IPCHost, conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required", Delivery: DeliveryNotDelivered})
		return
	}
	keys := req.Keys
	if len(keys) == 0 && req.Text != "" {
		keys = []string{req.Text} // an older CLI sends one key as Text
	}
	if reason := KeystrokeCheck(keys); reason != "" {
		writeIPCResponse(conn, IPCResponse{Error: reason, Delivery: DeliveryNotDelivered})
		return
	}
	// The sender is who the caller IS, never who the request says (L1).
	from, err := keystrokeSender(h, conn, req)
	if err != nil {
		LogInfo("keystroke", "keys", "from", "unverified", "to", req.Target, "keys", strings.Join(keys, ","), "result", "refused: "+err.Error())
		writeIPCResponse(conn, IPCResponse{Error: err.Error(), Delivery: DeliveryNotDelivered})
		return
	}
	req.From, req.Keys, req.Text = from, keys, ""
	fw, canForward := h.(keystrokeForwarder)
	if req.Host != "" && canForward && fw.keystrokeHostIsPeer(req.Host) {
		fw.forwardKeystroke(conn, req, nil)
		return
	}
	pv, ok := h.FindPaneView(req.Target)
	if !ok {
		writeIPCResponse(conn, IPCResponse{Error: "shutting down", Delivery: DeliveryNotDelivered})
		return
	}
	if pv == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q not found", req.Target), Delivery: DeliveryNotDelivered})
		return
	}
	switch p := pv.(type) {
	case *Pane:
		writeIPCResponse(conn, keystrokeResponse(keystrokeSequence(p, keys, sendOrigin{From: from, Urgent: req.Urgent})))
	case *RemotePane:
		if canForward {
			fw.forwardKeystroke(conn, req, p)
			return
		}
		writeIPCResponse(conn, IPCResponse{Error: req.Target + " runs in another process", Delivery: DeliveryNotDelivered})
	default:
		writeIPCResponse(conn, IPCResponse{Error: req.Target + " runs in another process", Delivery: DeliveryNotDelivered})
	}
}

// keystrokeHostIsPeer reports whether host names a peer rather than this
// machine.
func (t *TUI) keystrokeHostIsPeer(host string) bool {
	return t.project == nil || host != t.project.PeerName
}

// forwardKeystroke carries the key to the initech that runs the agent, as a
// keystroke control command (never as a send), and answers with its verdict.
// rp is the pane when the caller already has it, else req's host:agent. A
// peer that does not know the action answers "unknown action": older.
func (t *TUI) forwardKeystroke(conn net.Conn, req IPCRequest, rp *RemotePane) {
	if rp == nil {
		var errResp IPCResponse
		if rp, errResp = t.findRemoteTarget(req); rp == nil {
			errResp.Delivery = DeliveryNotDelivered
			writeIPCResponse(conn, errResp)
			return
		}
	}
	resp, err := rp.Request(ControlCmd{Action: "keystroke", Target: rp.Name(), Keys: req.Keys, From: req.From, Urgent: req.Urgent})
	if reason := peerFailure(resp, err); reason != "" {
		switch {
		case err == nil && strings.HasPrefix(resp.Error, "unknown action"):
			reason = "its initech is older; restart it for keystroke"
		case err == nil && strings.HasPrefix(resp.Error, `unknown key ""`):
			// An initech before key lists reads no Text and types nothing (L11).
			reason = "its initech is older; restart it for these keys"
		}
		writeIPCResponse(conn, IPCResponse{Error: reason, Delivery: DeliveryNotDelivered})
		return
	}
	writeIPCResponse(conn, IPCResponse{OK: true, Delivery: DeliveryDelivered})
}

// keystrokeControl is a key from another machine for one of this daemon's
// agents, with the local path's verdict.
func (d *Daemon) keystrokeControl(cmd ControlCmd) ControlResp {
	p := d.findPane(cmd.Target)
	if p == nil {
		return ControlResp{Error: fmt.Sprintf("pane %q not found", cmd.Target), Delivery: DeliveryNotDelivered}
	}
	keys := cmd.Keys
	if len(keys) == 0 && cmd.Text != "" {
		keys = []string{cmd.Text}
	}
	// From is the sender the sending window verified over the peer link.
	v := keystrokeSequence(p, keys, sendOrigin{From: cmd.From, Urgent: cmd.Urgent})
	if v.Outcome == DeliveryDelivered {
		return ControlResp{OK: true, Delivery: DeliveryDelivered}
	}
	return ControlResp{Error: v.Reason, Delivery: DeliveryNotDelivered}
}

// keystrokeIdentifier is a host that can say which of its panes a caller
// runs in: the TUI and the serve daemon.
type keystrokeIdentifier interface {
	keystrokeCaller(conn net.Conn, req IPCRequest) (string, error)
}

// keystrokeSender is the verified sender of a keystroke call (L1, L2, L19):
// the agent whose pane the caller runs in, or the operator, proved by the
// operator key (OperatorKey) the app service sends. Never a name the request
// carries: another rig or window, and a caller outside every pane with no
// key, are refused whatever they claim.
func keystrokeSender(h IPCHost, conn net.Conn, req IPCRequest) (string, error) {
	id, ok := h.(keystrokeIdentifier)
	if !ok {
		return "", fmt.Errorf("this initech cannot tell which pane a key comes from")
	}
	caller, err := id.keystrokeCaller(conn, req)
	if err != nil {
		return "", err
	}
	if caller == outsideSender {
		return "", fmt.Errorf("%s; outside every pane only the operator's app, with its key, may press keys", connIdentityRule)
	}
	return caller, nil
}

// keystrokeCallerFrom turns a walk's end into a keystroke caller: an agent
// of this process; the operator, for a chain that reached PID 1 with no
// initech in it carrying the operator key; outsideSender for such a chain
// with no key; or identityFrom's refusal.
func keystrokeCallerFrom(walked connIdentity, end walkEnd, key string, names []string, rig *rigPaneKey) (string, error) {
	if end == walkOrphan && key != "" && rig != nil && rig.matches(key, operatorSender) {
		return operatorSender, nil
	}
	if end == walkOrphan && key == "" {
		return outsideSender, nil
	}
	id, err := identityFrom(walked, end, key, names, rig)
	if err != nil {
		return "", err
	}
	return id.agent, nil
}

// keystrokeCaller is the TUI's keystroke caller: by the process walk, as
// identifyConnection, with outside every pane told apart.
func (t *TUI) keystrokeCaller(conn net.Conn, req IPCRequest) (string, error) {
	if t.keystrokeIdentify != nil {
		return t.keystrokeIdentify(conn, req)
	}
	key := req.PaneKey
	if err := connPlatformError(runtime.GOOS); err != nil {
		return "", err
	}
	pid, err := connPeerPID(conn)
	if err != nil {
		return "", fmt.Errorf("%s; could not identify your pane: %w", connIdentityRule, err)
	}
	var processes []connPaneProcess
	var names []string
	if !t.runOnMain(func() {
		for _, pv := range t.panes {
			if p, ok := pv.(*Pane); ok {
				p.mu.Lock()
				names = append(names, p.name)
				if p.alive && !p.suspended && p.pid > 0 {
					processes = append(processes, connPaneProcess{pid: p.pid, identity: connIdentity{agent: p.name}})
				}
				p.mu.Unlock()
			}
		}
	}) {
		return "", fmt.Errorf("could not identify your pane: TUI shutting down")
	}
	walked, end := walkAncestry(pid, processes, connParentPID, procIsInitech)
	return keystrokeCallerFrom(walked, end, key, names, currentPaneKey())
}

// keystrokeCaller is the serve daemon's keystroke caller, by the same rule.
func (d *Daemon) keystrokeCaller(conn net.Conn, req IPCRequest) (string, error) {
	if d.identifySender != nil {
		return d.identifySender(conn)
	}
	key := req.PaneKey
	if err := connPlatformError(runtime.GOOS); err != nil {
		return "", err
	}
	pid, err := connPeerPID(conn)
	if err != nil {
		return "", fmt.Errorf("%s; could not identify your pane: %w", connIdentityRule, err)
	}
	var processes []connPaneProcess
	var names []string
	for _, p := range d.snapshotPanes() {
		p.mu.Lock()
		names = append(names, p.name)
		if p.alive && p.pid > 0 {
			processes = append(processes, connPaneProcess{pid: p.pid, identity: connIdentity{agent: p.name}})
		}
		p.mu.Unlock()
	}
	walked, end := walkAncestry(pid, processes, connParentPID, procIsInitech)
	return keystrokeCallerFrom(walked, end, key, names, currentPaneKey())
}
