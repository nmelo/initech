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
	if end < 0 {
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
	var draft []string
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
		draft = append(draft, strings.TrimSpace(content))
	}
	busy := grokProgress(rows[:top])
	for _, line := range below {
		busy = busy || strings.Contains(line, "Ctrl+c:cancel")
	}
	return agentFrame{box: true, busy: busy, draftRows: draft, draft: strings.TrimSpace(strings.Join(draft, " "))}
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
	if grokReader.read(rows).dialog {
		return nil, bannerTrust
	}
	banner := bannerNone
	if latched {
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
