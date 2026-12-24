package tui

import "github.com/nmelo/initech/internal/config"

// The engines a pane's seat can run, as the pane list and initech status
// --json name them. agent_type cannot say it: Grok and Antigravity are both
// "generic" there.
const (
	EngineClaude   = "claude"
	EngineCodex    = "codex"
	EngineOpenCode = "opencode"
	EngineGrok     = "grok"
	EngineAgy      = "agy"
)

// Engine is the engine the pane runs, "" when it is not known: a generic
// command that is none of these, which can be a wrapper around any of them.
// It is the rule that picks the pane's screen reader, never the screen's text.
func (p *Pane) Engine() string {
	switch p.agentReader() {
	case codexReader:
		return EngineCodex
	case grokReader:
		return EngineGrok
	case agyReader:
		return EngineAgy
	}
	switch config.NormalizeAgentType(p.agentType) {
	case config.AgentTypeClaudeCode:
		return EngineClaude
	case config.AgentTypeOpenCode:
		return EngineOpenCode
	}
	return ""
}

// KeepsClaudeTranscript reports whether a seat of engine can own a Claude Code
// transcript found by its folder. Only an engine known to be another cannot: a
// wrapper around Claude reads as not known, and keeps its conversation.
func KeepsClaudeTranscript(engine string) bool { return engine == "" || engine == EngineClaude }

// The names Codex's reader gives a command approval, and the question whether
// a tool of an MCP server may run.
const (
	codexApproval     = "command approval"
	codexToolApproval = "tool approval"
)

// agentBanner is the banner of the dialog a Codex or Antigravity reader found,
// "" for none. Claude Code's own shapes are bannerKind's, Grok's grokStatus's.
func agentBanner(f agentFrame) string {
	switch {
	case !f.dialog:
		return ""
	case f.dialogName == agentFolderTrust, f.dialogName == codexHooksReview:
		return bannerTrust
	case f.dialogName == codexApproval, f.dialogName == codexToolApproval:
		return bannerPermission
	}
	return bannerPicker
}
