// codex_activity.go derives a Codex pane's running/idle state from its
// RENDERED screen instead of from PTY byte recency (ini-lnnk).
//
// WHY BYTES CANNOT WORK FOR CODEX. Codex CLI 0.154.0 draws an ambient
// animation at its idle prompt -- braille dots (U+2800–U+28FF) drifting across
// the composer every frame -- so an idle Codex pane emits bytes continuously
// and never accumulates the 15s of silence the byte rule needed. Measured on
// the live eng3 pane 2026-09-12: two peeks 1.2s apart, six rows changed, the
// agent at rest the whole time. initech status said running, super hired a
// second engineer for a P1 eng3 could have taken, the idle-with-bead net could
// never fire for it, and every send to it took the queued-submit path.
//
// Both activity and delivery read the same composer and its adjacent
// status block. The heading changes during a turn. The spinner, elapsed
// time and position distinguish it from an old turn in the conversation.
// Fixtures: testdata/codex/ and testdata/agent_send/.
package tui

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// Which rule decided a pane's activity state; logged once per transition.
const (
	activityByByteRecency  = "byte-recency"
	activityByCodexScreen  = "codex-screen"
	activityByWaitingInput = "waiting-input"
	activityByLiveness     = "liveness"
)

// codexComposerPrefix is Codex's composer chevron.
const codexComposerPrefix = "›"

var (
	codexTimer         = regexp.MustCompile(`^([0-9]+h )?([0-9]+m )?[0-9]+s`)
	codexPartialTimer  = regexp.MustCompile(`^([0-9]+h )?([0-9]+m )?[0-9]+([hm] ?)?…$`)
	codexBackgroundRow = regexp.MustCompile(`^  [0-9]+ background terminals? running( ·.*)?$`)
)

const codexBackgroundWords = "background terminals running"

// codexBackgroundTerminals is the count in Codex's row of terminals it left
// running behind a finished turn, 0 when line is not that row. A narrow pane
// cuts or wraps the row, so its start is enough: a row taken for one by
// mistake only keeps an agent awake.
func codexBackgroundTerminals(line string) int {
	line = strings.TrimRight(stripBraille(line), " ")
	rest, ok := strings.CutPrefix(line, "  ")
	if !ok {
		return 0
	}
	digits, words, _ := strings.Cut(rest, " ")
	n, err := strconv.Atoi(digits)
	if err != nil || n <= 0 {
		return 0
	}
	words, _, _ = strings.Cut(words, " ·")
	words, cut := strings.CutSuffix(words, "…")
	words = strings.TrimRight(words, " ")
	if words == "" || !cut && !strings.HasPrefix(words, "background") {
		return 0
	}
	if strings.HasPrefix(codexBackgroundWords, words) || strings.HasPrefix(strings.Replace(codexBackgroundWords, "terminals", "terminal", 1), words) {
		return n
	}
	return 0
}

// readCodexActivity starts immediately above the composer or its queue.
// Only cross continuations belonging to an indented detail. Indentation
// alone could be a quote of a previous turn.
func (f *agentFrame) readCodexActivity(above, footer []string) {
	// At 32 columns the shortcut can be the only signal. It must be
	// the last row below a box we already found, outside any draft.
	if len(footer) > 0 {
		last := strings.TrimRight(stripBraille(footer[len(footer)-1]), " ")
		if (last == "  esc to interrupt" && f.draft == "") ||
			(last == "  tab to queue message" && f.draft != "") {
			f.busy = true
		}
	}
	// Anywhere above the box, not only next to it: a notice this reader does
	// not know must not hide a terminal that still runs.
	for _, row := range above {
		f.background = max(f.background, codexBackgroundTerminals(row))
	}
	for j := len(above) - 1; j >= 0; j-- {
		line := strings.TrimRight(stripBraille(above[j]), " ")
		if line == "" || codexNoticeRow(line) || codexBackgroundRow.MatchString(line) {
			continue
		}
		for j > 0 && strings.HasPrefix(line, "    ") {
			j--
			line = strings.TrimRight(stripBraille(above[j]), " ")
			if !strings.HasPrefix(line, "  ") {
				return
			}
		}
		if strings.HasPrefix(line, "  └ ") || strings.HasPrefix(line, "  Tip: ") {
			continue
		}
		if !strings.HasPrefix(line, "• ") && !strings.HasPrefix(line, "◦ ") {
			return
		}
		// Headings can contain parentheses. Use only the final timer.
		if i := strings.LastIndex(line, " ("); i >= 0 {
			text := line[i+2:]
			if codexPartialTimer.MatchString(text) {
				f.busy = true
				return
			}
			if timer := codexTimer.FindString(text); timer != "" && codexTimerEnd(text[len(timer):]) {
				elapsed, err := time.ParseDuration(strings.ReplaceAll(timer, " ", ""))
				if err == nil {
					f.busy = true
					f.codexElapsed, f.codexElapsedKnown = elapsed, true
				}
				return
			}
		}
		if !f.busy && strings.HasSuffix(line, "…") {
			// A pre-time cut is neither an idle box nor permission to type.
			f.codexCut = true
			f.box = false
		}
		return
	}
}

func codexTimerEnd(tail string) bool {
	const hint = " • esc to interrupt"
	before, after, closed := strings.Cut(tail, ")")
	if !closed {
		prefix, cut := strings.CutSuffix(tail, "…")
		return (cut || strings.HasPrefix(prefix, " • esc")) && strings.HasPrefix(hint, prefix)
	}
	return (before == "" || before == hint) && (after == "" || after == "…" || strings.HasPrefix(after, " ·"))
}

// stripBraille removes the ambient animation's glyphs (U+2800–U+28FF).
func stripBraille(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 0x2800 && r <= 0x28FF {
			return -1
		}
		return r
	}, s)
}

// codexScreenSignature uses the delivery reader even for the legacy ready
// check. A draft, dialog or unreadable frame cannot establish readiness.
func codexScreenSignature(rows []string) (ActivityState, bool) {
	f := codexReader.read(rows)
	if f.busy {
		return StateRunning, true
	}
	if !f.free() {
		return StateRunning, false
	}
	screen := strings.ToLower(stripBraille(strings.Join(rows, "\n")))
	screen = compactPromptText(strings.ReplaceAll(screen, "’", "'"))
	for _, pattern := range codexNotReadyPromptPatterns {
		if strings.Contains(screen, compactPromptText(pattern)) {
			return StateRunning, false
		}
	}
	return StateIdle, true
}

// paneUsesCodexScreenActivity reports whether this pane's activity comes from
// the screen signature: Codex only. opencode keeps byte recency until a real
// opencode pane is captured (none exists in this fleet, ini-lnnk AC8) -- a
// predicate measured on one program must not be assumed for another.
func paneUsesCodexScreenActivity(agentType string) bool {
	return config.NormalizeAgentType(agentType) == config.AgentTypeCodex
}
