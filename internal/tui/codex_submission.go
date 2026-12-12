package tui

import (
	"regexp"
	"slices"
	"strings"
	"time"
)

// Codex 0.177.3 leaves its version and folder above the composer after
// /clear, even at eight rows. On taller panes the heading may already
// have been visible above old turns. No other transcript rows may remain.
var (
	codexVersionRow = regexp.MustCompile(`^  >_ OpenAI Codex \(v[0-9][0-9A-Za-z.-]*\) *$`)
	codexFolderRow  = regexp.MustCompile(`^     (?:/|~(?:/| |$)|[A-Za-z]:[\\/]|…/)`)
)

func (f agentFrame) codexEmptyConversation() bool {
	rows := f.transcript
	for len(rows) > 0 && strings.TrimSpace(rows[0]) == "" {
		rows = rows[1:]
	}
	if len(rows) < 2 || !codexVersionRow.MatchString(rows[0]) || !codexFolderRow.MatchString(rows[1]) {
		return false
	}
	rows = rows[2:]
	if len(rows) > 0 && agyRule(rows[len(rows)-1]) {
		rows = rows[:len(rows)-1] // Top edge of the ruled composer.
	}
	for _, row := range rows {
		if strings.TrimSpace(stripBraille(row)) != "" {
			return false
		}
	}
	return true
}

// Use the same bounded sampling as a send. A missed read breaks the pair.
func (p *Pane) confirmCodexClear(keys uint64) bool {
	previous := false
	_, ok := p.awaitAgentFrame(func(f agentFrame) bool {
		current := f.free() && f.codexEmptyConversation() && !p.dialogLatched() && keys == p.operatorKeys.Load()
		confirmed := current && previous
		previous = current
		return confirmed
	})
	return ok
}

// The composer can grow to the top padding and hide the status row.
// Retain the last readable state for this paste only. A visible change
// decides how to interpret Enter, even if it happened during the paste.
func (f agentFrame) codexPasteState(last agentFrame) agentFrame {
	if !f.busy && (f.codexScrolled || len(f.transcript) == 0 ||
		len(f.transcript) == 1 && (strings.TrimSpace(f.transcript[0]) == "" || agyRule(f.transcript[0]))) {
		return last
	}
	return f
}

// A timed row can prove acceptance without showing placement. The caller
// still prefers direct evidence of a user turn or a native queue entry.
func (f agentFrame) codexTookDraft(state, echo agentFrame, elapsed time.Duration, appended bool, proof messageProof) bool {
	if !f.box || f.draft != "" || f.dialog || !f.busy || !f.codexElapsedKnown {
		return false
	}
	if state.busy {
		if state.codexElapsedKnown && f.codexElapsed < state.codexElapsed {
			return false
		}
	} else if f.codexElapsed > elapsed {
		return false
	}
	// A matching item may be consumed between polls. An unrelated item
	// or a changed shelf cannot stand in for the one we submitted.
	if !appended && (f.native != echo.native || (f.native > 0 && f.nextTool != echo.nextTool) || !slices.Equal(f.queued, echo.queued)) {
		return false
	}
	turn := latestCodexTurn(f.transcript)
	return turn == "" || turn == latestCodexTurn(echo.transcript) ||
		turn == latestCodexTurn(state.transcript) || proof.match(turn, true) != proofNone
}

// Compare only the newest user turn. Older transcript text can remain
// visible above both a paste and the next task.
func latestCodexTurn(rows []string) string {
	for i := len(rows) - 1; i >= 0; i-- {
		if first, ok := strings.CutPrefix(rows[i], codexComposerPrefix+" "); ok {
			var text strings.Builder
			text.WriteString(strings.TrimSpace(first))
			for _, row := range rows[i+1:] {
				part := strings.TrimSpace(row)
				if part == "" || !strings.HasPrefix(row, " ") {
					break
				}
				text.WriteByte('\n')
				text.WriteString(part)
			}
			return text.String()
		}
	}
	return ""
}
