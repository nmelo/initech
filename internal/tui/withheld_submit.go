package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

// Compare the entire box, since a wrap can eat a space. Claude 2.1.346
// also clips the hint with an ellipsis in the last column of a narrow
// tile. A shorter prefix or extra text is a possible draft.
func submitHasDraft(rows []string, width int) bool {
	text, scrolled := submitBox(rows)
	if scrolled {
		return true
	}
	if text == "" || stripSpace(text) == stripSpace(queuedMessagesHint) {
		return false
	}
	// The prompt and its space take two columns.
	cut, ellipsis := strings.CutSuffix(text, "…")
	clipped := ellipsis && runewidth.StringWidth(text)+2 == width && utf8.RuneCountInString(cut) >= minHintPrefix
	if clipped && strings.HasPrefix(queuedMessagesHint, cut) {
		return false
	}
	suggestion, ok := strings.CutPrefix(stripSpace(text), `Try"`)
	if !ok {
		return true
	}
	if clipped && !strings.Contains(suggestion, `"`) {
		return false
	}
	return !strings.HasSuffix(suggestion, `"`) || strings.Count(suggestion, `"`) != 1
}

// Without either border we cannot separate a wrapped echo from the
// footer. The initial send can use a changed prompt or visible body.
// Use the same snapshot as the dialog check. Never retry on this test.
func (ps *pendingSubmit) initialUnframedPaste(rows []string) bool {
	top, span := composerSpan(rows)
	if len(span) == 0 || !isComposerPromptRow(span[0]) || isRegionRule(span[len(span)-1]) ||
		(top > 0 && strings.HasPrefix(strings.TrimSpace(rows[top-1]), "─")) {
		return false
	}
	echo := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(span[0]), "❯"))
	return echo != ps.tailAtWithhold || provenRunes(span, ps.bodyLines) >= minProvenRunes
}

// submitBox reads a single frame, excluding the transcript and footer.
// Recent Claude versions mark internal scrolling explicitly.
func submitBox(rows []string) (text string, scrolled bool) {
	if box, ok := scrolledBoxRows(rows); ok {
		return strings.TrimSpace(strings.Join(box, "")), true
	}
	if top, bottom, ok := lowestComposerFrame(rows); ok {
		rows = rows[top+1 : bottom]
	} else {
		_, rows = composerSpan(rows)
		for i, row := range rows {
			if s := strings.TrimSpace(row); s != "" && strings.Trim(s, "─") == "" {
				rows = rows[:i]
				break
			}
		}
	}
	return submitInputText(rows), false
}

func submitInputText(rows []string) string {
	if len(rows) == 0 {
		return ""
	}
	first := strings.TrimSpace(rows[0])
	for _, glyph := range []string{"❯", "›", ">"} {
		if strings.HasPrefix(first, glyph) {
			first = strings.TrimSpace(strings.TrimPrefix(first, glyph))
			break
		}
	}
	return strings.TrimSpace(first + strings.Join(rows[1:], ""))
}

type submitFrame uint8

const (
	barePrompt submitFrame = iota
	partialBox
	wholeBox
)

// Claude paints the upper rule before the input row. Until both rules
// surround the prompt (or a marked scroll), a ❯ may be an earlier turn.
// Keep the visible input separately for the first Enter's edit check.
func submitFrameRows(rows []string) (submitFrame, []string) {
	// A wrapped message can itself contain ❯ or a row of dashes.
	// Anchor the input at the frame before looking for a loose prompt.
	if top, bottom, ok := lowestComposerFrame(rows); ok {
		// Status lines below a complete box can contain dividers.
		return wholeBox, rows[top+1 : bottom]
	}
	_, first, found := composerTailFromRows(rows)
	if scroll, ok := scrolledBoxFirstRow(rows); ok {
		first, found = scroll, true
	}
	if !found {
		return partialBox, nil
	}
	plain := func(s string) bool {
		t := strings.TrimSpace(s)
		return t != "" && strings.Trim(t, "─") == ""
	}
	// A session name can leave fewer than ten dashes on a narrow tile.
	top := first > 0 && (plain(rows[first-1]) || labelledRule.MatchString(strings.TrimSpace(rows[first-1])) || isScrolledBoxRule(rows[first-1]))
	end := len(rows)
	for i := first + 1; i < len(rows); i++ {
		if plain(rows[i]) || isBoxBorder(rows[i]) || isScrolledBoxRule(rows[i]) {
			if end != len(rows) || !top {
				return partialBox, nil // a transcript prompt above a new rule
			}
			end = i
		}
	}
	if end < len(rows) {
		if !plain(rows[end]) {
			return partialBox, nil
		}
		return wholeBox, rows[first:end]
	}
	if !top {
		return barePrompt, rows[first:]
	}
	// The lower rule may still carry the previous frame's status text.
	// A continuation row is input unless the full rule is there.
	rule := strings.TrimSpace(rows[first-1])
	for i := first + 1; i < end; i++ {
		if plain(rule) && strings.HasPrefix(rows[i], rule+" ") {
			end = i
			break
		}
	}
	for end > first+1 && strings.TrimSpace(rows[end-1]) == "" {
		end--
	}
	return partialBox, rows[first:end]
}

// provesSubmit is stricter than a sighting after Enter. A line anywhere
// in the box can prove a paste appeared, but cannot authorize submitting
// the operator's text along with it.
func (ps *pendingSubmit) provesSubmit(p *Pane, rows []string, first bool) bool {
	if screenShowsModal(rows) || p.dialogLatched() || p.operatorKeys.Load() != ps.keysBeforePaste.Load() {
		return false
	}
	shape, input := submitFrameRows(rows)
	if !first && shape != wholeBox {
		return false
	}
	if shape == partialBox {
		if ps.echoRows != nil {
			return len(input) > 0 && slices.Equal(input, ps.echoRows)
		}
		// At the echo deadline a cut or redrawing border can leave
		// the entire paste visible. Never infer a missing row here.
		if len(input) > 0 && isComposerPromptRow(input[0]) {
			run := stripSpace(submitInputText(input))
			return run != "" && run == ps.bodyFlat && (utf8.RuneCountInString(run) >= minProvenRunes || run != stripSpace(ps.tailAtWithhold))
		}
		if _, _, found := composerTailFromRows(rows); found && len(input) == 0 {
			return false
		}
	}
	text, scrolled := submitBox(rows)
	run := stripSpace(text)
	if run == "" {
		return false
	}
	if marker := collapsedPaste.FindStringSubmatch(text); marker != nil {
		// The count belongs to one paste only. Dropping a prefix, a second
		// paste or a suffix here would authorize a mixed draft.
		if marker[0] != text || text == ps.tailAtWithhold {
			return false
		}
		if marker[1] == "" {
			return !scrolled && ps.pasteCount == 0 && ps.bodyRunes > collapsedOneLineRunes
		}
		return !scrolled && marker[1] == strconv.Itoa(ps.pasteCount)
	}
	if first && shape == barePrompt && !scrolled && ps.initialUnframedPaste(rows) {
		return true
	}
	if scrolled || run != ps.bodyFlat {
		// Older Claude keeps the prompt in a scrolled box. Only a
		// framed box with a body wider than a row can be that shape.
		if !scrolled {
			if _, _, ok := lowestComposerFrame(rows); !ok || ps.bodyRunes <= shortPaneFits(p.emu.Width()) {
				return false
			}
		}
		return !ps.hadDraft && utf8.RuneCountInString(run) >= minProvenRunes && strings.HasSuffix(ps.bodyFlat, run)
	}
	// A short body may be submitted on its initial echo, never guessed
	// from a later repaint.
	return utf8.RuneCountInString(run) >= minProvenRunes || (first && text != ps.tailAtWithhold)
}

func (ps *pendingSubmit) message() QueuedMessage {
	// Claude's own record still holds copies. It points at the message like
	// the others once its rows are built (TestCensus_AMessageIsMadeOnce).
	return QueuedMessage{Message: &Message{Receipt: ps.receipt, From: ps.from, Time: ps.withheldAt}}
}

func (ps *pendingSubmit) senderLine(name, outcome string) string {
	return fmt.Sprintf("your message to %s%s was %s", name, receiptLine(ps.receipt), outcome)
}

const notSubmittedPrefix = "not submitted ("

// finishUnsubmitted is called only by the resolver that claimed the
// message. The box may have been cleared by someone else. Report what
// initech did, without telling the sender to duplicate a possible delivery.
func (p *Pane) finishUnsubmitted(ps *pendingSubmit, why string) {
	waited := time.Since(ps.withheldAt).Round(time.Second)
	p.noteReceiptKind(ps.message(), "withheld", ReceiptDropped, why)
	LogInfo("inject", "withheld submit NOT SUBMITTED", "pane", p.name, "receipt", ps.receipt,
		"reason", why, "waited", waited, "mode", ps.mode, "text", ps.preview)
	p.emitSubmitReportTo(notSubmittedPrefix, "after "+waited.String()+": "+why+receiptLine(ps.receipt),
		ps.from, ps.senderLine(p.name, "not submitted by initech: "+why))
}

// Removing a pane also removes it from the deadline sweep. Claim its
// outstanding Enter before the pane leaves the session.
func (p *Pane) endRemovedSubmit() {
	p.mu.Lock()
	ps := p.pendingSubmit
	p.pendingSubmit = nil
	p.mu.Unlock()
	if ps != nil && !ps.fromUnknown {
		p.finishUnsubmitted(ps, "the agent was removed")
	}
}
