package tui

import (
	"maps"
	"slices"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func togglePanelPins(t *testing.T, tui *TUI, names ...string) {
	t.Helper()
	for _, name := range names {
		selectAgent(t, tui, name)
		tui.handleAgentsKey(plainKey('p'))
		if tui.agents.error != "" {
			t.Fatalf("p on %s: %s", name, tui.agents.error)
		}
	}
}

func checkLivePinPlacement(t *testing.T, tui *TUI) {
	t.Helper()
	want := map[string]int{"a": 0, "d": 1}
	if got := tui.fleetState().LivePinnedMap(); !maps.Equal(got, want) {
		t.Fatalf("stored pins %v, want %v", got, want)
	}
	if tui.layoutState.Mode != LayoutLive || tui.liveEngine == nil {
		t.Fatal("expected an active Live grid")
	}
	if !maps.Equal(tui.liveEngine.Pinned, want) || !slices.Contains(liveFocusPlan(tui), "d") || tui.cmd.notice != "" {
		t.Fatalf("first Live frame: engine pins %v, drawn %v, notice %q",
			tui.liveEngine.Pinned, liveFocusPlan(tui), tui.cmd.notice)
	}
}

// Enter Focus Live from a static grid. Free slot 1 after d takes slot 2.
// Closing the split must leave the pin alone until Live actually opens.
func TestLivePinEntry(t *testing.T) {
	for _, tc := range []struct {
		name  string
		enter func(*TUI)
	}{
		{"LivePreset", func(tui *TUI) { tui.handleKey(altKey('7')) }},
		{"ShiftOption", func(tui *TUI) { tui.handleKey(tcell.NewEventKey(tcell.KeyRune, '2', tcell.ModShift|tcell.ModAlt)) }},
		{"QuickLive", func(tui *TUI) {
			tui.handleKey(altKey('l'))
			tui.handleKey(plainKey('2'))
			tui.handleKey(plainKey('1'))
		}},
		{"BareLive", func(tui *TUI) { tui.execCmd("live") }},
		{"LiveCommand", func(tui *TUI) { tui.execCmd("live 2x1") }},
		{"LiveAuto", func(tui *TUI) { tui.execCmd("live auto") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tui := liveFocusTUI(t)
			tui.layoutPresets = defaultLayoutPresets()
			tui.execCmd("grid 2x1")
			altShiftF(tui)
			togglePanelPins(t, tui, "a", "b", "d", "b")
			altShiftF(tui)
			if tui.layoutState.Mode != LayoutGrid || tui.layoutState.LivePinned["d"] != 2 || tui.cmd.notice != "" {
				t.Fatalf("back in grid: mode %v, pins %v, notice %q", tui.layoutState.Mode, tui.layoutState.LivePinned, tui.cmd.notice)
			}
			tc.enter(tui)
			checkLivePinPlacement(t, tui)
		})
	}
}

// Pin the first two slots explicitly. Otherwise p follows the current
// rotation, which can put a in either slot before the split opens.
func splitWithWaitingPin(t *testing.T, root string) *TUI {
	t.Helper()
	tui := liveFocusTUI(t)
	tui.projectRoot = root
	tui.execCmd("live 2x1")
	tui.execCmd("pin a 0")
	tui.execCmd("pin b 1")
	altShiftF(tui)
	togglePanelPins(t, tui, "d", "b")
	if tui.liveFocus == nil || !maps.Equal(tui.layoutState.LivePinned, map[string]int{"a": 0, "d": 2}) {
		t.Fatalf("expected d past the grid in Focus Live, got %v", tui.layoutState.LivePinned)
	}
	return tui
}

func TestLivePinEntrySplitReturn(t *testing.T) {
	for _, tc := range []struct {
		name string
		exit func(*TUI)
	}{
		{"FocusLive", altShiftF},
		{"LiveList", func(tui *TUI) { altShiftL(tui); altShiftL(tui) }},
		{"FrozenFocus", func(tui *TUI) { tui.toggleFocusSplit(); tui.toggleFocusSplit() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tui := splitWithWaitingPin(t, "")
			tc.exit(tui)
			checkLivePinPlacement(t, tui)
		})
	}
}

func restartLiveGrid(t *testing.T, root, split string) *TUI {
	t.Helper()
	tui := liveFocusTUI(t)
	tui.projectRoot = root
	ls, ok := LoadLayout(root, []string{"a", "b", "c", "d"})
	if !ok || ls.Mode != LayoutLive || ls.Split != split {
		t.Fatal("saved Live layout did not load")
	}
	tui.layoutState = ls
	tui.fleetState()
	tui.initLiveEngine(0)
	tui.adoptLoadedSplit(false)
	tui.applyLayout()
	return tui
}

func TestLivePinEntryRestart(t *testing.T) {
	for name, split := range map[string]string{"Live": "", "UnderFocusLive": splitLive} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			before := splitWithWaitingPin(t, root)
			saved := before.persistableLayout()
			if split == "" {
				saved.Split, saved.Held = "", ""
			}
			if err := SaveLayout(root, saved); err != nil {
				t.Fatal(err)
			}

			tui := restartLiveGrid(t, root, split)
			if split != "" {
				if tui.liveFocus == nil || tui.layoutState.LivePinned["d"] != 2 || tui.cmd.notice != "" {
					t.Fatalf("placement under saved split: pins %v, notice %q", tui.layoutState.LivePinned, tui.cmd.notice)
				}
				altShiftF(tui)
			}
			checkLivePinPlacement(t, tui)
			fs, err := LoadFleetState(root)
			if err != nil || fs.LivePinnedMap()["d"] != 1 {
				t.Fatalf("placement did not survive reload: %v", err)
			}
		})
	}
}

// Automatic Live draws every pin even when the previous grid was full.
func TestLivePinEntryAutoShowsAllPins(t *testing.T) {
	for _, path := range []string{"Preset", "Command", "Restart", "SplitReturn"} {
		t.Run(path, func(t *testing.T) {
			tui := liveFocusTUI(t)
			tui.layoutPresets = defaultLayoutPresets()
			if path == "Restart" {
				tui.projectRoot = t.TempDir()
			}
			tui.execCmd("grid 2x1")
			if path == "SplitReturn" {
				tui.execCmd("live auto")
			}
			altShiftF(tui)
			togglePanelPins(t, tui, "a", "b", "d")
			altShiftF(tui)
			switch path {
			case "Preset":
				tui.handleKey(altKey('7'))
			case "Command", "Restart":
				tui.execCmd("live auto")
				if path == "Restart" {
					tui = restartLiveGrid(t, tui.projectRoot, "")
				}
			}
			want := map[string]int{"a": 0, "b": 1, "d": 2}
			if tui.layoutState.Mode != LayoutLive || !tui.layoutState.LiveAuto || !maps.Equal(tui.fleetState().LivePinnedMap(), want) {
				t.Fatalf("expected automatic Live with pins %v, got mode %v auto %v pins %v", want, tui.layoutState.Mode, tui.layoutState.LiveAuto, tui.layoutState.LivePinned)
			}
			drawn := liveFocusPlan(tui)
			for name := range want {
				if !slices.Contains(drawn, name) {
					t.Fatalf("pinned %s missing from %v", name, drawn)
				}
			}
			if tui.cmd.notice != "" || !tui.cmd.noticeUntil.IsZero() {
				t.Fatalf("automatic Live drew %v but the bar says %q until %v", drawn, tui.cmd.notice, tui.cmd.noticeUntil)
			}
		})
	}
}

func TestLivePinEntryNotice(t *testing.T) {
	tui := liveFocusTUI(t)
	tui.execCmd("grid 2x1")
	altShiftF(tui)
	togglePanelPins(t, tui, "a", "b", "d", "c")
	altShiftF(tui)
	for i := 0; i < 2; i++ {
		tui.execCmd("live 2x1")
		if got := tui.cmd.notice; got != "d, c are pinned with no free live slot; they show when one is free" || tui.cmd.noticeUntil.IsZero() {
			t.Fatalf("entry %d: notice %q until %v", i+1, got, tui.cmd.noticeUntil)
		}
		tui.cmd.notice = ""
		tui.applyLayout()
		if tui.cmd.notice != "" {
			t.Fatalf("notice repeated on tick: %q", tui.cmd.notice)
		}
		tui.execCmd("grid 2x1")
	}
	if got := tui.layoutState.LivePinned; !maps.Equal(got, map[string]int{"a": 0, "b": 1, "d": 2, "c": 3}) {
		t.Fatalf("full grid changed pins: %v", got)
	}
}

func TestLivePinEntryNewGrid(t *testing.T) {
	tui := liveFocusTUI(t)
	tui.execCmd("live 3x1")
	tui.execCmd("pin a 0")
	tui.execCmd("pin d 2")
	tui.execCmd("live 2x1")
	checkLivePinPlacement(t, tui)
}

func TestLivePinEntryInRange(t *testing.T) {
	tui := liveFocusTUI(t)
	tui.execCmd("pin d 1")
	tui.execCmd("live 2x1")
	if !maps.Equal(tui.layoutState.LivePinned, map[string]int{"d": 1}) ||
		len(tui.layoutState.LiveSlots) != 2 || tui.layoutState.LiveSlots[1] != "d" || tui.cmd.notice != "" {
		t.Fatalf("in-range pin: pins %v, slots %v, notice %q", tui.layoutState.LivePinned, tui.layoutState.LiveSlots, tui.cmd.notice)
	}
}
