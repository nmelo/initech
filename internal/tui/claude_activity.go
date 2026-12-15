package tui

import (
	"strings"
	"time"
	"unicode/utf8"
)

const activityByClaudeTurn = "claude-turn"

// The journal worker owns the turn. A tool result, an assistant chunk
// without a stop reason or a fresh user message keeps the turn open.
// Only the main conversation can end it.
type claudeTurn uint8

const (
	turnUnknown claudeTurn = iota
	turnWorking
	turnEnded
)

func (turn claudeTurn) observe(entries []JournalEntry, started time.Time) claudeTurn {
	for _, e := range entries {
		if e.Sidechain || (!e.Timestamp.IsZero() && e.Timestamp.Before(started)) {
			continue
		}
		switch e.Type {
		case "user", "tool_use", "tool_result":
			turn = turnWorking
		case "assistant":
			turn = turnWorking
			if e.StopReason == "end_turn" && !e.Timestamp.Before(started) {
				turn = turnEnded
			}
		case "system":
			if e.Subtype == "compact_boundary" {
				turn = turnUnknown
			}
		}
	}
	return turn
}

type claudeScreenStateKind uint8

const (
	screenUnknown claudeScreenStateKind = iota
	screenWorking
	screenResting
)

// A prompt also appears during work. Check the controls below it and
// the spinner immediately above it. Earlier turns and the draft can
// themselves quote both. Claude keeps a star on its finished summary.
func readClaudeActivity(rows []string) claudeScreenStateKind {
	top, bottom, ok := lowestComposerFrame(rows)
	if !ok {
		return screenUnknown
	}
	interrupt := func(line string) bool {
		_, hint, found := strings.Cut(line, "esc to")
		if !found {
			return false
		}
		hint = strings.TrimSpace(hint)
		return strings.HasPrefix(hint, "interrupt") || strings.HasPrefix("interrupt", strings.TrimRight(hint, "…. "))
	}
	for _, line := range rows[bottom+1:] {
		if interrupt(line) {
			return screenWorking
		}
	}
	for i := top - 1; i >= 0; i-- {
		line := strings.TrimSpace(rows[i])
		if line == "" {
			continue
		}
		first, _ := utf8.DecodeRuneInString(line)
		if interrupt(line) || (strings.ContainsRune("·✢✳✶✻✽", first) && strings.Contains(line, "…") && !strings.Contains(line, " · done ")) {
			return screenWorking
		}
		break
	}
	return screenResting
}

// Only updateActivity uses this cache. readLoop increments writes after
// applying each PTY chunk. A failed lock attempt must be retried, never
// stored as the reading of a frame we did not see.
type claudeFrameCache struct {
	writes uint64
	state  claudeScreenStateKind
	valid  bool
}

func (p *Pane) claudeScreenState() claudeScreenStateKind {
	gen := p.writes.Load()
	if p.claudeFrame.valid && p.claudeFrame.writes == gen {
		return p.claudeFrame.state
	}
	rows, ok := tryScreenRows(p)
	if !ok {
		return screenUnknown
	}
	state := readClaudeActivity(rows)
	p.claudeFrame = claudeFrameCache{writes: gen, state: state, valid: true}
	return state
}

// Called under mu. Receipt or typing can precede both the spinner and
// the next 500ms journal poll. Neither can turn a working pane idle.
func (p *Pane) claudeActivity(screen claudeScreenStateKind, now time.Time) ActivityState {
	missing := p.turn == turnUnknown || screen == screenUnknown
	if !missing {
		p.evidenceMissingSince = time.Time{}
	} else if p.evidenceMissingSince.IsZero() {
		p.evidenceMissingSince = now
	}
	if p.turn != turnEnded || screen != screenResting {
		return StateRunning
	}
	if now.Sub(p.lastMessageReceived) < ptyIdleTimeout {
		return StateRunning
	}
	if age, ok := p.sinceOperatorKey(now); ok && age < ptyIdleTimeout {
		return StateRunning
	}
	return StateIdle
}

func (p *Pane) activityWarning(now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.activity == StateRunning && !p.evidenceMissingSince.IsZero() && now.Sub(p.evidenceMissingSince) >= time.Minute {
		return "activity evidence missing for 1m"
	}
	return ""
}
