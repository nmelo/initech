package tui

import (
	"reflect"
	"strings"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
)

// Codex draws some questions ("Resume paused goal?" on a wake) in a window
// over a live input box, which stays on screen below and reads empty. A
// message typed then goes to the question and is lost.
//
// The words cannot tell such a question from a quotation of it, and agents
// here quote these very screens. The cells can. MEASURED on Codex 0.177.3 at
// 80, 40 and 24 columns: the selected row is a block that starts at its "›",
// by its fill, or reversed when Codex draws no colours, with a cell outside
// the block to its left. A reply has no fill. A user's turn has one, but edge
// to edge, so a "› 1. " in it starts no block inside the pane.

// codexOverlay is what the last locked read of the screen said about a
// question over the box.
type codexOverlay uint8

const (
	overlayNone codexOverlay = iota
	// overlayUnsure is a question's shape with no mark on any row, and the
	// terminal cursor hidden. A question hides it for good, a live box only
	// while it is being drawn: nothing is typed until it is clear which.
	overlayUnsure
	overlayQuestion
)

// overlayHiddenFor is how long an unmarked shape must stay with the cursor
// hidden to be a question.
const overlayHiddenFor = 100 * time.Millisecond

// codexQuestions names the questions known by their title.
var codexQuestions = map[string]string{"Resume paused goal?": "resume goal"}

// codexOverlayState is guarded by Pane.mu.
type codexOverlayState struct {
	kind        codexOverlay
	unmarked    bool      // known only by the hidden cursor
	menu        bool      // a menu stands in place of the box (readCodexPrompt)
	box         bool      // the box is there, by its paint, and ends the screen
	name        string    // "" for a question not in codexQuestions
	hiddenSince time.Time // when an unmarked shape was first read with the cursor hidden
}

// watchCursor follows the terminal cursor's visibility, which the emulator
// only announces. Call it before anything is written to the emulator.
func (p *Pane) watchCursor() {
	p.emu.SetCallbacks(vt.Callbacks{CursorVisibility: func(visible bool) { p.cursorHidden.Store(!visible) }})
}

// noteCodexOverlay reads the cells for a question, inside the same locked
// read that copies the rows as text, so that both are of one frame.
func (p *Pane) noteCodexOverlay(e *vt.Emulator) {
	shape, marked, name := readCodexOverlay(e)
	menu, box := readCodexPrompt(e)
	hidden := p.cursorHidden.Load()
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	s := codexOverlayState{name: name, menu: menu, box: box}
	switch {
	case marked:
		s.kind = overlayQuestion
	case shape && hidden:
		s.unmarked = true
		s.kind, s.hiddenSince = overlayUnsure, p.overlay.hiddenSince
		if s.hiddenSince.IsZero() {
			s.hiddenSince = now
		}
		if now.Sub(s.hiddenSince) >= overlayHiddenFor {
			s.kind = overlayQuestion
		}
	}
	p.overlay = s
}

// readCodexOverlay looks for an option row with the cursor, "› 1. ", that
// starts inside the pane and has a key row, "enter ...", under it at the same
// place. marked reports the block that makes it a question.
func readCodexOverlay(e *vt.Emulator) (shape, marked bool, name string) {
	cols, height := e.Width(), e.Height()
	at := func(x, y int) string {
		if c := e.CellAt(x, y); c != nil && c.Content != "" {
			return c.Content
		}
		return " "
	}
	text := func(x, y int) string {
		var b strings.Builder
		for ; x < cols; x++ {
			b.WriteString(at(x, y))
		}
		return strings.TrimSpace(b.String())
	}
	for y := height - 1; y >= 0; y-- {
		for x := 1; x+4 < cols; x++ {
			if at(x, y) != "›" || at(x+1, y) != " " || !isDigit(at(x+2, y)) || at(x+3, y) != "." || at(x+4, y) != " " {
				continue
			}
			keys := false
			for below := y + 1; below < height && below <= y+overlayRows; below++ {
				if strings.HasPrefix(text(x, below), "enter ") {
					keys = true
					break
				}
			}
			if !keys {
				continue
			}
			mark := blockOf(e.CellAt(x, y))
			if mark == (cellBlock{}) || mark == blockOf(e.CellAt(x-1, y)) {
				shape = true
				continue
			}
			// A narrow window wraps the title over rows.
			above := ""
			for row := y - 1; row >= 0 && row >= y-overlayRows; row-- {
				above = strings.TrimSpace(text(x, row) + " " + above)
				for title, n := range codexQuestions {
					if strings.HasPrefix(above, title) {
						return true, true, n
					}
				}
			}
			return true, true, ""
		}
	}
	return shape, false, ""
}

// readCodexPrompt says what the lowest row that starts with "› " is: the option
// under the cursor of a menu drawn in place of the input box, or the box. As text
// the first is a box with a draft. MEASURED on Codex 0.177.3 at 120, 80 and 40
// columns, the hooks question, a command approval and the folder trust: the
// option is a block, and the rows of the menu above and under it are painted
// otherwise. A box and a user's turn have one fill from edge to edge, so it is
// said to be the box only when its block holds the last words of the screen:
// then a menu's key row there is a text. Neither is said where nothing is
// painted, or a row that would tell is off the screen.
func readCodexPrompt(e *vt.Emulator) (menu, box bool) {
	height := e.Height()
	at := func(x, y int) string {
		if c := e.CellAt(x, y); c != nil && c.Content != "" {
			return c.Content
		}
		return " "
	}
	y := height - 1
	for y >= 0 && (at(0, y) != "›" || at(1, y) != " ") {
		y--
	}
	if y < 0 {
		return false, false
	}
	mark := blockOf(e.CellAt(0, y))
	if mark == (cellBlock{}) {
		return false, false
	}
	if mark.reversed {
		return true, false // Codex draws no colours; a box is not reversed
	}
	under := y + 1
	for under < height && blockOf(e.CellAt(0, under)) == mark {
		under++ // the rest of a wrapped option, or of the box
	}
	otherwise := func(row int) bool {
		b := blockOf(e.CellAt(0, row))
		return b != (cellBlock{}) && b != mark
	}
	above, below := y > 0 && otherwise(y-1), under < height && otherwise(under)
	switch {
	case above && below:
		return true, false
	case above && under == height, below && y == 0:
		return isDigit(at(2, y)) && at(3, y) == ".", false
	}
	if above || below {
		return false, false
	}
	for ; under < height; under++ {
		for x := range e.Width() {
			if at(x, under) != " " {
				return false, false
			}
		}
	}
	return false, true
}

// overlayRows bounds the rows of a question above and below its cursor.
const overlayRows = 20

func isDigit(s string) bool { return len(s) == 1 && s[0] >= '0' && s[0] <= '9' }

// cellBlock is how a cell is set off from its surroundings. The zero value is
// a cell that is not.
type cellBlock struct {
	fill     string
	reversed bool
}

func blockOf(c *uv.Cell) cellBlock {
	if c == nil {
		return cellBlock{}
	}
	b := cellBlock{reversed: c.Style.Attrs&uv.AttrReverse != 0}
	if bg := c.Style.Bg; bg != nil && !reflect.ValueOf(bg).IsZero() {
		r, g, bl, _ := bg.RGBA()
		b.fill = string([]rune{rune(r >> 8), rune(g >> 8), rune(bl >> 8), 'f'})
	}
	return b
}

// codexQuestionOpen reads the screen now and reports a question over the box,
// or the shape of one that is not settled yet.
func (p *Pane) codexQuestionOpen() bool { return p.readAgentFrame().overlay }

// codexBoxPainted reports that the last words of the screen, as last read, stand
// in the live input box.
func (p *Pane) codexBoxPainted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.overlay.box
}

// overCodexQuestion puts the question over the frame read from the rows.
func (p *Pane) overCodexQuestion(f agentFrame) agentFrame {
	p.mu.Lock()
	o := p.overlay
	p.mu.Unlock()
	switch {
	case f.dialog:
		return f
	case o.menu:
		return agentFrame{dialog: true, overlay: true}
	case o.kind == overlayNone:
		return f
	case o.unmarked && f.busy:
		// A working Codex draws its questions in place of the box, and shows
		// the cursor all the time (2,378 captured frames): this is a quotation.
		return f
	case o.kind == overlayUnsure:
		return agentFrame{overlay: true} // unreadable for now: read again
	}
	return agentFrame{dialog: true, dialogName: o.name, overlay: true}
}
