package tui

import (
	"strings"
	"sync"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
)

// paneFrame is one copy of a pane's screen, all of it taken under one lock, so
// a repaint cannot put the draft and what decides about it on two frames.
type paneFrame struct {
	width   int
	rows    []string // a position for each screen column
	message []string // the same rows, a wide character counted once
	ink     []rowInk
}

// rowInk is how much of a row is drawn faint and how much is not. The prompt
// mark that opens a row is neither.
type rowInk struct{ faint, plain int }

// copyPaneFrame copies p's screen, inside its lock; p is nil for a pane another
// process runs. A question Codex draws over its input box shows in the cells
// alone, so it is noted from the same frame, for agentFrameFrom.
func copyPaneFrame(p *Pane, e *vt.Emulator) paneFrame {
	if p != nil && p.agentReader() == codexReader {
		p.noteCodexOverlay(e)
	}
	f := paneFrame{width: e.Width(), rows: readScreenRows(e), message: copyScreenRows(e, true), ink: make([]rowInk, e.Height())}
	for y := range f.ink {
		for x, first := 0, true; x < f.width; x++ {
			cell := e.CellAt(x, y)
			if cell == nil || strings.TrimSpace(cell.Content) == "" {
				continue
			}
			mark := first && cell.Content == "❯"
			first = false
			switch {
			case mark:
			case cell.Style.Attrs&uv.AttrFaint != 0:
				f.ink[y].faint++
			default:
				f.ink[y].plain++
			}
		}
	}
	return f
}

// statusDraft reads the complete input box from the same screen as the
// other status fields. A nil result means we could not read the whole box.
// The daemon, unlike the TUI, does not include the latch in its list entry.
func (p *Pane) statusDraft(f paneFrame) *string {
	if p.IsSuspended() || p.dialogLatched() {
		return nil
	}
	// A quoted question has the words of a real one. Codex's reader tells them
	// apart by how they are painted.
	if p.agentReader() != codexReader && screenShowsModal(f.message) {
		return nil
	}
	if p.isClaudePane() {
		draft := claudeDraft(f)
		if draft == nil {
			p.noteUnframedBox(f)
		}
		return draft
	}

	reader := p.agentReader()
	box := p.agentFrameFrom(f.message)
	if !box.box || box.codexScrolled || box.draftHidden > 0 {
		return nil
	}
	// With just the scroll marker and no tail to match, agy's reader
	// leaves the marker in the box instead of setting draftHidden.
	if reader == agyReader && agyScrolledMarker.MatchString(box.draft) {
		return nil
	}
	// A placeholder remains in visibleRows even when the reader reports
	// an empty draft. For real text keep indentation and blank rows.
	text := ""
	if box.draft != "" {
		text = strings.Join(box.visibleRows, "\n")
	}
	return &text
}

// claudeBoxFull is how many rows of text Claude Code's input box shows before
// it scrolls, in a pane of this many rows: half of them less five, and at
// least three. MEASURED on 2.1.357 at 12, 14, 24 and 45 rows, 35 to 120 columns,
// with a status line and without; the captures of 2.1.310, 2.1.312, 2.1.326
// and 2.1.346 agree.
func claudeBoxFull(paneRows int) int { return max(3, paneRows/2-5) }

// claudeDraft is the text in Claude Code's input box, nil when it is not
// certain that all of it shows. No version decides: the box as drawn does. A
// box that scrolls is always full, so one below its full height holds the
// whole text whether or not that version marks a scrolled one. Claude Code
// draws a suggestion and a hint faint: a box of nothing else is empty, and one
// that mixes the two is not certain.
func claudeDraft(f paneFrame) *string {
	text, top, bottom, ok := claudeBoxText(f.message, f.width)
	if !ok || bottom-top-1 >= claudeBoxFull(len(f.message)) {
		return nil
	}
	var ink rowInk
	for _, r := range f.ink[top+1 : bottom] {
		ink.faint, ink.plain = ink.faint+r.faint, ink.plain+r.plain
	}
	switch {
	case ink.faint > 0 && ink.plain > 0:
		return nil
	case ink.faint > 0:
		text = ""
	}
	return &text
}

// claudeBoxText is what stands in the input box between the rules at rows top
// and bottom, without the prompt and its two-column gutter. Blank rows and
// indentation beyond that gutter stay. The emulator pads rows on the right.
func claudeBoxText(rows []string, width int) (text string, top, bottom int, ok bool) {
	top, bottom, ok = composerFrame(rows, width)
	if !ok || isScrolledTop(rows, top) || numberedOption(rows[top+1]) {
		return "", 0, 0, false
	}
	// A newer, incomplete box makes the complete frame history. A footer
	// can contain a divider or a prompt glyph on its own.
	for i := bottom + 1; i < len(rows); i++ {
		if isScrolledTop(rows, i) {
			return "", 0, 0, false
		}
		if i+1 == len(rows) || !isComposerPromptRow(rows[i+1]) {
			continue
		}
		rule := strings.TrimSpace(rows[i])
		if (rule != "" && strings.Trim(rule, "─") == "") || labelledRule.MatchString(rule) || longTitleRule.MatchString(strings.TrimRight(rows[i], " ")) {
			return "", 0, 0, false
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
	return strings.Join(box, "\n"), top, bottom, true
}

// unframedLogged holds, for this window's life, each engine and version whose
// input box was logged as one initech cannot read.
var unframedLogged sync.Map

// unframedAfter is how long an agent has been idle before a screen without a
// box it knows is taken for a box it does not.
const unframedAfter = 10 * time.Second

// noteUnframedBox logs once for a version that shows an agent at rest with no
// input box initech can frame, so an update that changes the box does not
// switch the unsent text off without a word. A box that is full, scrolled, cut
// off or taller than initech looks still opens as one: a mark, or a rule with
// the prompt under it.
// The line never carries a word of the screen.
func (p *Pane) noteUnframedBox(f paneFrame) {
	p.mu.Lock()
	atRest := p.activity == StateIdle && paneClock().Sub(p.activitySince) >= unframedAfter
	version := p.claudeCodeVersion
	p.mu.Unlock()
	// Without a version there is nothing to name: the next entry of the
	// conversation brings it. A tile this low has no room for a box.
	if !atRest || version == "" || len(f.message) < shortPaneRows {
		return
	}
	for i, row := range f.message {
		if isScrolledTop(f.message, i) {
			return
		}
		if i == 0 || !isComposerPromptRow(row) {
			continue
		}
		if top := f.message[i-1]; isComposerTopRule(top, f.width) || longTitleRule.MatchString(strings.TrimRight(top, " ")) {
			return
		}
	}
	if _, logged := unframedLogged.LoadOrStore(EngineClaude+" "+version, true); !logged {
		LogWarn("draft", "this version's input box is not one initech can read; its unsent text reads as not known", "engine", EngineClaude, "version", version, "cols", f.width, "rows", len(f.message))
	}
}
