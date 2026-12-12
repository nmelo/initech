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
