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
	for i, agent := range agents {
		if plan[i] == spawnParked {
			continue
		}
		if note := BackgroundSessionNotice(agent.AgentType, agent.Command); note != "" {
			t.sendInitechLine(note)
			return
		}
	}
}
