package tui

import "strings"

// statusDraft reads the complete input box from the same screen as the
// other status fields. A nil result means we could not read the whole box.
// The daemon, unlike the TUI, does not include the latch in its list entry.
func (p *Pane) statusDraft(rows []string, width int) *string {
	if p.IsSuspended() || p.dialogLatched() || screenShowsModal(rows) {
		return nil
	}
	if p.isClaudePane() {
		// Only versions captured with a scroll marker. Earlier releases
		// put the ordinary prompt on a tail that looked like a whole box.
		switch p.ClaudeCodeVersion() {
		case "2.1.326", "2.1.346":
			return claudeDraft(rows, width)
		default:
			return nil
		}
	}

	reader := p.agentReader()
	f := p.agentFrameFrom(rows)
	if !f.box || f.codexScrolled || f.draftHidden > 0 {
		return nil
	}
	// With just the scroll marker and no tail to match, agy's reader
	// leaves the marker in the box instead of setting draftHidden.
	if reader == agyReader && agyScrolledMarker.MatchString(f.draft) {
		return nil
	}
	// A placeholder remains in visibleRows even when the reader reports
	// an empty draft. For real text keep indentation and blank rows.
	text := ""
	if f.draft != "" {
		text = strings.Join(f.visibleRows, "\n")
	}
	return &text
}

// claudeDraft drops the prompt and its two-column gutter. Preserve blank
// rows and indentation beyond that gutter. The emulator pads rows on the right.
func claudeDraft(rows []string, width int) *string {
	top, bottom, ok := composerFrame(rows, width)
	if !ok || isScrolledBoxRule(rows[top]) || numberedOption(rows[top+1]) {
		return nil
	}
	// A newer, incomplete box makes the complete frame history. A footer
	// can contain a divider or a prompt glyph on its own.
	for i := bottom + 1; i < len(rows); i++ {
		if isScrolledBoxRule(rows[i]) {
			return nil
		}
		if i+1 == len(rows) || !isComposerPromptRow(rows[i+1]) {
			continue
		}
		rule := strings.TrimSpace(rows[i])
		if (rule != "" && strings.Trim(rule, "─") == "") || labelledRule.MatchString(rule) {
			return nil
		}
	}
	first := strings.TrimPrefix(strings.TrimLeft(rows[top+1], " "), "❯")
	first, spaced := strings.CutPrefix(first, "\u00a0")
	if !spaced {
		first = strings.TrimPrefix(first, " ")
	}
	box := []string{strings.TrimRight(first, " ")}
	for _, row := range rows[top+2 : bottom] {
		box = append(box, strings.TrimRight(strings.TrimPrefix(row, "  "), " "))
	}
	text := strings.Join(box, "\n")
	if text != "" && !submitHasDraft(rows, width) {
		text = ""
	}
	return &text
}
