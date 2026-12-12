package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/config"
	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/spf13/cobra"
)

func useLeadWorkspace(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	chdirTemp(t, dir)
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", filepath.Join(dir, "unused.sock"))
}

func TestInvalidLeadExit(t *testing.T) {
	useLeadWorkspace(t)
	orig := refreshStableCopy
	refreshStableCopy = func() {}
	t.Cleanup(func() { refreshStableCopy = orig })
	const data = "project: demo\nroot: .\nroles: [eng1]\nleads: {eng1: absent}\n"
	if err := os.WriteFile("initech.yaml", []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{Use: "initech", RunE: runTUI}
	cmd.SetArgs([]string{})
	defer stubExecuteRoot(t, cmd.Execute)()
	var code int
	defer stubExitRoot(t, func(n int) { code = n })()
	restore, stderr := captureStderr(t)
	Execute()
	restore()
	got := stderr.String()
	if code != 1 || strings.Count(got, "\n") != 1 || !strings.Contains(got, "leads") ||
		!strings.Contains(got, "eng1") || !strings.Contains(got, "absent") || !strings.Contains(got, "remove the entry") {
		t.Fatalf("exit %d, stderr %q, want exit 1 and one line naming the bad entry", code, got)
	}
}

const leadRoster = `project: demo
root: .
roles:
  - super
  - eng1
  - eng2
  - lead1
token: 'fixture'   # keep the original quoting
# Crew assignments
leads:
  eng1: lead1
  lead1: super
  eng2: super  # unaffected
`

func checkLeadRosterEdit(t *testing.T, run func(*cobra.Command, []string) error, role, want string) {
	t.Helper()
	useLeadWorkspace(t)
	if err := os.WriteFile("initech.yaml", []byte(leadRoster), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.SetOut(io.Discard)
	if err := run(cmd, []string{role}); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load("initech.yaml"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("initech.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatal("roster edit changed bytes outside the intended role and lead entries")
	}
}

func TestAddAgentKeepsLeads(t *testing.T) {
	orig := newAddAgentRunner
	newAddAgentRunner = func() iexec.Runner { return &iexec.FakeRunner{} }
	t.Cleanup(func() { newAddAgentRunner = orig })
	want := strings.Replace(leadRoster, "  - lead1\n", "  - lead1\n  - pm\n", 1)
	checkLeadRosterEdit(t, runAddAgent, "pm", want)
}

func TestDeleteAgentLeadReferences(t *testing.T) {
	want := strings.NewReplacer("  - lead1\n", "", "  eng1: lead1\n", "", "  lead1: super\n", "").Replace(leadRoster)
	checkLeadRosterEdit(t, runDeleteAgent, "lead1", want)
}
