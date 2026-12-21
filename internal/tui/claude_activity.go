package tui

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nmelo/initech/internal/config"
)

const activityByClaudeTurn = "claude-turn"

func (p *Pane) usesClaudeTurns() bool {
	return p.agentType == config.AgentTypeClaudeCode && !p.cfg.OutputActivity
}

// The journal worker owns the turn. A tool result, an assistant chunk
// without a stop reason or a fresh user message keeps the turn open.
// Only the main conversation can end it.
type claudeTurn uint8

const (
	turnUnknown claudeTurn = iota // not checked, incomplete or lost
	turnNone                      // checked, no current turn
	turnWorking
	turnEnded
)

func localCommandOutput(text string) bool {
	return strings.HasPrefix(text, "<local-command-stdout>") || strings.HasPrefix(text, "<local-command-stderr>")
}

// Fold in file order. Claude can write local command records after a
// compact boundary with timestamps from before it. A previous process
// can leave a completed turn, but cannot still have work in flight.
func (t *journalTail) observeTurn(entries []JournalEntry, started time.Time) {
	turn := t.turn
	for _, e := range entries {
		if e.Sidechain {
			continue
		}
		// A slash command starts potential work just like a skill. Only
		// its own immediate local result restores the preceding turn.
		prior := t.beforeCommand
		t.beforeCommand = turnUnknown
		if e.CompactSummary {
			continue
		}
		if e.localOutput || (e.Type == "user" && localCommandOutput(strings.TrimSpace(e.Content))) {
			if prior != turnUnknown {
				turn = prior
			}
			continue
		}
		switch e.Type {
		case "system":
			if e.Subtype == "compact_boundary" && e.CompactTrigger == "manual" {
				turn = turnEnded
			}
			continue
		case "user":
			text := strings.TrimSpace(e.Content)
			switch {
			case text == "[Request interrupted by user]" || text == "[Request interrupted by user for tool use]":
				turn = turnEnded
				continue
			case strings.HasPrefix(text, "<local-command-caveat>"),
				strings.HasPrefix(text, "<command-name>/clear</command-name>"),
				strings.HasPrefix(text, "<command-name>/compact</command-name>"):
				continue
			case strings.HasPrefix(text, "<command-name>"):
				t.beforeCommand = turn
			}
		case "assistant":
			if e.StopReason != "" && e.StopReason != "tool_use" {
				turn = turnEnded
				continue
			}
		case "tool_use", "tool_result":
		default:
			continue
		}
		turn = turnWorking
		if !e.Timestamp.IsZero() && e.Timestamp.Before(started) {
			turn = turnNone
		}
	}
	t.turn = turn
}

type claudeFrameState uint8

const (
	screenUnknown claudeFrameState = iota
	screenWorking
	screenResting
	screenEmpty
)

// A prompt also appears during work. Check the controls below it and
// the spinner immediately above it. Earlier turns and the draft can
// themselves quote both. Claude keeps a star on its finished summary.
func readClaudeActivity(rows []string) claudeFrameState {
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
	// The status block can have blank padding and an effort selector
	// below the spinner. Stop at the gap before the previous message.
	inBlock := false
	for i := top - 1; i >= 0; i-- {
		line := strings.TrimSpace(rows[i])
		if line == "" {
			if inBlock {
				break
			}
			continue
		}
		if strings.Contains(line, "· /effort") {
			continue
		}
		inBlock = true
		first, _ := utf8.DecodeRuneInString(line)
		if interrupt(line) || (strings.ContainsRune("·✢✳✶✻✽", first) && strings.Contains(line, "…") && !strings.Contains(line, " · done ")) {
			return screenWorking
		}
	}
	if bottom == top+2 && strings.TrimSpace(rows[top+1]) == "❯" {
		return screenEmpty
	}
	// Use the same whole-box and clipping rules as pending input.
	// Neither hint is a draft, but queued messages are work.
	if !submitHasDraft(rows, utf8.RuneCountInString(rows[bottom])) {
		text := stripSpace(submitInputText(rows[top+1 : bottom]))
		if strings.HasPrefix(text, `Try"`) {
			return screenEmpty
		}
		if text != "" && strings.HasPrefix(stripSpace(queuedMessagesHint), strings.TrimSuffix(text, "…")) {
			return screenWorking
		}
	}
	return screenResting
}

// Only updateActivity uses this cache. readLoop increments writes after
// applying each PTY chunk. A failed lock attempt must be retried, never
// stored as the reading of a frame we did not see.
type claudeFrameCache struct {
	writes uint64
	state  claudeFrameState
	valid  bool
}

func (p *Pane) claudeScreenState() claudeFrameState {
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
func (p *Pane) claudeActivity(screen claudeFrameState, now time.Time) ActivityState {
	// An unconfigured journal has no transcript. A configured one
	// must first report the absence positively, off the render thread.
	turn := p.turn
	if p.jsonlDir == "" && turn == turnUnknown {
		turn = turnNone
	}
	empty := screen == screenEmpty && turn == turnNone
	if !empty {
		p.emptySince = time.Time{}
	}
	missing := turn == turnUnknown || screen == screenUnknown || (turn == turnNone && screen == screenResting)
	if !missing {
		p.evidenceMissingSince = time.Time{}
	} else if p.evidenceMissingSince.IsZero() {
		p.evidenceMissingSince = now
	}
	if missing || screen == screenWorking || turn == turnWorking {
		return StateRunning
	}
	if now.Sub(p.lastMessageReceived) < ptyIdleTimeout {
		return StateRunning
	}
	if age, ok := p.sinceOperatorKey(now); ok && age < ptyIdleTimeout {
		return StateRunning
	}
	if empty {
		if p.emptySince.IsZero() {
			p.emptySince = p.lastOutputTime
		}
		if now.Sub(p.emptySince) < ptyIdleTimeout {
			return StateRunning
		}
	}
	return StateIdle
}

func (p *Pane) activityWarning(now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var warnings []string
	if p.activity == StateRunning && !p.evidenceMissingSince.IsZero() && now.Sub(p.evidenceMissingSince) >= time.Minute {
		warnings = append(warnings, "activity evidence missing for 1m")
	}
	if len(p.jobs.missing) > 0 {
		warnings = append(warnings, "background end notice missing, no job shell for 30s")
	}
	return strings.Join(warnings, " · ")
}
