// Package config owns the initech.yaml schema. It reads, parses, validates,
// and exposes the Project type that all other packages consume.
//
// Config discovery order: explicit --config flag, ./initech.yaml in the
// current directory, then walk upward to find initech.yaml (like .git
// discovery). The first match wins.
//
// This package does not know about git, scaffold, or roles. It only knows
// how to turn a YAML file into a validated Go struct.
package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// roleNameRe restricts role names to letters, digits, hyphens, and underscores.
// Spaces, slashes, dots, and all other characters break IPC target parsing,
// filesystem paths, and CLI argument splitting.
var roleNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// peerNameRe restricts peer names to letters, digits, and hyphens. No colons
// (colon is the host:agent separator in cross-machine addressing), no
// underscores (distinguish from role names at a glance).
var peerNameRe = regexp.MustCompile(`^[a-zA-Z0-9-]+$`)

// ValidPeerName reports whether name is a well-formed peer identity. This is
// the canonical check — Validate applies the same regex to peer_name — and is
// exported so other packages that build filesystem paths or wire identifiers
// from a peer identity validate identically instead of inventing a second,
// drifting rule. Rejecting dots, slashes, and colons also makes any name that
// passes safe to embed in a filename (ini-9ka.3's per-window layout files).
func ValidPeerName(name string) bool {
	return peerNameRe.MatchString(name)
}

// Project is the top-level config read from initech.yaml.
type Project struct {
	Name     string         `yaml:"project"`
	Root     string         `yaml:"root"`
	Repos    []Repo         `yaml:"repos,omitempty"`
	Beads    BeadsConfig    `yaml:"beads,omitempty"`
	Resource ResourceConfig `yaml:"resource,omitempty"`
	// Numbers are the thresholds of the rig's numbers; a crossing sends super
	// one line. Absent, nothing is ever sent.
	Numbers NumbersConfig `yaml:"numbers,omitempty"`
	// ProductRepo is a path to a local clone of the rig's product repo,
	// absolute or relative to Root. When set, the rig numbers read its main
	// instead of the first repo's. Top level on purpose: the top level is not
	// strict, so an older initech loads a file that carries it, where a key
	// inside a block with its own parser (numbers:) would fail its load.
	ProductRepo string   `yaml:"product_repo,omitempty"`
	Roles       []string `yaml:"roles"`
	// Leads maps a local agent to its direct lead. An absent entry leaves
	// the agent reporting to super. Older readers ignore this top-level key.
	Leads map[string]string `yaml:"leads,omitempty"`

	// TechStack, BuildCmd and TestCmd fill the {{tech_stack}}, {{build_cmd}}
	// and {{test_cmd}} placeholders in every role's CLAUDE.md. Before ini-rg12
	// the ONLY source for these was a per-role role_overrides block, so a
	// project that never wrote one scaffolded literal "{{tech_stack}}" into
	// every agent's instructions. These are the project-wide answer; a
	// role_overrides entry still wins for a single agent. Left empty, the
	// scaffold writes text saying so and naming these keys — it never writes
	// the placeholder, and never guesses a stack.
	TechStack string `yaml:"tech_stack,omitempty"`
	BuildCmd  string `yaml:"build_cmd,omitempty"`
	TestCmd   string `yaml:"test_cmd,omitempty"`

	ClaudeCommand []string                `yaml:"claude_command,omitempty"`
	ClaudeArgs    []string                `yaml:"claude_args,omitempty"`
	RoleOverrides map[string]RoleOverride `yaml:"role_overrides,omitempty"`

	// LayoutPresets maps the Alt/Option 1–5 layout shortcut slots ("1".."5")
	// to layout specs ("CxR" grid, or keyword focus/live/main). Raw strings
	// only — the tui package parses, validates, and default-fills each slot at
	// startup so a typo never blocks load (a bad slot falls back to its
	// built-in default with a warning). Absent map = all built-in defaults.
	LayoutPresets map[string]string `yaml:"layout_presets,omitempty"`

	// RunningPaneTint sets the background tint color for running panes as a hex
	// string ("#rrggbb"), or "none"/"off" to disable the tint. Raw string only
	// — the tui package parses it at startup; an invalid value falls back to the
	// built-in subtler default with a warning (never blocks load). Empty =
	// default tint.
	RunningPaneTint string `yaml:"running_pane_tint,omitempty"`

	// RecordDir turns on PTY recording (ini-pqdy.2): every local pane's
	// output, with timing and size changes, is written under this directory,
	// one folder per session. Empty = off. The --record flag overrides it. A
	// leading ~/ is the user's home.
	RecordDir string `yaml:"record_dir,omitempty"`

	// DispatchContextWarnPercent turns on the high-context reminder: when
	// initech assign or initech bead --agent gives a new bead to an agent whose
	// context is at or above this percent, initech sends the dispatcher one
	// line saying so. 0 or absent = off.
	DispatchContextWarnPercent WarnPercent `yaml:"dispatch_context_warn_percent,omitempty"`

	IdleWithBeadThreshold *int `yaml:"idle_with_bead_threshold,omitempty"` // Seconds of silence before idle-with-bead fires. nil = 60, 0 = disabled.

	// Telemetry turns the daily anonymous usage ping on or off (ini-62tn).
	// nil (key absent) = on, false = off. Read it through IsTelemetryEnabled.
	Telemetry *bool `yaml:"telemetry,omitempty"`

	// Typing hold: an agent message to a pane the operator is typing in waits
	// for a quiet gap. Raw nodes so a malformed value falls back with a
	// warning instead of failing the load; read them through TypingHold.
	TypingHoldQuietS *RawSeconds `yaml:"typing_hold_quiet_s,omitempty"`
	TypingHoldMaxS   *RawSeconds `yaml:"typing_hold_max_s,omitempty"`

	// Attention configures the needs-input surface: the top-left list of agents
	// blocked on the operator, and the chime that announces them (ini-2x8).
	Attention AttentionConfig `yaml:"attention,omitempty"`

	// Cross-machine coordination fields.
	PeerName string            `yaml:"peer_name,omitempty"` // This instance's identity (e.g., "workbench").
	Mode     string            `yaml:"mode,omitempty"`      // "" (default TUI) or "headless" (daemon).
	Listen   string            `yaml:"listen,omitempty"`    // TCP listen addr for headless mode. Defaults to 127.0.0.1 if only port given (e.g., ":7391" becomes "127.0.0.1:7391"). Use "0.0.0.0:port" to bind all interfaces.
	Token    string            `yaml:"token,omitempty"`     // Shared auth token.
	Remotes  map[string]Remote `yaml:"remotes,omitempty"`   // Named remote peers.

	// WindowListen is the multi-monitor gate (ini-9ka.2). When non-empty,
	// window 1's TUI additionally serves the pane-stream protocol on this
	// address so secondary windows can attach (`initech --window N`). When
	// EMPTY -- the default, and the only state a single-window fleet is ever
	// in -- no listener starts and nothing new is created, so a single-window
	// session runs today's code path exactly. That is what makes the epic's
	// "single-window users see zero change" claim structural rather than an
	// empirical diff that happens to come out clean. Same ":port" -> loopback
	// normalization as Listen.
	WindowListen string `yaml:"window_listen,omitempty"`
}

// GetIdleWithBeadThreshold returns the idle-with-bead notification threshold
// in seconds. Defaults to 60 when nil (field absent from yaml). Returns 0 to
// disable idle-with-bead notifications entirely.
func (p *Project) GetIdleWithBeadThreshold() int {
	if p.IdleWithBeadThreshold == nil {
		return 60
	}
	return *p.IdleWithBeadThreshold
}

// IsTelemetryEnabled reports whether initech.yaml allows the usage ping.
// True when the telemetry key is absent; DO_NOT_TRACK is checked by the
// caller (usage.Enabled), not here.
func (p *Project) IsTelemetryEnabled() bool {
	return p.Telemetry == nil || *p.Telemetry
}

// Remote describes a remote initech peer for cross-machine coordination.
type Remote struct {
	Addr  string   `yaml:"addr"`            // host:port of the remote peer.
	Token string   `yaml:"token,omitempty"` // Auth token for this remote (overrides project-level token).
	Roles []string `yaml:"roles,omitempty"` // Roles to push to this remote daemon (zero-config remote).
	Root  string   `yaml:"root,omitempty"`  // Workspace base path on remote. Default "/opt/initech/<project>".
}

// EffectiveRoot returns the workspace base path on the remote, defaulting to
// "/opt/initech/<project>" when Root is empty.
func (r Remote) EffectiveRoot(projectName string) string {
	if r.Root != "" {
		return r.Root
	}
	return "/opt/initech/" + projectName
}

// Repo is a code repository that agents get as a git submodule.
type Repo struct {
	URL  string `yaml:"url"`
	Name string `yaml:"name"`
}

// BeadsConfig holds beads issue tracker settings.
type BeadsConfig struct {
	Enabled *bool  `yaml:"enabled,omitempty"` // nil = legacy (treat as enabled), false = disabled
	Prefix  string `yaml:"prefix,omitempty"`
	// StuckAfter is how long a bead may sit before it reads stuck. Absent is
	// one hour; read it through Value.
	StuckAfter StuckAfter `yaml:"stuck_after,omitempty"`
	// IdleAfter is how long an in_progress bead's owner pane may sit idle
	// before the bead reads idle-owner. Absent is 20 minutes; read it through
	// IdleValue.
	IdleAfter IdleAfter `yaml:"idle_after,omitempty"`
}

// IsEnabled returns whether beads integration is active. Nil (legacy configs
// without the field) is treated as enabled for backwards compatibility.
func (b BeadsConfig) IsEnabled() bool {
	return b.Enabled == nil || *b.Enabled
}

// ResourceConfig holds resource management settings. When AutoSuspend is true,
// the TUI runs a memory monitor and can auto-suspend/resume agents under
// memory pressure. When absent or false, all resource management is dormant.
// AttentionConfig configures the attention system (ini-2x8).
type AttentionConfig struct {
	// Sound selects the audible surface: "bell" (default) writes a terminal BEL
	// when an agent starts waiting on the operator, "none" stays silent while
	// the list still renders.
	//
	// A file path is a RESERVED value, not v1 behaviour: an unrecognised value
	// falls back to the default rather than blocking load, so a config written
	// against a later version does not wedge this one.
	Sound string `yaml:"sound,omitempty"`

	// Hooks gates the consent-gated Notification hook tier (ini-2x8.4).
	// nil = UNSET, which triggers the one-time consent prompt; true/false is
	// the recorded answer and is never re-asked. A POINTER rather than a bool
	// precisely so "not yet asked" is distinguishable from "asked and
	// declined": with a plain bool those two states are identical, and the
	// operator who said No would be asked again on every start forever.
	Hooks *bool `yaml:"hooks,omitempty"`
}

// HooksAnswered reports whether the operator has already answered the consent
// prompt. Unanswered is the only state that may prompt.
func (a AttentionConfig) HooksAnswered() bool { return a.Hooks != nil }

// HooksGranted reports whether the hook tier is enabled. Unset counts as NOT
// granted -- the operator-decided default is No, so an unanswered prompt never
// installs anything.
func (a AttentionConfig) HooksGranted() bool { return a.Hooks != nil && *a.Hooks }

// AttentionSound normalises the configured sound to "bell" or "none".
// Anything unrecognised -- including the reserved custom-file value -- falls
// back to "bell", because the default-on audible surface failing OPEN is the
// safe direction: a silent attention system is the bug this feature exists to
// fix, while an unexpected bell is merely noticeable.
func (a AttentionConfig) AttentionSound() string {
	if a.Sound == "none" {
		return "none"
	}
	return "bell"
}

type ResourceConfig struct {
	AutoSuspend       bool `yaml:"auto_suspend,omitempty"`
	PressureThreshold int  `yaml:"pressure_threshold,omitempty"` // RSS percentage (0-100). Default: 85.
	// IdleSuspend puts an agent to sleep once it has been idle this long. It
	// needs no AutoSuspend and changes nothing about it.
	IdleSuspend IdleSuspend `yaml:"idle_suspend,omitempty"`
}

// DefaultPressureThreshold is the RSS percentage above which agents may be
// auto-suspended. Used when PressureThreshold is zero (unset).
const DefaultPressureThreshold = 85

const (
	// AgentTypeClaudeCode is the default agent type. Claude Code supports
	// bracketed paste, so it keeps the existing paste-based injection path.
	AgentTypeClaudeCode = "claude-code"
	// AgentTypeCodex uses typed injection and Enter submit by default.
	AgentTypeCodex = "codex"
	// AgentTypeOpenCode uses the same raw-input defaults and readiness handling
	// as Codex.
	AgentTypeOpenCode = "opencode"
	// AgentTypeGeneric is a non-Claude agent with conservative typed-input defaults.
	AgentTypeGeneric = "generic"
)

// RoleOverride lets a project customize per-role settings beyond catalog defaults.
type RoleOverride struct {
	TechStack        string   `yaml:"tech_stack,omitempty"`
	BuildCmd         string   `yaml:"build_cmd,omitempty"`
	TestCmd          string   `yaml:"test_cmd,omitempty"`
	Dir              string   `yaml:"dir,omitempty"`
	RepoName         string   `yaml:"repo_name,omitempty"`
	AgentType        string   `yaml:"agent_type,omitempty"` // "claude-code" (default), "codex", "opencode", or "generic".
	Command          []string `yaml:"command,omitempty"`    // Override the agent command entirely (e.g. ["codex"]).
	ClaudeArgs       []string `yaml:"claude_args,omitempty"`
	NoBracketedPaste bool     `yaml:"no_bracketed_paste,omitempty"` // When true, use the non-bracketed injection path.
	SubmitKey        string   `yaml:"submit_key,omitempty"`         // "enter" (default) or "ctrl+enter".
}

var envAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// commandBase skips env and leading assignments. Arguments never select a reader.
func commandBase(argv []string) string {
	if len(argv) > 0 && filepath.Base(argv[0]) == "env" {
		argv = argv[1:]
	}
	for len(argv) > 0 && envAssignment.MatchString(argv[0]) {
		argv = argv[1:]
	}
	if len(argv) == 0 {
		return ""
	}
	return filepath.Base(argv[0])
}

// IsClaudeCommand recognises Claude Code, including env launches.
func IsClaudeCommand(argv []string) bool {
	base := commandBase(argv)
	return base == "claude" || base == "claude.exe"
}

// IsGrokCommand identifies Grok Build by its executable, including env launches.
func IsGrokCommand(argv []string) bool {
	base := commandBase(argv)
	return base == "grok" || base == "grok.exe"
}

// IsOpenCodeCommand identifies OpenCode by its executable, including env launches.
func IsOpenCodeCommand(argv []string) bool {
	base := commandBase(argv)
	return base == "opencode" || base == "opencode.exe"
}

// NormalizeAgentType returns the effective agent type, defaulting to
// claude-code when the config omits it.
func NormalizeAgentType(agentType string) string {
	if agentType == "" {
		return AgentTypeClaudeCode
	}
	return agentType
}

// ValidAgentType reports whether agentType is one of the supported config values.
func ValidAgentType(agentType string) bool {
	switch NormalizeAgentType(agentType) {
	case AgentTypeClaudeCode, AgentTypeCodex, AgentTypeOpenCode, AgentTypeGeneric:
		return true
	default:
		return false
	}
}

// IsCodexLikeAgentType reports whether agentType should use the Codex/OpenCode
// readiness and raw-send flow.
func IsCodexLikeAgentType(agentType string) bool {
	switch NormalizeAgentType(agentType) {
	case AgentTypeCodex, AgentTypeOpenCode:
		return true
	default:
		return false
	}
}

// DefaultNoBracketedPaste returns the agent-type default for text injection.
// Only Claude Code keeps bracketed paste enabled by default.
func DefaultNoBracketedPaste(agentType string) bool {
	switch NormalizeAgentType(agentType) {
	case AgentTypeClaudeCode:
		return false
	default:
		return true
	}
}

// DefaultSubmitKey returns the submit key implied by the agent type.
func DefaultSubmitKey(agentType string) string {
	switch NormalizeAgentType(agentType) {
	case AgentTypeCodex, AgentTypeOpenCode, AgentTypeGeneric:
		return "enter"
	default:
		return ""
	}
}

// Load reads, parses, and validates an initech.yaml file from the given path.
// It expands ~ in the root field to the user's home directory.
// If the config contains auth tokens and the file is group/world readable,
// a warning is printed to stderr.
func Load(path string) (*Project, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	var p Project
	if err := yaml.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if err := refuseRigCeiling(data); err != nil {
		return nil, err
	}

	p.Root = expandHome(p.Root)

	if err := Validate(&p); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	if p.ProductRepo != "" {
		if _, ok := p.ProductRepoDir(); !ok {
			fmt.Fprintf(configWarnings, "Warning: product_repo: %s is not a git clone; the rig's repo numbers read ? until it is fixed\n", p.productRepoPath())
		}
	}

	// Warn if config contains tokens and file is group/world readable.
	if hasTokens(&p) {
		if info, err := os.Stat(path); err == nil {
			if perm := info.Mode().Perm(); perm&0077 != 0 {
				fmt.Fprintf(os.Stderr, "Warning: %s contains auth tokens but has permissions %o (should be 0600). Fix with: chmod 600 %s\n", path, perm, path)
			}
		}
	}

	return &p, nil
}

// refuseRigCeiling fails a rig config that carries a top-level ceiling:
// key. The machine ceiling is the whole Mac's, set only in machine.yaml; a
// rig that could set it could raise it, which is the failure it exists to
// stop. The key is refused rather than ignored so the author learns where
// the ceiling lives.
func refuseRigCeiling(data []byte) error {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil // the typed parse above already judged the shape
	}
	top := doc.Content[0]
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value == "ceiling" {
			return fmt.Errorf("invalid config: ceiling: is the machine's, and a rig cannot set it: the machine ceiling lives in machine.yaml in the initech folder under your user config folder (~/Library/Application Support/initech/machine.yaml on macOS)")
		}
	}
	return nil
}

// configWarnings receives the load's warnings; stderr outside tests.
var configWarnings io.Writer = os.Stderr

// productRepoPath is product_repo resolved against the root, or "" when the
// key is absent.
func (p *Project) productRepoPath() string {
	if p == nil || p.ProductRepo == "" {
		return ""
	}
	dir := expandHome(p.ProductRepo)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(p.Root, dir)
	}
	return filepath.Clean(dir)
}

// ProductRepoDir is the product clone the rig numbers read, and whether there
// is one: product_repo set, naming a folder that holds .git (a directory, or
// a worktree's file). Checked on every call, so fixing the path is enough.
func (p *Project) ProductRepoDir() (string, bool) {
	dir := p.productRepoPath()
	if dir == "" {
		return "", false
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return dir, false
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return dir, false
	}
	return dir, true
}

// hasTokens returns true if the project config contains any auth tokens.
func hasTokens(p *Project) bool {
	if p.Token != "" {
		return true
	}
	for _, r := range p.Remotes {
		if r.Token != "" {
			return true
		}
	}
	return false
}

// Discover finds an initech.yaml file by walking upward from dir.
// Returns the absolute path to the config file, or an error if none is found.
func Discover(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}

	for {
		candidate := filepath.Join(dir, "initech.yaml")
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("initech.yaml not found (searched upward from %s)", dir)
		}
		dir = parent
	}
}

// Validate checks that the project config is internally consistent.
// Returns nil if valid, or an error describing the first problem found.
func Validate(p *Project) error {
	if p.Name == "" {
		return fmt.Errorf("project name is required")
	}
	if p.Root == "" {
		return fmt.Errorf("root path is required")
	}
	// A project must have something to do: local roles, remote peers, or both.
	// Empty roles are legal ONLY alongside remotes, which is the pure-viewer
	// case a secondary multi-monitor window runs in -- it renders another
	// window's agents and owns none itself (ini-9ka.1). The relaxation is
	// deliberately narrow: a config with no roles AND no remotes has nothing
	// to do and still fails here with the same message it always has, so an
	// operator who simply forgot their roles list gets the same diagnostic as
	// before rather than a session that starts and does nothing.
	if len(p.Roles) == 0 && len(p.Remotes) == 0 {
		return fmt.Errorf("at least one role is required")
	}

	roleSet := make(map[string]bool, len(p.Roles))
	for _, r := range p.Roles {
		if r == "" {
			return fmt.Errorf("role name must not be empty")
		}
		if !roleNameRe.MatchString(r) {
			return fmt.Errorf("invalid role name %q: must contain only letters, digits, hyphens, or underscores", r)
		}
		if roleSet[r] {
			return fmt.Errorf("duplicate role: %s", r)
		}
		roleSet[r] = true
	}

	for agent, lead := range p.Leads {
		if !roleSet[agent] || !roleSet[lead] {
			return fmt.Errorf("leads[%q] = %q: use two names from local roles or remove the entry", agent, lead)
		}
		if agent == lead {
			return fmt.Errorf("leads[%q] = %q: an agent cannot lead itself. Choose another lead or remove the entry", agent, lead)
		}
	}

	for name, ov := range p.RoleOverrides {
		if !roleSet[name] {
			return fmt.Errorf("role_override %q is not in roles list", name)
		}
		if !ValidAgentType(ov.AgentType) {
			return fmt.Errorf("role_override %q has invalid agent_type %q: must be %q, %q, %q, or %q", name, ov.AgentType, AgentTypeClaudeCode, AgentTypeCodex, AgentTypeOpenCode, AgentTypeGeneric)
		}
		if ov.SubmitKey != "" && ov.SubmitKey != "enter" && ov.SubmitKey != "ctrl+enter" {
			return fmt.Errorf("role_override %q has invalid submit_key %q: must be \"enter\" or \"ctrl+enter\"", name, ov.SubmitKey)
		}
	}

	// Cross-machine coordination validation.
	if p.Mode != "" && p.Mode != "headless" {
		return fmt.Errorf("invalid mode %q: must be \"\" or \"headless\"", p.Mode)
	}
	if p.Mode == "headless" {
		if p.Listen == "" {
			return fmt.Errorf("listen address is required in headless mode")
		}
		if p.PeerName == "" {
			return fmt.Errorf("peer_name is required in headless mode")
		}
		if p.Token == "" {
			return fmt.Errorf("token is required in headless mode (unauthenticated daemon exposes all agent PTYs)")
		}
	}
	// Normalize listen address: ":port" binds all interfaces which is a
	// security risk. Default to loopback (127.0.0.1) when only a port is given.
	if p.Listen != "" && p.Listen[0] == ':' {
		p.Listen = "127.0.0.1" + p.Listen
	}
	// Same normalization for the multi-window listener (ini-9ka.2). Secondary
	// windows are local terminals on the same machine, so defaulting a bare
	// ":port" to loopback matters more here than for Listen: binding all
	// interfaces would expose every agent PTY to the network for a feature
	// that never needs to leave the host.
	if p.WindowListen != "" && p.WindowListen[0] == ':' {
		p.WindowListen = "127.0.0.1" + p.WindowListen
	}
	if p.PeerName != "" && !peerNameRe.MatchString(p.PeerName) {
		return fmt.Errorf("invalid peer_name %q: must contain only letters, digits, or hyphens (no colons)", p.PeerName)
	}
	// Track which remote owns each pushed role, to detect ambiguous overlaps.
	roleOwner := make(map[string]string)
	for name, remote := range p.Remotes {
		if remote.Addr == "" {
			return fmt.Errorf("remote %q has empty addr", name)
		}
		for _, r := range remote.Roles {
			if r == "" {
				return fmt.Errorf("remote %q has empty role name", name)
			}
			if !roleNameRe.MatchString(r) {
				return fmt.Errorf("remote %q has invalid role name %q: must contain only letters, digits, hyphens, or underscores", name, r)
			}
			if prev, ok := roleOwner[r]; ok && prev != name {
				fmt.Fprintf(os.Stderr, "Warning: role %q appears in remotes.%s.roles and remotes.%s.roles. Push will be ambiguous; only one daemon will own this role.\n", r, prev, name)
			}
			roleOwner[r] = name
		}
	}

	return nil
}

// Write saves p to path. A new file is written whole, owner-only (0600: it
// can hold auth tokens). An existing file is edited in place: only the keys
// whose values differ from what the file holds now change, and every other
// line (comments, blank lines, key order, keys initech does not know) stays
// as it was; see yamledit.go. A file that does not parse, or an edit that
// cannot be made safely, is refused and the file is left untouched. The
// file's mode is kept, except that group and world bits are always cleared.
//
// A caller that has held p across a prompt or a long step should use Update,
// which re-reads the file first, so it never reverts a change made meanwhile.
func Write(path string, p *Project) error {
	return withConfigLock(path, func(target string) error {
		src, err := os.ReadFile(target)
		if os.IsNotExist(err) {
			data, err := yaml.Marshal(p)
			if err != nil {
				return fmt.Errorf("marshal config: %w", err)
			}
			return replaceFile(target, []byte(addYAMLComments(string(data))), 0o600)
		}
		if err != nil {
			return fmt.Errorf("read config: %w", err)
		}
		return writeEdited(target, src, p)
	})
}

// addYAMLComments injects helpful comments after specific fields in the
// marshaled YAML. Go's yaml.Marshal doesn't support comments natively.
func addYAMLComments(yamlStr string) string {
	lines := strings.Split(yamlStr, "\n")
	var result []string
	for _, line := range lines {
		result = append(result, line)
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "listen:") {
			result = append(result, "# use 0.0.0.0:PORT to accept remote connections (default: localhost only)")
		}
	}
	return strings.Join(result, "\n")
}

func expandHome(path string) string {
	if !strings.HasPrefix(path, "~") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[1:])
}

// WarnPercent is a whole percent from 0 to 100, 0 meaning off. Any other
// value fails the config load with one line naming the key and the value.
type WarnPercent int

// UnmarshalYAML takes only a whole number from 0 to 100.
func (w *WarnPercent) UnmarshalYAML(n *yaml.Node) error {
	bad := fmt.Errorf("dispatch_context_warn_percent: %q is not a whole number from 0 to 100 (0 is off)", n.Value)
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" {
		return bad
	}
	v, err := strconv.Atoi(n.Value)
	if err != nil || v < 0 || v > 100 {
		return bad
	}
	*w = WarnPercent(v)
	return nil
}
