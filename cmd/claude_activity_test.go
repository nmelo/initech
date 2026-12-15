package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nmelo/initech/internal/config"
)

func TestBuildAgentPaneConfig_ActivityForUnknownCommands(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "seat"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("INITECH_MOCK_AGENT", "")
	for _, tc := range []struct {
		argv []string
		kind string
		want bool
	}{
		{[]string{"sh", "-c", "read line"}, "", true},
		{[]string{"env", "codex"}, "", true},
		{[]string{"/opt/bin/wrapper"}, "claude-code", false},
		{[]string{"env", "A=B", "/bin/claude"}, "", false},
		{[]string{"claude.exe"}, "", false},
		{[]string{"codex"}, "", false},
		{[]string{"opencode"}, "", false},
	} {
		p := &config.Project{Root: root, RoleOverrides: map[string]config.RoleOverride{"seat": {Command: tc.argv, AgentType: tc.kind}}}
		c, err := buildAgentPaneConfig("seat", p)
		if err != nil {
			t.Fatal(err)
		}
		if c.OutputActivity != tc.want {
			t.Errorf("%v type %q: output activity=%t, want %t", tc.argv, tc.kind, c.OutputActivity, tc.want)
		}
	}
}
