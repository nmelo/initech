package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// ini-k5he, the root: a pane is started with a folder of Claude transcripts
// only when its seat can own one. Another engine's seat in a folder where a
// Claude seat ran took that seat's conversation, session and bead events.
func TestNewPane_OnlyASeatThatCanBeClaudeGetsAClaudeFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("starts sh scripts")
	}
	bin := t.TempDir()
	for engine, c := range map[string]struct {
		agentType, program string
		folder             bool
	}{
		"claude":     {"", "claude", true},
		"a wrapper":  {config.AgentTypeGeneric, "my-claude", true},
		"codex":      {config.AgentTypeCodex, "codex", false},
		"opencode":   {config.AgentTypeOpenCode, "opencode", false},
		"grok build": {config.AgentTypeGeneric, "grok", false},
		"agy":        {config.AgentTypeGeneric, "agy", false},
	} {
		program := filepath.Join(bin, c.program)
		if err := os.WriteFile(program, []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		p, err := NewPane(PaneConfig{Name: "eng1", AgentType: c.agentType, Command: []string{program}, Dir: t.TempDir()}, 10, 40)
		if err != nil {
			t.Fatalf("%s: %v", engine, err)
		}
		if got := p.jsonlDir != ""; got != c.folder {
			t.Errorf("%s: a Claude folder %v, want %v", engine, got, c.folder)
		}
		p.Close()
	}
}

// Another engine's state is read from its own screen or its output, so it is
// the same with a Claude folder, as it was, and without one.
func TestUpdateActivity_AnotherEnginesStateDoesNotNeedAClaudeFolder(t *testing.T) {
	old := t.TempDir()
	if err := os.WriteFile(filepath.Join(old, "claude.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, agentType := range []string{config.AgentTypeCodex, config.AgentTypeOpenCode, config.AgentTypeGeneric} {
		for _, capture := range []string{"idle-frame.txt", "running-frame.txt"} {
			for _, silent := range []time.Duration{0, time.Minute} {
				state := func(dir string) ActivityState {
					p := codexPaneShowing(t, agentType, capture)
					p.jsonlDir, p.lastOutputTime = dir, time.Now().Add(-silent)
					p.updateActivity()
					return p.Activity()
				}
				if with, without := state(old), state(""); with != without {
					t.Errorf("%s, %s, silent for %v: %v with a Claude folder, %v without", agentType, capture, silent, with, without)
				}
			}
		}
	}
}

// Each dialog a Codex or Antigravity reader finds has a banner, so the app and
// super hear of it: an approval, of a command or of a server's tool, is a
// permission prompt; a dialog with no name of its own is still a question.
func TestAgentBanner_EveryDialogIsNamed(t *testing.T) {
	for name, want := range map[string]string{
		"command approval": bannerPermission,
		"tool approval":    bannerPermission,
		agentFolderTrust:   bannerTrust,
		"update picker":    bannerPicker,
		"":                 bannerPicker,
	} {
		if got := agentBanner(agentFrame{dialog: true, dialogName: name}); got != want {
			t.Errorf("dialog %q: banner %q, want %q", name, got, want)
		}
	}
	if got := agentBanner(agentFrame{box: true}); got != "" {
		t.Errorf("no dialog: banner %q, want none", got)
	}
}
