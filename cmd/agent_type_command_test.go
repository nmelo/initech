package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nmelo/initech/internal/config"
)

func TestGrokLaunch(t *testing.T) {
	t.Setenv("INITECH_MOCK_AGENT", "")
	root := t.TempDir()
	for _, tc := range []struct {
		command        []string
		explicit, want string
	}{
		{[]string{"grok", "--continue"}, "", "generic"},
		{[]string{"env", "BEADS_DIR=../board", "LANG=C", filepath.Join("bin", "grok.exe")}, "", "generic"},
		{[]string{"grok"}, "claude-code", "claude-code"},
		{[]string{"env", "X=y", "grok"}, "opencode", "opencode"},
		{[]string{"grokker"}, "", "claude-code"},
		{[]string{"other", "grok"}, "", "claude-code"},
	} {
		ov := config.RoleOverride{Dir: root, Command: tc.command, AgentType: tc.explicit}
		project := &config.Project{Root: root, RoleOverrides: map[string]config.RoleOverride{"seat": ov}}
		cfg, err := buildAgentPaneConfig("seat", project)
		if err != nil || cfg.AgentType != tc.want || !slices.Equal(cfg.Command, tc.command) {
			t.Errorf("%q (explicit %q): type %q command %q error %v, want %q with original command", tc.command, tc.explicit, cfg.AgentType, cfg.Command, err, tc.want)
		}
	}
}

func TestCommandOnlyAgentUsesItsExecutable(t *testing.T) {
	for _, tc := range []struct{ program, explicit, want string }{
		{"codex", "", "codex"}, {"agy", "", "generic"}, {"custom", "", "claude-code"},
		{"agy", "opencode", "opencode"},
		{"opencode", "", "opencode"}, {"opencode.exe", "", "opencode"},
		{"opencode", "generic", "generic"}, {"my-opencode", "", "claude-code"},
	} {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "seat"), 0700); err != nil {
			t.Fatal(err)
		}
		project := &config.Project{Root: root, RoleOverrides: map[string]config.RoleOverride{"seat": {Command: []string{filepath.Join("bin", tc.program)}, AgentType: tc.explicit}}}
		cfg, err := buildAgentPaneConfig("seat", project)
		if err != nil || cfg.AgentType != tc.want {
			t.Errorf("%s (%s): type %q error %v; want %q", tc.program, tc.explicit, cfg.AgentType, err, tc.want)
		}
	}
}
