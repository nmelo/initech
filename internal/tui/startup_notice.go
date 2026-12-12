package tui

import (
	"slices"
	"strings"
	"sync"

	"github.com/nmelo/initech/internal/config"
)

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
	// Super can follow the first qualifying launch in the plan. Sending
	// even an advisory would wake a pane that should stay parked.
	var note string
	superParked := false
	for i, agent := range agents {
		if plan[i] == spawnParked {
			if agent.Name == superPaneName {
				superParked = true
			}
		} else if note == "" {
			note = BackgroundSessionNotice(agent.AgentType, agent.Command)
		}
	}
	if note == "" {
		return
	}
	t.startupLine(note, superParked)
}

func (t *TUI) startupLine(note string, superParked bool) {
	if superParked {
		LogInfo("initech-line", "super parked at startup", "line", note)
		return
	}
	t.sendInitechLine(note)
}

// A message may beat the stagger to a seat. Track the original parked
// objects, so the winner reports once and a later suspension is independent.
type codexStartup struct {
	mu               sync.Mutex
	pending          map[*Pane]bool
	fresh, uncertain []string
	superParked      bool
}

// Register the whole plan before starting a single lookup. Direct Codex
// commands in the first batch use the same off-main path as later slots.
func (t *TUI) startPlannedPanes(initial []*Pane, plan []spawnMode) {
	var immediate, staggered []*Pane
	parked := 0
	for i, p := range initial {
		switch plan[i] {
		case spawnLive:
			continue
		case spawnParked:
			parked++
			if p.name == superPaneName {
				t.codexStarts.superParked = true
			}
			continue
		case spawnCodexNow:
			immediate = append(immediate, p)
		case spawnStaggered:
			staggered = append(staggered, p)
		}
		if plainCodex(p.cfg) {
			if t.codexStarts.pending == nil {
				t.codexStarts.pending = make(map[*Pane]bool)
			}
			t.codexStarts.pending[p] = true
		}
	}
	if parked > 0 || len(staggered) > 0 {
		LogInfo("pane", "launch plan", "live", len(initial)-parked-len(staggered), "staggered", len(staggered), "parked", parked)
	}
	for _, p := range immediate {
		t.safeGo(func() { t.bootCodex(p) })
	}
	if len(staggered) > 0 {
		t.safeGo(func() { t.staggerStartPanes(staggered) })
	}
}

func (t *TUI) bootCodex(p *Pane) {
	if err := t.resumePane(p, "startup stagger"); err != nil {
		LogWarn("resource", "Codex start failed", "agent", p.name, "err", err)
		if !isAtCeiling(err) {
			t.noticeWakeFailed(p.name, err)
		}
	}
	// Admission refusal, removal or a failed exec has no live conversation
	// to report. Retire the slot even when there was no successful swap.
	t.finishCodexStart(p, nil)
}

// finishCodexStart consumes a startup outcome. A later wake instead owes
// the normal individual notice. Only the last completion sends the summary.
func (t *TUI) finishCodexStart(p *Pane, notice *codexNotice) bool {
	b := &t.codexStarts
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.pending[p] {
		return false
	}
	delete(b.pending, p)
	if notice != nil {
		if notice.reason == "" {
			b.uncertain = append(b.uncertain, p.name)
		} else {
			b.fresh = append(b.fresh, p.name)
		}
	}
	if len(b.pending) != 0 {
		return true
	}
	var parts []string
	if len(b.fresh) > 0 {
		slices.Sort(b.fresh)
		parts = append(parts, "Codex started new sessions for "+strings.Join(b.fresh, ", ")+". Re-dispatch their work.")
	}
	if len(b.uncertain) > 0 {
		slices.Sort(b.uncertain)
		parts = append(parts, "Could not confirm continuation for "+strings.Join(b.uncertain, ", ")+". Check with initech peek.")
	}
	if len(parts) > 0 {
		t.startupLine(strings.Join(parts, " "), b.superParked)
	}
	return true
}

// windowCopyNotice runs once after the logger opens. Only the log receives
// the system error. The line sent to a pane is fixed text.
func windowCopyNotice(err error) string {
	if err == nil {
		return ""
	}
	const note = "this window runs from the installed file; restart it right after an upgrade"
	LogWarn("window-copy", note, "err", err)
	return note
}

// A viewer has no local panes. Send through its connection to window 1.
func sendViewerCopyNotice(panes []PaneView, note string) {
	for _, pv := range panes {
		if p, ok := pv.(*RemotePane); ok && p.Name() == superPaneName {
			p.SendTextFrom("[from "+initechSender+"] "+note, true, sendOrigin{From: initechSender})
			return
		}
	}
}

func (t *TUI) sendWindowCopyNotice(note string) {
	if note != "" && t.hasLocalPane(superPaneName) {
		t.sendInitechLine(note)
	}
}

func (d *Daemon) sendWindowCopyNotice(note string) {
	if note != "" {
		if p := d.findPane(superPaneName); p != nil {
			go initechSend(p, "[from "+initechSender+"] "+note, sendOrigin{From: initechSender})
		}
	}
}
