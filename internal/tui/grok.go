package tui

import (
	"regexp"
	"strconv"
	"strings"
)

// Grok Build 1.0.92 puts its shortcuts one or two rows below a rounded
// input box. The model label and shortcuts vary with width. Only the
// frame and prompt identify the box, even when the status line is gone.
var grokTop = regexp.MustCompile(`^╭─+╮$`)

// grokThumb is the scroll thumb in the cell before the right margin: a whole
// block, or a part of one where the thumb ends inside a row (MEASURED, 1.0.116).
var grokThumb = regexp.MustCompile(`[▁▂▃▄▅▆▇█▀▔] $`)

const (
	grokApproval = "command approval"
	grokMenu     = "selection menu"
)

// A menu replaces the space just above the box with a list between
// horizontal rules. The selected entry can wrap or change as we type.
func grokMenuShown(rows []string) bool {
	if len(rows) < 2 {
		return false
	}
	rule := strings.TrimSpace(rows[len(rows)-1])
	if !strings.HasPrefix(rule, "──") || strings.Trim(rule, "─") != "" {
		return false
	}
	for i := len(rows) - 2; i >= 0; i-- {
		line := strings.TrimSpace(rows[i])
		if strings.HasPrefix(line, "❯ ") {
			return true
		}
		if line == "" || strings.HasPrefix(line, "──") {
			break
		}
	}
	return false
}

// Only the framed choices identify an approval. At nine rows Grok
// shows the command and selection hints without the choices.
func grokApprovalShown(rows []string) bool {
	proceed := false
	for _, row := range rows {
		line := strings.TrimSpace(row)
		if !strings.HasPrefix(line, "┃") {
			proceed = false
			continue
		}
		if proceed && strings.Contains(line, ") No, reject") {
			return true
		}
		proceed = strings.Contains(line, ") Yes, proceed")
	}
	return false
}

// At nine rows the working prompt shares a row with both borders.
// Typing replaces the rule cells with text. Only a completely empty
// compact row is evidence after Enter. It never permits a fresh send.
func grokCompact(rows []string) agentFrame {
	for i := len(rows) - 1; i >= 1 && i >= len(rows)-2; i-- {
		line := strings.TrimSpace(rows[i])
		if !strings.HasPrefix(line, "│─❯ ") || !strings.HasSuffix(line, "│") ||
			!strings.HasSuffix(strings.TrimSpace(rows[i-1]), "[stop]") {
			continue
		}
		inside := strings.TrimSuffix(strings.TrimPrefix(line, "│─❯ "), "│")
		return agentFrame{busy: true, box: inside != "" && strings.Trim(inside, "─ ") == ""}
	}
	return agentFrame{}
}

func readGrokFrame(rows []string) agentFrame {
	// At most one nonblank shortcut row, with an optional spacer.
	end := len(rows) - 1
	if end >= 0 && !strings.HasSuffix(strings.TrimSpace(rows[end]), "╯") {
		end--
		if end >= 0 && strings.TrimSpace(rows[end]) == "" {
			end--
		}
	}
	if end < 0 || !strings.HasPrefix(strings.TrimSpace(rows[end]), "╰─") || !strings.HasSuffix(strings.TrimSpace(rows[end]), "─╯") {
		end = -1
	}
	// Ignore a trust prompt quoted in the transcript above the box.
	below := rows[end+1:]
	if grokTrustShown(below) {
		return agentFrame{dialog: true, dialogName: agentFolderTrust}
	}
	if grokApprovalShown(below) {
		return agentFrame{dialog: true, dialogName: grokApproval}
	}
	if end < 0 {
		if f := grokCompact(rows); f.busy {
			return f
		}
		if len(rows) > 0 && strings.HasSuffix(strings.TrimSpace(rows[len(rows)-1]), "[↓][stop]") {
			return agentFrame{} // A clipped permission panel can leave just this row.
		}
		// A short grid can lose the entire composer but keep [stop].
		return agentFrame{busy: grokProgress(rows)}
	}
	top := end - 1
	for top >= 0 && strings.HasPrefix(strings.TrimSpace(rows[top]), "│") {
		top--
	}
	if top < 0 || top+1 >= end || !grokTop.MatchString(strings.TrimSpace(rows[top])) {
		return agentFrame{}
	}
	if grokMenuShown(rows[:top]) {
		return agentFrame{dialog: true, dialogName: grokMenu}
	}
	var draft []string
	hidden := 0
	for i, row := range rows[top+1 : end] {
		prefix := "│   "
		if i == 0 {
			prefix = "│ ❯ "
		}
		content, left := strings.CutPrefix(strings.TrimSpace(row), prefix)
		content, right := strings.CutSuffix(content, "│")
		if !left || !right {
			return agentFrame{}
		}
		// The scroll thumb occupies the cell before the right margin.
		// Where the thumb ends inside a row Grok draws a part of a block.
		if text := grokThumb.ReplaceAllString(content, ""); text != content {
			hidden = 1           // Grok shows that at least one row is hidden, not how many.
			content = text + " " // preserve the margin for wide-glyph comparisons
		}
		draft = append(draft, content)
	}
	busy := grokProgress(rows[:top])
	for _, line := range below {
		busy = busy || strings.Contains(line, "Ctrl+c:cancel")
	}
	f := agentFrame{box: true, busy: busy, draftHidden: hidden}
	f.setDraft(draft)
	if hidden != 0 && f.draft == "" {
		return agentFrame{busy: busy}
	}
	return f
}

func grokProgress(rows []string) bool {
	for i := len(rows) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(rows[i]); s != "" {
			return strings.HasSuffix(s, "[stop]")
		}
	}
	return false
}

// On a 39x6 grid only the beginning of the question remains. The options
// can also identify the prompt when its top is clipped.
func grokTrustShown(rows []string) bool {
	const question = "Do you trust the contents of this directory?"
	for i, row := range rows {
		line := strings.TrimSpace(row)
		if len(line) >= len("Do you trust") && strings.HasPrefix(question, line) {
			return true
		}
		if i+1 < len(rows) && compactPromptText(line) == "Yes,proceedy" && compactPromptText(rows[i+1]) == "No,quitn" {
			return true
		}
	}
	return false
}

// Only the ratio immediately before Dashboard on the first row belongs to
// this session. Use tenths of a thousand to round down without float error.
var grokRatio = regexp.MustCompile(`(?:^|\s)([0-9]{1,6})(?:\.([0-9]))?k / ([0-9]{1,6})k\s+│\s+\[Dashboard\]\s*$`)

func grokStatus(rows []string, latched bool) (*int, string) {
	banner := bannerNone
	switch grokReader.read(rows).dialogName {
	case agentFolderTrust:
		return nil, bannerTrust
	case grokApproval:
		banner = bannerPermission
	case grokMenu:
		banner = bannerPicker
	}
	if latched && banner == bannerNone {
		banner = bannerUnknown
	}
	if len(rows) == 0 {
		return nil, banner
	}
	m := grokRatio.FindStringSubmatch(rows[0])
	if m == nil {
		return nil, banner
	}
	whole, _ := strconv.Atoi(m[1])
	tenth, _ := strconv.Atoi(m[2])
	limit, _ := strconv.Atoi(m[3])
	used := whole*10 + tenth
	if limit == 0 || used > limit*10 {
		return nil, banner
	}
	pct := used * 10 / limit
	return &pct, banner
}
