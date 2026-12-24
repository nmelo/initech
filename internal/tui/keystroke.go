package tui

import (
	"bytes"
	"encoding/json"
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

// OperatorKeystroke reports whether a request fits the app's existing
// single-key contract. Agent navigation never expands the app's rights.
func OperatorKeystroke(keys []string) bool {
	if len(keys) != 1 {
		return false
	}
	switch keys[0] {
	case "enter", "esc", "ctrl-c", "y", "n":
		return true
	}
	return false
}

// KeystrokeTarget validates both components before lookup, output or logging.
func KeystrokeTarget(host, target string) string {
	if target == "" {
		return "target is required"
	}
	if !agentNameRe.MatchString(target) || (host != "" && !config.ValidPeerName(host)) {
		return "invalid keystroke target"
	}
	return ""
}

// keystrokeDNDReason is why an agent's key to a pane in do-not-disturb is not
// delivered: a key is about the screen now, so it is never queued.
func keystrokeDNDReason(name string, age time.Duration) string {
	return fmt.Sprintf("%s is in do-not-disturb (%s); a key is never queued", name, shortAge(age))
}

// Only the named account dialog has an exception to this refusal.
const keystrokeDialogReason = "a dialog is open; only the operator may answer it"

// keystrokeAgentTrustReason is why an agent's key to a Codex, agy or Grok seat at
// its folder trust prompt is not delivered: trusting a folder is the
// operator's decision, as at Claude Code's.
const keystrokeAgentTrustReason = "a folder trust prompt is up; only the operator may answer it"

// keystrokeAgentHooksReason is why an agent's key to a Codex seat at its hooks
// question is not delivered: a hook runs outside the sandbox once it is trusted.
const keystrokeAgentHooksReason = "the hooks question is up; only the operator may answer it"

// keystrokeUnreadReason is why an agent's key to a Codex, agy or Grok seat whose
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
// New keys stay out of this prompt. A digit may select an option directly.
// A screen that cannot be read inside the budget, and a pane no longer alive
// (its last screen can still show the prompt), answer "": the existing verdict
// stands. So a key sent at the instant the screen is held is not guarded.
func keystrokeTrustReason(rows []string, key string) string {
	cursor := trustPromptCursor(strings.Join(liveDialogRows(rows), "\n"))
	if cursor == trustNotShown {
		return ""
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
	case "y", "n":
		return ""
	default:
		return "the folder trust prompt is up" + ask
	}
}

// keystrokeScreen reads p's screen inside keystrokeScreenBudget; ok is false
// (and the skip recorded) when it could not be read in time.
func keystrokeScreen(p *Pane) ([]string, bool) {
	deadline := time.Now().Add(keystrokeScreenBudget)
	for {
		if rows, ok := tryMessageRows(p); ok {
			return rows, true
		}
		if !time.Now().Before(deadline) {
			p.noteScreenSkipped(time.Now(), "keystroke")
			return nil, false
		}
	}
}

// Hold sendMu for the whole sequence. Local agents never wait behind a
// send. Outside and app keys take their place in the input queue.
func keystrokeVerified(p *Pane, keys []string, o keyOrigin, stillCaller func() bool) SendVerdict {
	if reason := KeystrokeCheck(keys); reason != "" {
		o.log(p.name, "-", "unknown", "unknown", "refused: invalid key list")
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: reason}
	}
	names := strings.Join(keys, ",")
	if o.source != keyPane {
		if v, held := p.heldInputCall(o.source == keyApp, func() SendVerdict {
			return keystrokeLocked(p, keys, o, nil)
		}); held {
			return v
		}
		p.sendMu.Lock()
	} else {
		if reason, first := p.keystrokeRateRefusal(o.From, len(keys), time.Now()); reason != "" {
			if first {
				o.log(p.name, names, "unknown", "unknown", "refused: too many keys")
			}
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: reason}
		}
		if !p.sendMu.TryLock() {
			o.log(p.name, names, "unknown", "unknown", "refused: busy")
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: p.name + " has a send or another key in progress"}
		}
	}
	defer p.sendMu.Unlock()
	return keystrokeLocked(p, keys, o, stillCaller)
}

// Called under sendMu, including when a held app key reaches replay.
func keystrokeLocked(p *Pane, keys []string, o keyOrigin, stillCaller func() bool) SendVerdict {
	local := o.source == keyPane
	names := strings.Join(keys, ",")
	// The settled read before the next key is also the result of the
	// previous key. Keep only the kinds, never labels or draft text.
	kinds := make([]string, len(keys)+1)
	for i := range kinds {
		kinds[i] = string(kindUnknown)
	}
	logResult := func(count int, result string) {
		o.log(p.name, names, strings.Join(kinds[:count], ","), strings.Join(kinds[1:count+1], ","), result)
	}
	refuse := func(n int, reason string) SendVerdict {
		if len(keys) > 1 {
			reason = fmt.Sprintf("%d of %d keys went in; %s was refused: %s", n, len(keys), keys[n], reason)
		}
		logResult(n+1, fmt.Sprintf("refused at %d/%d", n+1, len(keys)))
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: reason}
	}
	var broke bool
	var wrote time.Time
	var previous *accountDialog
	for i, key := range keys {
		if p.IsSuspended() {
			return refuse(i, p.name+" is suspended; a key does not wake it")
		}
		if !p.hasPTY() {
			return refuse(i, p.name+" is not running")
		}
		var current func() bool
		var screen keystrokeScreenRead
		var ownEnter bool // Enter on exactly the text a send of ours left in the box
		if local {
			if !keystrokeSettled(p, wrote, keystrokeSettleBound) {
				return refuse(i, p.name+"'s screen kept changing; a key is judged only on a settled screen")
			}
			if stillCaller != nil && !stillCaller() {
				return refuse(i, "the sending pane changed")
			}
		}
		switch r, v := p.dndOrigin(o.sendOrigin, &broke); r {
		case dndOriginRefused:
			return refuse(i, v.Reason)
		case dndOriginWaits:
			age, _ := p.dndAge(time.Now())
			return refuse(i, keystrokeDNDReason(p.name, age))
		}
		if !local {
			if p.IsAlive() {
				rows, _ := keystrokeScreen(p)
				read := keystrokeClassifyRows(p, rows)
				kinds[i] = string(read.kind)
				var reason string
				if o.source == keyOtherRig {
					reason = otherRigKeyReason(p, rows, read)
				} else {
					reason = keystrokeTrustReason(rows, key)
				}
				if reason != "" {
					kinds[i+1] = kinds[i]
					return refuse(i, reason)
				}
				ownEnter = o.outside() && key == "enter" && read.kind == kindComposer && p.boxText != nil && read.ownsUntakenText(p)
			}
		} else {
			// Reject a repaint, resize or operator input between judgment and
			// the actual write in the pane's input drain, including queued keys.
			frame, typedAt := p.writes.Load(), p.operatorKeys.Load()
			if since, typed := p.sinceOperatorKey(p.holdClockOrReal().Now()); typed && since < keystrokeOperatorQuiet() {
				return refuse(i, "the operator is typing in "+p.name+"; a key is never sent into their typing")
			}
			screen = keystrokeClassify(p)
			kinds[i] = string(screen.kind)
			if i > 0 && !screen.acct.follows(previous, keys[i-1]) {
				kinds[i+1] = kinds[i]
				return refuse(i, "the screen or selection changed unexpectedly")
			}
			if reason := keystrokeJudge(p, screen, key, o.From == superPaneName); reason != "" {
				kinds[i+1] = kinds[i]
				return refuse(i, reason)
			}
			previous = screen.acct
			// The judge let Enter through there only on exactly our text.
			ownEnter = key == "enter" && screen.kind == kindComposer && p.boxText != nil
			current = func() bool {
				return !p.outputPending.Load() && p.writes.Load() == frame && p.operatorKeys.Load() == typedAt &&
					p.IsAlive() && !p.IsSuspended() && !p.dialogLatched() &&
					(!p.InDND() || (o.From == superPaneName && o.Urgent)) &&
					time.Since(p.LastOutputTime()) >= keystrokeSettle
			}
		}
		if ownEnter && p.boxText != nil {
			p.noteBoxHeld(p.boxText, false) // before the key, never after it
		}
		result, err := p.writeInputItemWait(&inputItem{data: []byte(keystrokeKeys[key]), current: current})
		if err != nil {
			return refuse(i, fmt.Sprintf("%s: %v", p.name, err))
		}
		if result != childWritten {
			return refuse(i, p.name+" is not reading its input")
		}
		switch b := p.boxText; {
		case ownEnter && b != nil:
			b.enters++    // it counts as one of ours; the text leaving the box ends it
			b.seen = true // the judge has just read it there
			b.lastEnter = time.Now()
		case o.outside():
			p.outsideKeyWritten()
		case o.source == keyApp:
			p.operatorKeys.Add(1) // The app recorded typing on arrival.
		}
		if screen.kind == kindComposer {
			p.untakenText = ""
		}
		wrote = time.Now()
	}
	if !local {
		if rows, ok := tryScreenRows(p); ok && !p.outputPending.Load() {
			kinds[len(keys)] = string(keystrokeClassifyRows(p, rows).kind)
		}
	} else if keystrokeSettled(p, wrote, 500*time.Millisecond) {
		kinds[len(keys)] = string(keystrokeClassify(p).kind)
	}
	logResult(len(keys), fmt.Sprintf("delivered %d/%d", len(keys), len(keys)))
	return SendVerdict{Outcome: DeliveryDelivered}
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

func (o keyOrigin) log(to, names, before, after, result string) {
	LogInfo("keystroke", "keys", "from", o.From, "source", o.source, "to", to, "keys", names, "before", before, "after", after, "result", result)
}

// Refuse unknown payloads instead of silently discarding raw bytes on decode.
func keystrokePayload(raw []byte, control bool) bool {
	if len(raw) == 0 {
		return true
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	seen := make(map[string]bool)
	for d.More() {
		token, err := d.Token()
		field, ok := token.(string)
		if err != nil || !ok || seen[field] {
			return false
		}
		seen[field] = true
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return false
		}
		switch field {
		case "keys":
			// A null list is not an absent list in the single-key format.
			if bytes.Equal(value, []byte("null")) {
				return false
			}
		case "from_app":
			if control {
				return false
			}
		case "key_source":
			if !control {
				return false
			}
		case "id", "action", "host", "target", "urgent", "from", "pane_key", "lines", "enter", "text":
		default:
			return false
		}
	}
	return true
}

func (o keyOrigin) reject(target string, keys []string, reason string) IPCResponse {
	if o.source == "" {
		o.From, o.source = "unverified", "unknown"
	}
	if !agentNameRe.MatchString(target) {
		target = "-"
	}
	names := "-"
	if KeystrokeCheck(keys) == "" {
		names = strings.Join(keys, ",")
	}
	o.log(target, names, "unknown", "unknown", "refused")
	return IPCResponse{Error: reason, Delivery: DeliveryNotDelivered}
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
	forwardKeystroke(conn net.Conn, req IPCRequest, rp *RemotePane, o keyOrigin)
}

// handleIPCKeystroke is shared by the TUI and serve daemon. The caller
// is verified here, before forwarding, and again before local agent keys.
func handleIPCKeystroke(h IPCHost, conn net.Conn, req IPCRequest) {
	o, err := keystrokeSender(h, conn, req)
	if legacyKey(req.Text, req.Keys) {
		req.Keys, req.Text = []string{req.Text}, ""
	}
	reject := func(reason string) { writeIPCResponse(conn, o.reject(req.Target, req.Keys, reason)) }
	if err != nil {
		reject(err.Error())
		return
	}
	if reason := KeystrokeTarget(req.Host, req.Target); reason != "" {
		reject(reason)
		return
	}
	if req.Text != "" || req.Enter || len(req.Items) != 0 || req.Lines != 0 || req.Prune || req.Detail || req.ForSec != 0 || req.UntilOff {
		reject("keystroke takes only a list of key names")
		return
	}
	if reason := KeystrokeCheck(req.Keys); reason != "" {
		reject(reason)
		return
	}
	if o.source == keyApp && !OperatorKeystroke(req.Keys) {
		reject("the app can send only one of enter, esc, ctrl-c, y, n")
		return
	}
	if d, ok := h.(*Daemon); ok && req.Host != "" && (d.project == nil || req.Host != d.project.PeerName) {
		reject("the requested host is not this daemon")
		return
	}
	fw, canForward := h.(keystrokeForwarder)
	forward := func(p *RemotePane) {
		req.From, req.PaneKey = o.From, ""
		fw.forwardKeystroke(conn, req, p, o)
	}
	if req.Host != "" && canForward && fw.keystrokeHostIsPeer(req.Host) {
		forward(nil)
		return
	}
	pv, ok := h.FindPaneView(req.Target)
	if !ok {
		reject("shutting down")
		return
	}
	if pv == nil {
		reject(fmt.Sprintf("pane %q not found", req.Target))
		return
	}
	switch p := pv.(type) {
	case *Pane:
		current := func() bool {
			who, err := keystrokeSender(h, conn, req)
			return err == nil && who == o
		}
		v := keystrokeVerified(p, req.Keys, o, current)
		writeIPCResponse(conn, keystrokeResponse(v))
		return
	case *RemotePane:
		if canForward {
			forward(p)
			return
		}
	}
	reject(req.Target + " runs in another process")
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
func (t *TUI) forwardKeystroke(conn net.Conn, req IPCRequest, rp *RemotePane, o keyOrigin) {
	if rp == nil {
		var errResp IPCResponse
		if rp, errResp = t.findRemoteTarget(req); rp == nil {
			writeIPCResponse(conn, o.reject(req.Target, req.Keys, errResp.Error))
			return
		}
	}
	resp, err := rp.Request(o.control(rp.Name(), req.Keys))
	if reason := peerFailure(resp, err); reason != "" {
		switch {
		case err == nil && strings.HasPrefix(resp.Error, "unknown action"):
			reason = "its initech is older; restart it for keystroke"
		case err == nil && strings.HasPrefix(resp.Error, `unknown key ""`):
			// An initech before key lists reads no Text and types nothing (L11).
			reason = "its initech is older; restart it for these keys"
		}
		writeIPCResponse(conn, o.reject(req.Target, req.Keys, reason))
		return
	}
	if resp.Delivery != DeliveryDelivered {
		writeIPCResponse(conn, o.reject(req.Target, req.Keys, "peer did not confirm the keys"))
		return
	}
	writeIPCResponse(conn, IPCResponse{OK: true, Delivery: DeliveryDelivered})
}

// keystrokeControl is a key from another machine for one of this daemon's
// agents, with the local path's verdict.
func (d *Daemon) keystrokeControl(cmd ControlCmd) ControlResp {
	o, valid := peerKeyOrigin(cmd)
	if legacyKey(cmd.Text, cmd.Keys) {
		cmd.Keys, cmd.Text = []string{cmd.Text}, ""
	}
	reject := func(reason string) ControlResp {
		r := o.reject(cmd.Target, cmd.Keys, reason)
		return ControlResp{Error: r.Error, Delivery: r.Delivery}
	}
	if !valid {
		o.From, o.source = "unverified", "unknown"
		return reject("missing or invalid sending pane")
	}
	if reason := KeystrokeTarget("", cmd.Target); reason != "" {
		return reject(reason)
	}
	if cmd.Text != "" || cmd.Enter || cmd.Operator || cmd.Host != "" || cmd.Lines != 0 || cmd.Rows != 0 || cmd.Cols != 0 || cmd.Prune || cmd.X != 0 || cmd.Y != 0 || cmd.Wheel != "" || cmd.Mods != 0 {
		return reject("keystroke takes only a list of key names")
	}
	if reason := KeystrokeCheck(cmd.Keys); reason != "" {
		return reject(reason)
	}
	if o.source == keyApp && !OperatorKeystroke(cmd.Keys) {
		return reject("the app can send only one of enter, esc, ctrl-c, y, n")
	}
	p := d.findPane(cmd.Target)
	if p == nil {
		return reject(fmt.Sprintf("pane %q not found", cmd.Target))
	}
	v := keystrokeVerified(p, cmd.Keys, o, nil)
	return ControlResp{OK: v.Outcome == DeliveryDelivered, Delivery: v.Outcome, Error: v.Reason}
}

// keystrokeIdentifier is a host that can say which of its panes a caller
// runs in: the TUI and the serve daemon.
type keystrokeIdentifier interface {
	keystrokeCaller(conn net.Conn, req IPCRequest) (string, error)
}

// A lost process read must still honor a live pane key. Never promote
// a foreign walk to a local identity on the strength of a request field.
func keystrokeCallerFrom(walked connIdentity, end walkEnd, key string, names []string, rig *rigPaneKey) (string, error) {
	if end == walkPane {
		return walked.agent, nil
	}
	if end == walkLost {
		LogWarn("keystroke", "process read failed, checking pane key before sender stamp")
	}
	if end != walkOtherInitech && key != "" {
		if id, err := identityFrom(connIdentity{}, walkOrphan, key, names, rig); err == nil {
			return id.agent, nil
		}
	}
	return outsideSender, nil
}

// Only live panes with their original launch identity count. The fallback
// key search must not resurrect a stopped or renamed super.
func identifyKeystroke(conn net.Conn, key string, panes []*Pane) (string, error) {
	var processes []connPaneProcess
	var names []string
	for _, p := range panes {
		p.mu.Lock()
		if p.alive && !p.suspended && p.pid > 0 && p.name == p.cfg.Name && agentNameRe.MatchString(p.name) {
			names = append(names, p.name)
			processes = append(processes, connPaneProcess{pid: p.pid, identity: connIdentity{agent: p.name}})
		}
		p.mu.Unlock()
	}
	var walked connIdentity
	var end walkEnd
	if connPlatformError(runtime.GOOS) == nil {
		if pid, err := connPeerPID(conn); err == nil {
			walked, end = walkAncestry(pid, processes, connParentPID, procIsInitech)
		}
	}
	return keystrokeCallerFrom(walked, end, key, names, currentPaneKey())
}

func (t *TUI) keystrokeCaller(conn net.Conn, req IPCRequest) (string, error) {
	if t.keystrokeIdentify != nil {
		return t.keystrokeIdentify(conn, req)
	}
	var panes []*Pane
	if !t.runOnMain(func() {
		for _, pv := range t.panes {
			if p, ok := pv.(*Pane); ok {
				panes = append(panes, p)
			}
		}
	}) {
		return "", fmt.Errorf("could not identify your pane: TUI shutting down")
	}
	return identifyKeystroke(conn, req.PaneKey, panes)
}

func (d *Daemon) keystrokeCaller(conn net.Conn, req IPCRequest) (string, error) {
	if d.identifySender != nil {
		return d.identifySender(conn)
	}
	return identifyKeystroke(conn, req.PaneKey, d.snapshotPanes())
}
