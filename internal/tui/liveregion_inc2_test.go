package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/vt"
)

// Increment 2 of ini-44hp: prove the scroll/mouse/cursor plumbing is correct
// when the emulator is taller than the visible window (emuHeight != visible).
// Emulator-only (no real claude); runs in `make test`.

func rowText(emu *vt.SafeEmulator, row, cols int) string {
	var b strings.Builder
	for col := 0; col < cols; col++ {
		if c := emu.CellAt(col, row); c != nil && c.Content != "" {
			b.WriteString(c.Content)
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// fillScreenInPlace draws `n` uniquely-marked rows via absolute cursor
// positioning (no newline scrolling), so a taller emulator keeps them all on
// the SCREEN with empty scrollback.
func fillScreenInPlace(emu *vt.SafeEmulator, n int, prefix string) {
	for i := 1; i <= n; i++ {
		emu.Write([]byte(fmt.Sprintf("\x1b[%d;1H%s%02d", i, prefix, i)))
	}
}

// An eight-row tile shows the last eight lines of a 40-row terminal.
// Keep this expectation independent of the production sizing constants.
func filledEightRowTile(t *testing.T, prefix string) *Pane {
	t.Helper()
	const visible, cols = 8, 40
	emu := vt.NewSafeEmulator(cols, visible)
	p := &Pane{emu: emu, alive: true, region: Region{W: cols, H: visible + 2}}
	p.Resize(visible, cols)
	if got := emu.Height(); got != 40 {
		t.Fatalf("eight-row tile has %d terminal rows, want 40", got)
	}
	fillScreenInPlace(emu, emu.Height(), prefix)
	return p
}

// TestMaxScrollOffset_AccountsForScreenOverflow proves maxScrollOffset includes
// the screen overflow (emuHeight-visible) so the wheel reaches the clipped top
// and no further — no over-scroll above the top, no under-scroll past live.
func TestMaxScrollOffset_AccountsForScreenOverflow(t *testing.T) {
	p := filledEightRowTile(t, "R")
	emu := p.Emulator()
	_, visible := p.region.TerminalSize()
	if sb := emu.ScrollbackLen(); sb != 0 {
		t.Fatalf("precondition: want empty scrollback, got %d", sb)
	}

	if got, want := p.maxScrollOffset(), emu.Height()-visible; got != want {
		t.Errorf("maxScrollOffset = %d, want %d (emuHeight %d - visible %d)", got, want, emu.Height(), visible)
	}

	// Live edge shows the BOTTOM rows, not the top (no under-scroll).
	p.scrollOffset = 0
	if live := strings.Fields(renderAtCurrentOffset(p)); strings.Join(live, " ") != "R33 R34 R35 R36 R37 R38 R39 R40" {
		t.Errorf("live rows = %v, want R33 through R40", live)
	}

	// At max scroll the TOP row is reachable.
	p.scrollOffset = p.maxScrollOffset()
	if top := strings.Fields(renderAtCurrentOffset(p)); strings.Join(top, " ") != "R01 R02 R03 R04 R05 R06 R07 R08" {
		t.Errorf("rows at maximum scroll = %v, want R01 through R08", top)
	}

	// ScrollUp past the top clamps (no over-scroll).
	p.scrollOffset = 0
	p.ScrollUp(p.maxScrollOffset() + 50)
	if p.scrollOffset != p.maxScrollOffset() {
		t.Errorf("ScrollUp past top: scrollOffset = %d, want clamp at %d", p.scrollOffset, p.maxScrollOffset())
	}
}

// TestMouseCoordMapping_TallerEmu proves a click in the visible window maps to
// the correct row of the taller emulator (forwardMouseEvent uses
// emuY = startRow + (ly - renderOffset)).
func TestMouseCoordMapping_TallerEmu(t *testing.T) {
	p := filledEightRowTile(t, "M")
	emu := p.Emulator()
	cols, visible := p.region.TerminalSize()

	p.scrollOffset = 0
	startRow, renderOffset := p.contentOffset()
	for _, tc := range []struct {
		local int
		want  string
	}{{0, "M33"}, {visible - 1, "M40"}} {
		emuY := startRow + (tc.local - renderOffset)
		if got := strings.TrimSpace(rowText(emu, emuY, cols)); got != tc.want {
			t.Errorf("click at visible row %d mapped to %q, want %s", tc.local, got, tc.want)
		}
	}
}

// TestCursorRender_TallerEmuMapsIntoWindow proves the cursor's visible row is
// computed against the windowed startRow (renderCursor: visRow = pos.Y -
// emuStartRow), so the cursor lands inside the visible window at the live edge.
func TestCursorRender_TallerEmuMapsIntoWindow(t *testing.T) {
	p := filledEightRowTile(t, "C")
	emu := p.Emulator()
	_, visible := p.region.TerminalSize()
	// Park the cursor four rows from the bottom, on C37.
	const fromBottom = 4
	cursorRow := emu.Height() - fromBottom
	emu.Write([]byte(fmt.Sprintf("\x1b[%d;1H", cursorRow+1)))
	pos := emu.CursorPosition()
	if pos.Y != cursorRow {
		t.Fatalf("precondition: cursor row = %d, want %d", pos.Y, cursorRow)
	}

	startRow, renderOffset := p.contentOffset()
	visRow := pos.Y - (startRow - renderOffset)
	if want := visible - fromBottom; visRow != want {
		t.Errorf("cursor visible row = %d, want %d (cursor emu row %d, startRow %d)", visRow, want, pos.Y, startRow)
	}
}
