package tui

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nmelo/initech/internal/config"
)

var (
	openCodeCommandBar = regexp.MustCompile(`^ *Search commands {2,}esc *$`)
	openCodeVersion    = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	openCodeFold       = regexp.MustCompile(`\[Pasted ~[0-9]+ lines?\]`)
)

// OpenCode 2.5 draws the same left wall around previous turns. Only the
// composer ends in a lower rule with a status row below it. The home screen
// may also have a detached version number at the bottom.
func readOpenCodeFrame(rows []string) agentFrame {
	f := readOpenCodeBox(rows)
	if !f.box {
		// At 47×12 the search bar and its spacer are all that survives
		// of the commands menu. Never take a quotation above a complete
		// composer for a live menu.
		for i := 0; i+1 < len(rows); i++ {
			if openCodeCommandBar.MatchString(rows[i]) && strings.TrimSpace(rows[i+1]) == "" {
				return agentFrame{dialog: true, dialogName: "commands"}
			}
		}
	}
	return f
}

func readOpenCodeBox(rows []string) agentFrame {
	last := len(rows) - 1
	for last >= 0 && strings.TrimSpace(rows[last]) == "" {
		last--
	}
	if last > 0 && openCodeVersion.MatchString(strings.TrimSpace(rows[last])) && strings.TrimSpace(rows[last-1]) == "" {
		last--
		for last >= 0 && strings.TrimSpace(rows[last]) == "" {
			last--
		}
	}
	end := last - 1
	if end < 4 {
		return agentFrame{}
	}
	margin, rule, ok := strings.Cut(strings.TrimRight(rows[end], " "), "╹")
	if !ok || strings.Trim(margin, " ") != "" || !strings.HasPrefix(rule, "▀▀▀▀") || strings.Trim(rule, "▀") != "" {
		return agentFrame{}
	}
	wall := margin + "┃"
	top := end
	for top > 0 && strings.HasPrefix(rows[top-1], wall) {
		top--
	}
	// Blank padding above and below the draft and a non-empty mode row.
	// Neither the mode name nor the status text is fixed.
	mode := strings.TrimPrefix(rows[end-1], wall)
	if end-top < 4 || strings.TrimRight(rows[top], " ") != wall || strings.TrimRight(rows[end-2], " ") != wall ||
		strings.TrimSpace(mode) == "" {
		return agentFrame{}
	}
	// The mode and draft share a one- or two-space gutter. Keep any
	// indentation beyond it for the exact comparison on a manual Enter.
	gutter := mode[:len(mode)-len(strings.TrimLeft(mode, " "))]
	var draft []string
	for _, row := range rows[top+1 : end-2] {
		text := strings.TrimPrefix(row, wall)
		if text != "" && !strings.HasPrefix(text, " ") {
			return agentFrame{}
		}
		draft = append(draft, strings.TrimPrefix(text, gutter))
	}
	f := agentFrame{box: true}
	f.setDraft(draft)
	if len(draft) == 1 && strings.HasPrefix(f.draft, `Ask anything… "`) {
		f.draft = ""
	}
	return f
}

// Readiness is advisory. If a repaint holds the screen, let the bounded
// check under sendMu decide. Never block here or accept a trust prompt.
func (p *Pane) openCodeReady() (ready, poll bool) {
	rows, ok := tryScreenRows(p)
	if !ok {
		return false, false
	}
	if readOpenCodeFrame(rows).box {
		return true, true
	}
	text := strings.Join(rows, "\n")
	if isCodexTrustPrompt(text) {
		return false, false
	}
	return time.Since(p.LastOutputTime()) >= ptyIdleTimeout && isCodexReadyPrompt(text), true
}

// A missed lock gives no evidence about the box. Only a real dialog
// or the independent dialog latch can veto submission as a dialog.
func (p *Pane) tryOpenCodeFrame() (agentFrame, bool) {
	rows, ok := tryScreenRows(p)
	if !ok {
		return agentFrame{dialog: p.dialogLatched()}, false
	}
	f := readOpenCodeFrame(rows)
	f.dialog = f.dialog || p.dialogLatched() || (!f.box && (isCodexTrustPrompt(strings.Join(rows, "\n")) || screenShowsModal(rows)))
	return f, true
}

// Before typing and before Enter, retry only a missed snapshot. The
// caller owns the deadline so a busy pane cannot extend the echo window.
func (p *Pane) openCodeFrameUntil(deadline time.Time) (agentFrame, bool) {
	for {
		f, ok := p.tryOpenCodeFrame()
		left := time.Until(deadline)
		if ok || f.dialog || p.isClosing() || left <= 0 {
			return f, ok
		}
		time.Sleep(min(left, composerEchoPoll))
	}
}

func openCodeEmpty(agentType, text string, enter bool) bool {
	return enter && agentType == config.AgentTypeOpenCode && strings.TrimSpace(text) == ""
}

const openCodeEmptyReason = "the message is empty, nothing was typed"

// A folded paste counts logical lines, even when the label itself wraps.
// A long literal draft can scroll without a marker. Compare every visible
// row with a contiguous suffix, never just the final few words.
func openCodeEcho(f agentFrame, text string) bool {
	if !f.box || f.draft == "" {
		return false
	}
	if openCodeFold.MatchString(f.draft) {
		return f.draft == fmt.Sprintf("[Pasted ~%d lines]", strings.Count(text, "\n")+1)
	}
	return f.matchesDraft(text) || (len(f.draftRows) > 1 &&
		utf8.RuneCountInString(strings.Join(f.draftRows, "")) >= 12 && matchesDisplayTail(f.draftRows, text))
}

// submitOpenCode runs under sendMu and the operator hold. An unreadable
// initial screen retains the raw send, but cannot prove delivery or the
// ownership of a folded paste. No outcome retries the Enter.
func (p *Pane) submitOpenCode(text string, before agentFrame, keys uint64) SendVerdict {
	unknown := SendVerdict{Outcome: DeliveryUnconfirmed, Reason: openCodeUncheckedReason}
	kept := SendVerdict{Outcome: DeliveryNotDelivered, Reason: fmt.Sprintf("not submitted: your text is in %s's box", p.name)}
	deadline := time.Now().Add(submitConfirmWindow)
	readEcho := false
	confirmable := before.box
	for {
		f, ok := p.openCodeFrameUntil(deadline)
		if f.dialog || p.isClosing() {
			return unknown
		}
		edited := keys != p.operatorKeys.Load()
		if openCodeFold.MatchString(f.draft) && (!before.free() || edited || !openCodeEcho(f, text)) {
			return kept
		}
		if edited {
			return unknown
		}
		if !ok {
			// A readable mismatch must not turn into a blind submit
			// because the last poll missed its lock.
			if readEcho {
				return unknown
			}
			confirmable = false
			break
		}
		readEcho = true
		if !before.box || openCodeEcho(f, text) {
			break
		}
		if !time.Now().Before(deadline) {
			return unknown
		}
		time.Sleep(composerEchoPoll)
	}
	if p.submitKey == "ctrl+enter" {
		sendSubmitKey(p.emu, p.submitKey)
		p.awaitEncodedInput()
	} else if wrote, _ := p.writeInputWait([]byte("\r")); wrote != childWritten {
		return unknown
	}
	if !confirmable {
		return unknown
	}
	deadline = time.Now().Add(submitConfirmWindow)
	clear := false
	for {
		// A miss breaks a consecutive pair, but not the watch.
		f, _ := p.tryOpenCodeFrame()
		if f.dialog || p.isClosing() || keys != p.operatorKeys.Load() {
			return unknown
		}
		if clear && f.free() {
			return SendVerdict{Outcome: DeliveryDelivered}
		}
		clear = f.free()
		if !time.Now().Before(deadline) {
			if openCodeEcho(f, text) {
				// A fold or a visible tail can establish a retained send,
				// but only a complete literal draft can authorize a key.
				if !openCodeFold.MatchString(f.draft) && p.agentReader().matchesUntakenDraft(f.paddedRows, text) {
					p.untakenText, p.untakenOperatorKey = text, keys
				}
				return kept
			}
			return unknown
		}
		time.Sleep(composerEchoPoll)
	}
}
