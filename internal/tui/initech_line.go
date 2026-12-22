package tui

// initech_line.go is initech's own line to an agent: one message, through the
// send path every agent's message takes, from the sender "initech". It is how
// a judgment initech makes on its own (a wait that is over, a prompt an agent
// cannot pass alone, a scheduled job) reaches the one agent who can act.

import "fmt"

// initechSender is the sender initech's own lines carry: do-not-disturb and
// the typing hold judge it as they judge any agent's send, so it waits.
const initechSender = "initech"

// initechSend delivers one line into a local pane through the send path,
// with every hold that path applies (a dialog, do-not-disturb, a suspended
// pane, the typing hold), and returns what that path answered. A package
// variable so tests record instead.
var initechSend = func(p *Pane, text string, o sendOrigin) SendVerdict {
	return p.sendText(text, true, true, o)
}

// singleLocalPane returns one local recipient or the reason it cannot.
// Use the window's panes on main, or the daemon's snapshot.
func singleLocalPane[P PaneView](panes []P, name string) (*Pane, string) {
	var found *Pane
	for _, pv := range panes {
		if p, ok := any(pv).(*Pane); ok && p.name == name {
			if found != nil {
				return nil, "ambiguous"
			}
			found = p
		}
	}
	if found == nil {
		return nil, "missing"
	}
	return found, ""
}

// superPaneName is the dispatcher's pane.
const superPaneName = "super"

// sendInitechLine sends "[from initech] <text>" to super, on its own
// goroutine, so it never blocks its caller, the main loop included. With no
// local super pane, or two, it logs one line and sends nothing.
func (t *TUI) sendInitechLine(text string) {
	t.sendInitechLineToLead("", text)
}

// availableLead is the local recipient check for idle alerts and delivery
// reports. Check suspension first because a sleeping pane has no live process.
func availableLead[P PaneView](panes []P, lead string) (*Pane, string) {
	p, why := singleLocalPane(panes, lead)
	if p != nil {
		switch {
		case p.IsSuspended():
			why = "suspended"
		case !p.IsAlive():
			why = "stopped"
		default:
			return p, ""
		}
	}
	return nil, lead + " is " + why
}

// leadOrSuper resolves a single hop and explains any fallback. Main loop only.
func (t *TUI) leadOrSuper(lead string) (*Pane, string) {
	var reason string
	if lead != "" {
		p, why := availableLead(t.panes, lead)
		if p != nil {
			return p, ""
		}
		reason = " (" + why + ")"
	}
	super, _ := singleLocalPane(t.panes, superPaneName)
	return super, reason
}

// sendInitechLineToLead resolves the recipient just before sending, so a
// lead removed since the pace refresh cannot swallow the alert.
func (t *TUI) sendInitechLineToLead(lead, text string) {
	t.safeGo(func() { t.sendInitechLineNow(lead, text) })
}

// sendInitechLineNow is sendInitechLineToLead on the caller's goroutine, for
// a sender with several lines to keep in order. It returns the send path's
// outcome, or why there was no send. Never call it on the main loop.
func (t *TUI) sendInitechLineNow(lead, text string) (outcome string) {
	line := fmt.Sprintf("[from %s] %s", initechSender, text)
	var p *Pane
	var reason string
	if !t.runOnMain(func() { p, reason = t.leadOrSuper(lead) }) {
		return "shutting down"
	}
	if p == nil {
		LogWarn("initech-line", "no single local super pane; line not sent", "line", line)
		return "no super pane"
	}
	return initechSend(p, line+reason, sendOrigin{From: initechSender}).Outcome
}

// sendInitechLineTo is sendInitechLine to the local pane named to, for a line
// owed to one agent (held mail it sent, ini-8rkg). With no such pane it logs
// one line and sends nothing.
func (t *TUI) sendInitechLineTo(to, text string) {
	line := fmt.Sprintf("[from %s] %s", initechSender, text)
	t.safeGo(func() {
		var p *Pane
		if !t.runOnMain(func() {
			for _, pv := range t.panes {
				if lp, ok := pv.(*Pane); ok && lp.name == to {
					p = lp
				}
			}
		}) {
			return
		}
		if p == nil {
			LogWarn("initech-line", "no local pane for the line; not sent", "to", to)
			return
		}
		initechSend(p, line, sendOrigin{From: initechSender})
	})
}
