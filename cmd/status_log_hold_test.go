package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunStatus_LogHoldNamesTheServingRigsLogs(t *testing.T) {
	new(countingRigRun).install(t)
	noStatusFleetRead(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", filepath.Join(home, "dead.sock"))
	dir := filepath.Join(home, ".config", "initech")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "log-hold"), []byte("preserve records\nprivate detail"), 0600); err != nil {
		t.Fatal(err)
	}
	out := lg62Status(t, lg62Case{override: "other", project: map[string]any{"name": "other-rig"}}, func(root string) any {
		logs := filepath.Join(root, ".initech")
		if err := os.MkdirAll(logs, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(logs, "crash.log.1"), []byte("record"), 0600); err != nil {
			t.Fatal(err)
		}
		return root
	})
	if !strings.Contains(out, "Log hold ON") || !strings.Contains(out, "preserve records") || !strings.Contains(out, "6 bytes kept") || strings.Contains(out, "private detail") {
		t.Fatalf("status did not report the serving rig's log hold: %q", out)
	}
}
