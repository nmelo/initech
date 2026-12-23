package tui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// ini-r0q.1 AC2: the detailed pane list names each pane's newest session
// transcript, the file its journal reads, for a stopped pane too; a pane
// whose session folder is empty or missing names none.
func TestFillPaneDetail_NamesThePanesNewestTranscript(t *testing.T) {
	dir := t.TempDir()
	old, cur := filepath.Join(dir, "old.jsonl"), filepath.Join(dir, "cur.jsonl")
	os.WriteFile(old, []byte("{}\n"), 0o600)
	os.WriteFile(cur, []byte("{}\n"), 0o600)
	os.Mkdir(filepath.Join(dir, "subagents"), 0o700)
	past := time.Now().Add(-time.Hour)
	os.Chtimes(old, past, past)

	info := PaneInfo{Name: "eng1", Alive: false}
	fillPaneDetail(&info, &Pane{name: "eng1", jsonlDir: dir})
	if info.SessionFile != cur {
		t.Errorf("session_file = %q, want the newest %q", info.SessionFile, cur)
	}

	for name, d := range map[string]string{"empty folder": t.TempDir(), "no folder": filepath.Join(dir, "none")} {
		info := PaneInfo{Name: "eng2"}
		fillPaneDetail(&info, &Pane{name: "eng2", jsonlDir: d})
		if info.SessionFile != "" {
			t.Errorf("%s: session_file = %q, want none", name, info.SessionFile)
		}
	}
}

// A seat of another engine is never given a Claude conversation, though one
// lies in the folder of transcripts its own folder maps to: a Claude seat ran
// there once, and the app and initech last showed it as this seat's (ini-k5he).
func TestFillPaneDetail_AnotherEnginesSeatIsNotGivenAClaudeTranscript(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "claude.jsonl")
	if err := os.WriteFile(old, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		engine, agentType string
		command           []string
		want              string
	}{
		{"claude", config.AgentTypeClaudeCode, []string{"claude"}, old},
		{"codex", config.AgentTypeCodex, []string{"codex"}, ""},
		{"opencode", config.AgentTypeOpenCode, []string{"opencode"}, ""},
		{"grok", config.AgentTypeGeneric, []string{"grok"}, ""},
		{"agy", config.AgentTypeGeneric, []string{"agy"}, ""},
		{"", config.AgentTypeGeneric, []string{"my-claude"}, old}, // not known: it can be a wrapper around Claude
	} {
		info := PaneInfo{Name: "eng1"}
		fillPaneDetail(&info, &Pane{name: "eng1", agentType: c.agentType, cfg: PaneConfig{Command: c.command}, jsonlDir: dir})
		if info.SessionFile != c.want || info.Engine != c.engine {
			t.Errorf("a %q seat: session_file %q, engine %q; want %q", c.engine, info.SessionFile, info.Engine, c.want)
		}
	}
}
