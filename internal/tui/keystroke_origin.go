package tui

import (
	"fmt"
	"net"
	"strings"
)

// The operator and a CLI outside a pane share the same DND rights. Only
// the app has a five-key limit, and only a local pane uses the draft judge.
// A remote super retains its name for --urgent without becoming local.
const (
	keyPane     = "pane"
	keyApp      = "app"
	keyCLI      = "terminal-or-script"
	keyOtherRig = "other-rig"
)

type keyOrigin struct {
	sendOrigin
	source string
}

func (o keyOrigin) outside() bool {
	return o.source == keyCLI || o.source == keyOtherRig
}

// A local process or a local orphan key wins even when the CLI has no
// agent name. Only keystroke uses the original sender stamp as a fallback.
func keystrokeSender(h IPCHost, conn net.Conn, req IPCRequest) (keyOrigin, error) {
	o := keyOrigin{sendOrigin: sendOrigin{From: "unverified", Urgent: req.Urgent}, source: "unknown"}
	id, ok := h.(keystrokeIdentifier)
	if !ok {
		return o, fmt.Errorf("this initech cannot tell which pane a key comes from")
	}
	caller, err := id.keystrokeCaller(conn, req)
	if err != nil {
		LogWarn("keystroke", "process read failed, using sender stamp")
		caller = outsideSender
	}
	switch caller {
	case operatorSender:
		o.From, o.source = operatorSender, keyApp
	case outsideSender:
		switch req.From {
		case "", outsideSender, operatorSender:
			if req.PaneKey != "" && (req.FromApp || req.From == operatorSender) {
				return o, fmt.Errorf("invalid keystroke sender")
			}
			o.From, o.source = operatorSender, keyCLI
			// The app uses the old Text format across upgrades. Also
			// recognize the single-key list from a list-only app service.
			if req.FromApp || (req.From == operatorSender && req.Text == "") {
				o.source = keyApp
			}
		default:
			o.source = keyOtherRig
			if !validKeySender(req.From) || (req.PaneKey != "" && strings.Contains(req.From, req.PaneKey)) {
				return o, fmt.Errorf("invalid keystroke sender")
			}
			o.From = req.From
		}
	default:
		o.From, o.source = caller, keyPane
	}
	return o, nil
}

// Bound outside names before using them in an audit line or DND event.
func validKeySender(name string) bool {
	return len(name) <= 255 && agentNameRe.MatchString(name)
}

// The single-key protocol carried a name, never bytes. No other text
// or mixture of formats gets through the key table.
func legacyKey(text string, keys []string) bool {
	return keys == nil && text != "" && OperatorKeystroke([]string{text})
}

// The remote machine sees the original operator and agent names. Only
// the authenticated control stream can carry this window's classification.
func (o keyOrigin) control(target string, keys []string) ControlCmd {
	cmd := ControlCmd{Action: "keystroke", Target: target, Keys: keys, From: o.From, Urgent: o.Urgent}
	if o.source != keyPane {
		cmd.KeySource = o.source
		if OperatorKeystroke(keys) {
			cmd.Text, cmd.Keys = keys[0], nil
		}
	}
	return cmd
}

func peerKeyOrigin(cmd ControlCmd) (keyOrigin, bool) {
	o := keyOrigin{sendOrigin: sendOrigin{From: cmd.From, Urgent: cmd.Urgent}, source: cmd.KeySource}
	if cmd.From == operatorSender {
		if o.source == "" {
			o.source = keyApp
			if cmd.Text != "" {
				o.source = keyCLI
			}
		}
		return o, o.source == keyApp || o.source == keyCLI
	}
	if o.source == "" {
		o.source = keyPane
		if cmd.Text != "" {
			o.source = keyOtherRig
		}
	}
	return o, validKeySender(cmd.From) && (o.source == keyOtherRig || o.source == keyPane && cmd.Text == "")
}

// Other rigs keep the plain-box rule, including on a shell without
// a composer. They cannot choose any dialog answer, even as super.
func otherRigKeyReason(p *Pane, rows []string, s keystrokeScreenRead) string {
	if s.why != "" {
		return s.why
	}
	if p.dialogLatched() || screenShowsModal(rows) || s.kind == kindDialog || s.kind == kindAccount ||
		trustPromptCursor(strings.Join(liveDialogRows(rows), "\n")) != trustNotShown {
		return keystrokeDialogReason
	}
	return ""
}

// An outside key changes the box without starting the typing hold. Cancel
// the late Enter even on an unchanged repaint. An exact manual Enter has
// already claimed its own receipt in the input drain.
func (p *Pane) outsideKeyWritten() {
	p.operatorKeys.Add(1)
	p.untakenText = ""
	p.mu.Lock()
	ps := p.pendingSubmit
	p.mu.Unlock()
	if ps == nil {
		return
	}
	const why = "a keystroke reached the pane after the paste began"
	if ps.fromUnknown {
		p.endUnknownSubmit(ps, why)
	} else {
		p.surfaceUndeliveredSubmit(ps, why)
	}
}
