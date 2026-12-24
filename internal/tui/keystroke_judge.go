package tui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// AN AGENT'S KEY IS JUDGED ON THE SCREEN AT THE INSTANT OF THE KEY.
//
// The sender is the verified pane identity (keystrokeCallerFrom), never a
// name the request carries. Each key of a sequence waits for a current read
// of the pane, classifies the screen, and is judged against it; the first key
// refused stops the sequence. Default deny: a screen that is not positively
// one this file names refuses every agent key.
//
// Only the rig's super may choose the named account answer. Any agent
// may press Enter on a send's own untaken text. The operator retains the
// existing trust guard (keystrokeTrustReason).

// keystrokeKind is what a pane's screen is, for judging a key.
type keystrokeKind string

const (
	kindUnknown  keystrokeKind = "unknown"  // unreadable, too small, mid-redraw, or no reader
	kindAccount  keystrokeKind = "account"  // Claude Code's account dialog, by its frame
	kindDialog   keystrokeKind = "dialog"   // any other dialog, menu or picker: denied
	kindComposer keystrokeKind = "composer" // a readable input box, no dialog
)

// keystrokeScreenRead is a classified screen.
type keystrokeScreenRead struct {
	kind  keystrokeKind
	draft []string       // physical rows of a nonempty composer, excluding hints
	acct  *accountDialog // the dialog, for kindAccount
	why   string         // a reader's own refusal for this screen, if it has one
}

// accountDialog is Claude Code's "This session belongs to another account"
// dialog as read from its frame: its option labels and the cursor's row.
type accountDialog struct {
	labels    []string
	cursor    int
	started   string
	copyLabel string
}

const (
	accountDialogTitle  = "This session belongs to another account"
	accountDialogFooter = "Enter to confirm · Esc to exit"
)

// readAccountDialog requires the entire bottom frame from the capture.
// The current login, its matching copy label and both other choices must
// all be visible. No fixed index identifies a choice.
func readAccountDialog(rows []string) *accountDialog {
	for len(rows) > 0 && strings.TrimSpace(rows[len(rows)-1]) == "" {
		rows = rows[:len(rows)-1]
	}
	if len(rows) < 8 {
		return nil
	}
	frame := rows[len(rows)-8:]
	rule := strings.TrimSpace(frame[0])
	if len([]rune(rule)) < composerRuleMinRunes || strings.Trim(rule, "▔") != "" ||
		strings.TrimSpace(frame[1]) != accountDialogTitle || strings.TrimSpace(frame[7]) != accountDialogFooter {
		return nil
	}
	started, login := strings.Fields(frame[2]), strings.Fields(frame[3])
	if len(started) != 3 || started[0] != "Started" || started[1] != "as" ||
		len(login) != 4 || login[0] != "Logged" || login[1] != "in" || login[2] != "as" {
		return nil
	}
	d := &accountDialog{cursor: -1, started: started[2], copyLabel: "Copy to " + login[3] + " and continue"}
	remaining := map[string]bool{"Exit Claude Code": true, "Change login": true, d.copyLabel: true}
	for i, row := range frame[4:7] {
		label, selected := strings.CutPrefix(strings.TrimSpace(row), "❯ ")
		if !remaining[label] {
			return nil
		}
		delete(remaining, label)
		if selected {
			if d.cursor >= 0 {
				return nil
			}
			d.cursor = i
		}
		d.labels = append(d.labels, label)
	}
	if d.cursor < 0 {
		return nil
	}
	return d
}

// A second allowed screen can still be the wrong one. Only a single
// adjacent move in this same dialog continues a sequence.
func (d *accountDialog) follows(prev *accountDialog, key string) bool {
	if d == nil || prev == nil || prev.started != d.started || !slices.Equal(prev.labels, d.labels) {
		return false
	}
	return key == "down" && d.cursor == prev.cursor+1 || key == "up" && d.cursor == prev.cursor-1
}

// keystrokeClassify reads p's screen and says what it is. Only a positive
// read is anything but unknown (L3).
func keystrokeClassify(p *Pane) keystrokeScreenRead {
	rows, _ := keystrokeScreen(p)
	return keystrokeClassifyRows(p, rows)
}

func keystrokeClassifyRows(p *Pane, rows []string) keystrokeScreenRead {
	r := p.agentReader()
	if len(rows) == 0 {
		if r != noAgentReader {
			return keystrokeScreenRead{kind: kindUnknown, why: keystrokeUnreadReason(p.name)}
		}
		return keystrokeScreenRead{kind: kindUnknown}
	}
	// OpenCode has its own submit path outside the queued agent readers.
	openCode := p.AgentType() == config.AgentTypeOpenCode
	if r != noAgentReader || openCode {
		var f agentFrame
		if openCode {
			f = readOpenCodeFrame(rows)
		} else {
			f = p.agentFrameFrom(rows)
		}
		switch {
		case f.dialog && f.dialogName == agentFolderTrust:
			return keystrokeScreenRead{kind: kindDialog, why: keystrokeAgentTrustReason}
		case f.dialog && f.dialogName == codexHooksReview:
			return keystrokeScreenRead{kind: kindDialog, why: keystrokeAgentHooksReason}
		case f.dialog || p.dialogLatched():
			return keystrokeScreenRead{kind: kindDialog}
		case r == grokReader && !f.box:
			return keystrokeScreenRead{kind: kindUnknown, why: keystrokeUnreadReason(p.name)}
		case f.box && !f.codexScrolled && f.draftHidden == 0 && !f.busy:
			if f.draft == "" {
				return keystrokeScreenRead{kind: kindComposer}
			}
			return keystrokeScreenRead{kind: kindComposer, draft: f.paddedRows}
		}
		return keystrokeScreenRead{kind: kindUnknown}
	}
	if !p.isClaudePane() {
		return keystrokeScreenRead{kind: kindUnknown} // no reader for this agent type
	}
	live := liveDialogRows(rows)
	if d := readAccountDialog(live); d != nil && !p.dialogLatched() {
		return keystrokeScreenRead{kind: kindAccount, acct: d}
	}
	if trustPromptCursor(strings.Join(live, "\n")) != trustNotShown || p.dialogLatched() || screenShowsModal(rows) || keystrokeOptionList(live) {
		return keystrokeScreenRead{kind: kindDialog}
	}
	top, bottom, ok := lowestComposerFrame(rows)
	if !ok || len(rows) < shortPaneRows || isScrolledTop(rows, top) {
		return keystrokeScreenRead{kind: kindUnknown}
	}
	// A new prompt can leave the old box above it. Only Claude's own
	// footer rows may follow the box, even if its draft still matches.
	for _, row := range rows[bottom+1:] {
		if strings.TrimSpace(row) != "" && !readStatusLine(row, &Footer{}) && !readModeLine(row, len([]rune(row)), &Footer{}) {
			return keystrokeScreenRead{kind: kindUnknown}
		}
	}
	lines, ok := claudeBoxLines(rows, top, bottom)
	if !ok {
		return keystrokeScreenRead{kind: kindUnknown}
	}
	if len(lines) == 1 && lines[0] == "" {
		return keystrokeScreenRead{kind: kindComposer}
	}
	return keystrokeScreenRead{kind: kindComposer, draft: lines}
}

// claudeBoxLines is the text in Claude's box between its two rules, without the
// prompt and the gutter, one entry a row. False when no prompt stands there.
func claudeBoxLines(rows []string, top, bottom int) ([]string, bool) {
	// A prompt glyph in a transcript or an option list is not a composer.
	first, ok := strings.CutPrefix(strings.TrimLeft(rows[top+1], " "), "❯")
	if !ok {
		return nil, false
	}
	// The space after the prompt is non-breaking on newer Claude frames.
	if strings.HasPrefix(first, "\u00a0") {
		first = strings.TrimPrefix(first, "\u00a0")
	} else {
		first = strings.TrimPrefix(first, " ")
	}
	lines := []string{strings.TrimRight(first, " ")}
	for _, line := range rows[top+2 : bottom] {
		// Continuations can have the same two-column gutter as the prompt.
		lines = append(lines, strings.TrimRight(strings.TrimPrefix(line, "  "), " "))
	}
	return lines, true
}

// keystrokeOptionList reports a ❯ option row in the live dialog rows that is
// not the composer's prompt: a picker or menu the modal patterns may not
// name. Any such list is a dialog for judging (default deny, L13).
func keystrokeOptionList(rows []string) bool {
	for _, row := range rows {
		t := strings.TrimSpace(row)
		if label, ok := strings.CutPrefix(t, "❯ "); ok && keystrokeNumbered.MatchString(label) {
			return true
		}
	}
	return false
}

var keystrokeNumbered = regexp.MustCompile(`^\d+\.\s`)

// keystrokeJudge is why an agent's key is refused on this screen, or "".
// super is whether the verified sender is this rig's super.
func keystrokeJudge(p *Pane, s keystrokeScreenRead, key string, super bool) string {
	if s.why != "" {
		return s.why
	}
	switch s.kind {
	case kindAccount:
		if !super {
			return "the account dialog is open; only super or the operator may answer it"
		}
		switch key {
		case "up", "down":
			return ""
		case "enter":
			if label := s.acct.labels[s.acct.cursor]; label != s.acct.copyLabel {
				return fmt.Sprintf("the account dialog's selected option is %q; Enter is let through only on \"Copy to <login> and continue\"", label)
			}
			return ""
		}
		return fmt.Sprintf("the account dialog is open; %s is refused there (up, down and Enter on \"Copy to <login> and continue\" only)", key)
	case kindDialog:
		return keystrokeDialogReason
	case kindComposer:
		if key != "enter" {
			return fmt.Sprintf("%s shows its input box; an agent may press only Enter there, on a send's own untaken text", p.name)
		}
		if len(s.draft) == 0 {
			return fmt.Sprintf("%s's input box is empty; Enter there would submit nothing an agent sent", p.name)
		}
		if !s.ownsUntakenText(p) {
			return fmt.Sprintf("%s's input box holds text no send left there; only the operator may submit it", p.name)
		}
		return ""
	}
	return fmt.Sprintf("%s's screen could not be read as a box or a known dialog; only the operator may send a key unread", p.name)
}

// Only a complete, unedited draft may receive a single Enter. The sweep’s
// partial-body evidence is deliberately insufficient for a manual key.
func (s keystrokeScreenRead) ownsUntakenText(p *Pane) bool {
	if b := p.boxText; b != nil {
		return b.holdsByHand(p, b.frame(p))
	}
	if p.untakenText == "" || p.untakenOperatorKey != p.operatorKeys.Load() {
		return false
	}
	return p.agentReader().matchesUntakenDraft(s.draft, p.untakenText)
}

// A display row may end mid-word or lose spaces in the terminal's padding.
// A real newline must end a row, and an empty row needs a real newline.
// The final row must exhaust the original body exactly.
func (r agentReader) matchesUntakenDraft(rows []string, body string) bool {
	wide := r.usesMessageRows() && hasWideGlyph(body)
	if wide && r.outsideMargin(rows) {
		return false
	}
	for i, padded := range rows {
		row := strings.TrimRight(padded, " ")
		rest, ok := strings.CutPrefix(body, row)
		if !ok {
			return false
		}
		if i == len(rows)-1 {
			return rest == ""
		}
		if wide {
			free := len(padded) - len(row) - r.draftMargin()
			// Only a full row can split a word, unless the next glyph
			// needs two cells and only one is available.
			if free > 0 && !strings.HasPrefix(rest, " ") && !strings.HasPrefix(rest, "\n") &&
				!(free == 1 && startsWide(rows[i+1])) {
				return false
			}
			// Antigravity can carry a space onto the next row. If it is
			// visible there, compare it with the body on that row.
			if free == 0 && strings.HasPrefix(rest, " ") && strings.HasPrefix(rows[i+1], " ") {
				body = rest
				continue
			}
		}
		rest = strings.TrimLeft(rest, " ")
		rest, hardBreak := strings.CutPrefix(rest, "\n")
		if !hardBreak && (row == "" || rest == "") {
			return false
		}
		body = rest
	}
	return false
}

// isClaudePane reports a Claude Code pane: the one type whose account
// dialog this file reads.
func (p *Pane) isClaudePane() bool {
	return config.NormalizeAgentType(p.AgentType()) == config.AgentTypeClaudeCode
}

// keystrokeSettle and keystrokeSettleBound are how long a pane must have been
// quiet before a key is judged on its screen, and the longest a key waits
// for that (L15). Tests use the synctest clock.
const (
	keystrokeSettle      = 150 * time.Millisecond
	keystrokeSettleBound = time.Second
)

// keystrokeSettled waits until p has printed nothing for keystrokeSettle,
// counted from its last output or from wrote (the last key written, whose
// effect the child may not have drawn yet), so the emulator holds what the
// child drew after it; at most keystrokeSettleBound.
func keystrokeSettled(p *Pane, wrote time.Time, bound time.Duration) bool {
	deadline := time.Now().Add(bound)
	for {
		p.mu.Lock()
		last := p.lastOutputTime
		p.mu.Unlock()
		if wrote.After(last) {
			last = wrote
		}
		if !p.outputPending.Load() && time.Since(last) >= keystrokeSettle {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(min(keystrokeSettle/5, time.Until(deadline)))
	}
}

// Keystroke rate (L20): a sender past keystrokeRateKeys keys to one pane in
// keystrokeRateWindow is refused there for keystrokeCoolDown.
const (
	keystrokeRateKeys   = 20
	keystrokeRateWindow = 10 * time.Second
	keystrokeCoolDown   = 60 * time.Second
)

// keystrokeRate is a pane's record of recent keys per sender.
type keystrokeRate struct {
	sent  map[string][]time.Time
	until map[string]time.Time
}

// keystrokeRateRefusal counts n keys from sender at now, and says why they
// are refused, or "". logged reports the first refusal of a cool-down.
func (p *Pane) keystrokeRateRefusal(sender string, n int, now time.Time) (reason string, first bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := &p.keyRate
	if r.sent == nil {
		r.sent, r.until = map[string][]time.Time{}, map[string]time.Time{}
	}
	if until, ok := r.until[sender]; ok && now.Before(until) {
		return fmt.Sprintf("too many keys from %s to %s; refused until %s", sender, p.name, until.Format("15:04:05")), false
	}
	var kept []time.Time
	for _, at := range r.sent[sender] {
		if now.Sub(at) < keystrokeRateWindow {
			kept = append(kept, at)
		}
	}
	if len(kept)+n > keystrokeRateKeys {
		until := now.Add(keystrokeCoolDown)
		r.until[sender] = until
		r.sent[sender] = nil
		return fmt.Sprintf("too many keys from %s to %s (over %d in %s); refused until %s", sender, p.name, keystrokeRateKeys, keystrokeRateWindow, until.Format("15:04:05")), true
	}
	for i := 0; i < n; i++ {
		kept = append(kept, now)
	}
	r.sent[sender] = kept
	return "", false
}
