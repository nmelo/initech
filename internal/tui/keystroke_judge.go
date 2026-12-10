package tui

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// AN AGENT'S KEY IS JUDGED ON THE SCREEN AT THE INSTANT OF THE KEY (ini-lzbu).
//
// The sender is the verified pane identity (keystrokeCallerFrom), never a
// name the request carries. Each key of a sequence waits for a current read
// of the pane, classifies the screen, and is judged against it; the first key
// refused stops the sequence. Default deny: a screen that is not positively
// one this file names refuses every agent key.
//
// Rights (Nelson, via the CTO, 2026-12-10): the rig's super may answer the
// account dialog with its one named answer, by label; any agent may press
// Enter on a plain box holding a send's own untaken text; nothing else. The
// operator's keys are judged as before (keystrokePane).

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
	draft string         // the box's text, for a composer
	acct  *accountDialog // the dialog, for kindAccount
	why   string         // a reader's own refusal for this screen, if it has one
}

// accountDialog is Claude Code's "This session belongs to another account"
// dialog as read from its frame: its option labels and the cursor's row.
type accountDialog struct {
	labels []string
	cursor int
}

const (
	accountDialogTitle  = "This session belongs to another account"
	accountDialogFooter = "Enter to confirm · Esc to exit"
)

// accountDialogAnswer is the one answer an agent may give the account
// dialog, matched by its label at the instant of Enter, never by position.
var accountDialogAnswer = regexp.MustCompile(`^Copy to \S+ and continue$`)

// readAccountDialog reads the account dialog from the live dialog rows: its
// title, then the option rows down to its footer, which must be the last
// non-blank row (the words alone, quoted in a conversation, are not the
// dialog). nil when that frame is not on screen.
func readAccountDialog(rows []string) *accountDialog {
	end := len(rows) - 1
	for end >= 0 && strings.TrimSpace(rows[end]) == "" {
		end--
	}
	if end < 0 || strings.TrimSpace(rows[end]) != accountDialogFooter {
		return nil
	}
	title := -1
	for i := end - 1; i >= 0; i-- {
		if strings.TrimSpace(rows[i]) == accountDialogTitle {
			title = i
			break
		}
	}
	if title < 0 {
		return nil
	}
	d := &accountDialog{cursor: -1}
	for _, row := range rows[title+1 : end] {
		t := strings.TrimSpace(row)
		if t == "" || strings.HasPrefix(t, "Started as") || strings.HasPrefix(t, "Logged in as") {
			continue
		}
		label, onCursor := strings.CutPrefix(t, "❯")
		if onCursor {
			if d.cursor >= 0 {
				return nil // two cursors: not a frame we know
			}
			d.cursor = len(d.labels)
		}
		d.labels = append(d.labels, strings.TrimSpace(label))
	}
	if d.cursor < 0 || len(d.labels) == 0 {
		return nil
	}
	return d
}

// keystrokeClassify reads p's screen and says what it is. Only a positive
// read is anything but unknown (L3).
func keystrokeClassify(p *Pane) keystrokeScreenRead {
	rows, ok := keystrokeScreen(p)
	r := p.agentReader()
	if !ok || len(rows) == 0 {
		if r != noAgentReader {
			return keystrokeScreenRead{kind: kindUnknown, why: keystrokeUnreadReason(p.name)}
		}
		return keystrokeScreenRead{kind: kindUnknown}
	}
	if r != noAgentReader {
		f := r.read(rows)
		switch {
		case f.dialog && f.dialogName == agentFolderTrust:
			return keystrokeScreenRead{kind: kindDialog, why: keystrokeAgentTrustReason}
		case f.dialog || p.dialogLatched():
			return keystrokeScreenRead{kind: kindDialog}
		case f.box && !f.busy:
			return keystrokeScreenRead{kind: kindComposer, draft: f.draft}
		}
		return keystrokeScreenRead{kind: kindUnknown}
	}
	if !p.isClaudePane() {
		return keystrokeScreenRead{kind: kindUnknown} // no reader for this agent type
	}
	live := liveDialogRows(rows)
	if d := readAccountDialog(live); d != nil {
		return keystrokeScreenRead{kind: kindAccount, acct: d}
	}
	if trustPromptCursor(strings.Join(live, "\n")) != trustNotShown || paneHasModal(p) || keystrokeOptionList(live) {
		return keystrokeScreenRead{kind: kindDialog}
	}
	if _, rows := p.emuSize(); rows < shortPaneRows {
		return keystrokeScreenRead{kind: kindUnknown} // too short to read a box (L3)
	}
	tail, hasComposer := composerTail(p)
	if !hasComposer {
		return keystrokeScreenRead{kind: kindUnknown}
	}
	return keystrokeScreenRead{kind: kindComposer, draft: strings.TrimSpace(tail)}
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
			if label := s.acct.labels[s.acct.cursor]; !accountDialogAnswer.MatchString(label) {
				return fmt.Sprintf("the account dialog's selected option is %q; Enter is let through only on \"Copy to <login> and continue\"", keystrokeLabel(label))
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
		if s.draft == "" {
			return fmt.Sprintf("%s's input box is empty; Enter there would submit nothing an agent sent", p.name)
		}
		if !p.ownsUntakenText(s.draft) {
			return fmt.Sprintf("%s's input box holds text no send left there; only the operator may submit it", p.name)
		}
		return ""
	}
	return fmt.Sprintf("%s's screen could not be read as a box or a known dialog; only the operator may send a key unread", p.name)
}

// keystrokeLabel is an option label for a refusal line: a login inside it is
// never repeated (L12), only the label's shape.
func keystrokeLabel(label string) string {
	if strings.Contains(label, "@") {
		return "an option naming a login"
	}
	return label
}

// ownsUntakenText reports whether the box's text is a send's own text left
// unsubmitted: the withheld submit's (Claude), or the last agent send that
// ended without its Enter taken (Codex, agy).
func (p *Pane) ownsUntakenText(draft string) bool {
	p.mu.Lock()
	ps, agentText := p.pendingSubmit, p.untakenText
	p.mu.Unlock()
	if ps != nil {
		// The withheld submit's own proof: the box holds that body and
		// nothing else (stuckBodyProven, the sweep's rule).
		return stuckBodyProven(p, ps)
	}
	return agentText != "" && strings.Join(strings.Fields(draft), " ") == strings.Join(strings.Fields(agentText), " ")
}

// isClaudePane reports a Claude Code pane: the one type whose account
// dialog this file reads.
func (p *Pane) isClaudePane() bool {
	return config.NormalizeAgentType(p.AgentType()) == config.AgentTypeClaudeCode
}

// keystrokeSettle and keystrokeSettleBound are how long a pane must have been
// quiet before a key is judged on its screen, and the longest a key waits
// for that (L15). Variables so tests can shorten them.
var (
	keystrokeSettle      = 150 * time.Millisecond
	keystrokeSettleBound = time.Second
)

// keystrokeSettled waits until p has printed nothing for keystrokeSettle,
// counted from its last output or from wrote (the last key written, whose
// effect the child may not have drawn yet), so the emulator holds what the
// child drew after it; at most keystrokeSettleBound.
func keystrokeSettled(p *Pane, wrote time.Time) bool {
	deadline := time.Now().Add(keystrokeSettleBound)
	for {
		p.mu.Lock()
		last := p.lastOutputTime
		p.mu.Unlock()
		if wrote.After(last) {
			last = wrote
		}
		if time.Since(last) >= keystrokeSettle {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(keystrokeSettle / 5)
	}
}

// Keystroke rate (L20): a sender past keystrokeRateKeys keys to one pane in
// keystrokeRateWindow is refused there for keystrokeCoolDown.
var (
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
