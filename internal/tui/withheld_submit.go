package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Claude puts its own hint in an otherwise empty composer. Only a
// complete hint counts. Any additional text can be an operator draft.
func submitHasDraft(text string) bool {
	if text == "" || text == queuedMessagesHint {
		return false
	}
	suggestion, ok := strings.CutPrefix(text, `Try "`)
	return !ok || !strings.HasSuffix(suggestion, `"`) || strings.Count(suggestion, `"`) != 1
}

// With no borders the prompt can be followed immediately by a footer.
// Require the entire changed prompt row, including anything before or
// after the paste. A visible border means we must use the whole box.
func (ps *pendingSubmit) unframedEcho(rows []string) bool {
	top, span := composerSpan(rows)
	if len(span) == 0 || !isComposerPromptRow(span[0]) || isRegionRule(span[len(span)-1]) ||
		(top > 0 && strings.HasPrefix(strings.TrimSpace(rows[top-1]), "─")) {
		return false
	}
	echo := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(span[0]), "❯"))
	return echo != ps.tailAtWithhold && ps.bodyFlat != "" && stripSpace(echo) == ps.bodyFlat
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
	if len(rows) == 0 {
		return "", false
	}
	first := strings.TrimSpace(rows[0])
	for _, glyph := range []string{"❯", "›", ">"} {
		if strings.HasPrefix(first, glyph) {
			first = strings.TrimSpace(strings.TrimPrefix(first, glyph))
			break
		}
	}
	return strings.TrimSpace(first + strings.Join(rows[1:], "")), false
}

// provesSubmit is stricter than a sighting after Enter. A line anywhere
// in the box can prove a paste appeared, but cannot authorize submitting
// the operator's text along with it.
func (ps *pendingSubmit) provesSubmit(p *Pane, rows []string, first bool) bool {
	if screenShowsModal(rows) || p.dialogLatched() || p.operatorKeys.Load() != ps.keysBeforePaste.Load() {
		return false
	}
	text, scrolled := submitBox(rows)
	run := stripSpace(text)
	if run == "" {
		return false
	}
	// Never use the prompt alone for a late Enter.
	if first && !scrolled && run != ps.bodyFlat && ps.unframedEcho(rows) {
		return true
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
	return QueuedMessage{Receipt: ps.receipt, From: ps.from, Time: ps.withheldAt}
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
