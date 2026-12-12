package cmd

import (
	"path/filepath"

	"github.com/nmelo/initech/internal/config"
)

func resolvePaneBehavior(ov config.RoleOverride) (agentType string, noBracketedPaste bool, submitKey string) {
	agentType = config.NormalizeAgentType(ov.AgentType)
	if ov.AgentType == "" && len(ov.Command) > 0 {
		program := filepath.Base(ov.Command[0])
		switch {
		case program == "codex" || program == "codex.exe":
			agentType = config.AgentTypeCodex
		case program == "opencode" || program == "opencode.exe":
			agentType = config.AgentTypeOpenCode
		case program == "agy" || program == "agy.exe" || config.IsGrokCommand(ov.Command):
			agentType = config.AgentTypeGeneric
		}
	}
	noBracketedPaste = config.DefaultNoBracketedPaste(agentType) || ov.NoBracketedPaste
	submitKey = config.DefaultSubmitKey(agentType)
	if ov.SubmitKey != "" {
		submitKey = ov.SubmitKey
	}
	return agentType, noBracketedPaste, submitKey
}
