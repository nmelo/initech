package tui

import "github.com/nmelo/initech/internal/config"

// BackgroundSessionNotice returns the advisory for a Claude launch with
// --continue. The command tells us the risk, never which sessions are live.
func BackgroundSessionNotice(agentType string, command []string) string {
	if config.NormalizeAgentType(agentType) == config.AgentTypeClaudeCode && containsArg(command, "--continue") {
		return "note: a Claude pane whose session was moved to the background starts empty; its work stays in that background session"
	}
	return ""
}

// sendStartupNotice covers both immediate and staggered starts. A pane
// that stays parked has no launch command running on this start.
func (t *TUI) sendStartupNotice(agents []PaneConfig, plan []spawnMode) {
	// Super can follow the first qualifying launch in the plan. Sending
	// even an advisory would wake a pane that should stay parked.
	var note string
	superParked := false
	for i, agent := range agents {
		if plan[i] == spawnParked {
			if agent.Name == superPaneName {
				superParked = true
			}
		} else if note == "" {
			note = BackgroundSessionNotice(agent.AgentType, agent.Command)
		}
	}
	if note == "" {
		return
	}
	if superParked {
		LogInfo("initech-line", "super parked at startup", "line", note)
		return
	}
	t.sendInitechLine(note)
}

// windowCopyNotice runs once after the logger opens. Only the log receives
// the system error. The line sent to a pane is fixed text.
func windowCopyNotice(err error) string {
	if err == nil {
		return ""
	}
	const note = "this window runs from the installed file; restart it right after an upgrade"
	LogWarn("window-copy", note, "err", err)
	return note
}

// A viewer has no local panes. Send through its connection to window 1.
func sendViewerCopyNotice(panes []PaneView, note string) {
	for _, pv := range panes {
		if p, ok := pv.(*RemotePane); ok && p.Name() == superPaneName {
			p.SendTextFrom("[from "+initechSender+"] "+note, true, sendOrigin{From: initechSender})
			return
		}
	}
}

func (t *TUI) sendWindowCopyNotice(note string) {
	if note != "" && t.hasLocalPane(superPaneName) {
		t.sendInitechLine(note)
	}
}

func (d *Daemon) sendWindowCopyNotice(note string) {
	if note != "" {
		if p := d.findPane(superPaneName); p != nil {
			go initechSend(p, "[from "+initechSender+"] "+note, sendOrigin{From: initechSender})
		}
	}
}
