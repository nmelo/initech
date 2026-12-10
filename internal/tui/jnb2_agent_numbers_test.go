package tui

import (
	"testing"
)

// ini-jnb2: an agent's number is its place in the agents overlay, read down
// each column (a group), columns left to right, and panes follow that order.
// Every consumer reads the one number.

// hireOrder is initech.yaml's roles order for the test fleet: the order the
// agents were hired in, which numbered them before this change.
var hireOrder = []string{"super", "pm", "eng4", "qa1", "qa2", "eng5", "lead1", "ios"}

// jnb2Fleet is a window-1 fleet created in hire order, numbered as at start
// (creation order), with Nelson's columns: core, eng, qa.
func jnb2Fleet(t *testing.T) *TUI {
	t.Helper()
	var ps []*Pane
	for _, n := range hireOrder {
		ps = append(ps, testPane(n))
	}
	tu := newTestTUI(ps...)
	tu.projectRoot = t.TempDir()
	stampFleetThenApplyOrder(tu.panes, nil)
	tu.layoutState.Mode = LayoutGrid
	tu.layoutState.GridCols, tu.layoutState.GridRows = 4, 2
	tu.layoutState.Groups = []string{"core", "eng", "qa"}
	tu.layoutState.GroupOf = map[string]string{
		"super": "core", "pm": "core", "lead1": "core", "ios": "core",
		"eng4": "eng", "eng5": "eng", "qa1": "qa", "qa2": "qa",
	}
	return tu
}

// numbersOf is each agent's number as the overlay draws it and as its pane
// ribbon draws it; the test fails if the two ever disagree.
func numbersOf(t *testing.T, tu *TUI) map[string]int {
	t.Helper()
	overlay := map[string]int{}
	for i, p := range tu.panes {
		overlay[p.Name()] = tu.agentsGridNumber(i) + 1
	}
	plan := computeLayout(tu.layoutState, tu.panes, 200, 60)
	for _, pr := range plan.Panes {
		if got := overlay[pr.Pane.Name()]; got != pr.Index {
			t.Errorf("%s: the overlay says %d, its ribbon says %d", pr.Pane.Name(), got, pr.Index)
		}
	}
	return overlay
}

func wantNumbers(t *testing.T, tu *TUI, order ...string) {
	t.Helper()
	got := numbersOf(t, tu)
	for i, name := range order {
		if got[name] != i+1 {
			t.Errorf("%s is %d, want %d (order %v)", name, got[name], i+1, order)
		}
	}
	for i, p := range tu.panes {
		if i < len(order) && p.Name() != order[i] {
			t.Errorf("pane %d is %s, want %s: panes follow the numbers", i+1, p.Name(), order[i])
			break
		}
	}
}

// AC1: the numbers follow the overlay's columns, not the hire order (red at
// base: lead1 was 7, ios 8).
func TestAgentNumbers_FollowTheOverlayColumns(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	wantNumbers(t, tu, "super", "pm", "lead1", "ios", "eng4", "eng5", "qa1", "qa2")
}

// AC1: columns reordered (qa moved first): the numbers follow.
func TestAgentNumbers_FollowAColumnMovedFirst(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.layoutState.Groups = []string{"qa", "core", "eng"}
	tu.saveLayoutIfConfigured()
	wantNumbers(t, tu, "qa1", "qa2", "super", "pm", "lead1", "ios", "eng4", "eng5")
}

// Feed it nothing: an overlay whose order is the hire order shows the same
// numbers as before.
func TestAgentNumbers_AnOverlayInHireOrderKeepsTodaysNumbers(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.layoutState.Groups = []string{"all"}
	for _, n := range hireOrder {
		tu.layoutState.GroupOf[n] = "all"
	}
	tu.saveLayoutIfConfigured()
	wantNumbers(t, tu, hireOrder...)
}

func indexOfPane(tu *TUI, name string) int {
	for i, p := range tu.panes {
		if p.Name() == name {
			return i
		}
	}
	return -1
}

// AC2: a move within a column (lead1 above pm, through the overlay's move).
func TestAgentNumbers_FollowAMoveWithinAColumn(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	tu.movePane(indexOfPane(tu, "lead1"), indexOfPane(tu, "pm"))
	tu.agentsPersistOrder()
	wantNumbers(t, tu, "super", "lead1", "pm", "ios", "eng4", "eng5", "qa1", "qa2")
}

// AC2: a move between columns (ios grabbed into eng, after eng5), through
// the overlay's grab.
func TestAgentNumbers_FollowAMoveBetweenColumns(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	tu.agentsGrabSplice(indexOfPane(tu, "ios"), indexOfPane(tu, "eng5"), "eng", true)
	wantNumbers(t, tu, "super", "pm", "lead1", "eng4", "eng5", "ios", "qa1", "qa2")
}

// AC2, Q2: hiding an agent renumbers nobody: it keeps its place in the
// overlay, where it still shows.
func TestAgentNumbers_AHiddenAgentKeepsItsNumber(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	tu.layoutState.Hidden = map[string]bool{"pm": true}
	tu.saveLayoutIfConfigured()
	got := map[string]int{}
	for i, p := range tu.panes {
		got[p.Name()] = tu.agentsGridNumber(i) + 1
	}
	if got["pm"] != 2 || got["lead1"] != 3 || got["qa2"] != 8 {
		t.Fatalf("after hiding pm: %v, want everyone's number unchanged", got)
	}
	plan := computeLayout(tu.layoutState, tu.panes, 200, 60)
	for _, pr := range plan.Panes {
		if pr.Index != got[pr.Pane.Name()] {
			t.Errorf("%s's ribbon is %d, want %d: a hidden agent shifts no ribbon", pr.Pane.Name(), pr.Index, got[pr.Pane.Name()])
		}
	}
}

// AC2: an agent added to a column takes its place there; those after it move
// down one.
func TestAgentNumbers_AnAddedAgentTakesItsPlaceInItsColumn(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	tu.panes = append(tu.panes, testPane("eng6"))
	tu.ensureGroups(true) // eng6's family puts it in eng; the seed persists
	wantNumbers(t, tu, "super", "pm", "lead1", "ios", "eng4", "eng5", "eng6", "qa1", "qa2")
}

// AC2: an agent removed: those after it move up one.
func TestAgentNumbers_ARemovedAgentClosesTheGap(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	i := indexOfPane(tu, "lead1")
	tu.panes = append(tu.panes[:i], tu.panes[i+1:]...)
	tu.saveLayoutIfConfigured()
	wantNumbers(t, tu, "super", "pm", "ios", "eng4", "eng5", "qa1", "qa2")
}

// AC2: after a restart the panes are created in hire order again; the start
// path numbers them from the saved overlay.
func TestAgentNumbers_HoldAcrossARestart(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.movePane(indexOfPane(tu, "lead1"), indexOfPane(tu, "pm"))
	tu.agentsPersistOrder()
	saved, ok := LoadLayout(tu.projectRoot, hireOrder)
	if !ok {
		t.Fatal("no layout saved")
	}
	var ps []*Pane
	for _, n := range hireOrder {
		ps = append(ps, testPane(n))
	}
	back := newTestTUI(ps...)
	back.projectRoot = tu.projectRoot
	back.layoutState = saved
	back.layoutState.Mode, back.layoutState.GridCols, back.layoutState.GridRows = LayoutGrid, 4, 2
	back.numberAtStart()
	wantNumbers(t, back, "super", "lead1", "pm", "ios", "eng4", "eng5", "qa1", "qa2")
}

// AC3: the overlay's search by number finds the agent with that number.
func TestAgentNumbers_SearchByNumberFindsTheNewNumber(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	tu.agents.searchBuf = []rune("3")
	for i, p := range tu.panes {
		if tu.agentsMatched(i) != (p.Name() == "lead1") {
			t.Errorf("search '3' matched %s: %v", p.Name(), tu.agentsMatched(i))
		}
	}
}

// AC3: Option+arrows step in number order.
func TestAgentNumbers_OptionArrowsStepInNumberOrder(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	tu.layoutState.Mode = LayoutFocus
	tu.layoutState.Focused = "pm"
	tu.cycleFocus(1)
	if tu.layoutState.Focused != "lead1" {
		t.Fatalf("Option+Right from pm went to %s, want lead1 (number 3)", tu.layoutState.Focused)
	}
}

// AC3: status, patrol, the panel and the app list agents in the pane order
// the list action returns: number order.
func TestAgentNumbers_TheListActionIsInNumberOrder(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	infos, _, _ := tu.allPanesWithViews()
	want := []string{"super", "pm", "lead1", "ios", "eng4", "eng5", "qa1", "qa2"}
	for i, in := range infos {
		if i < len(want) && in.Name != want[i] {
			t.Fatalf("list row %d is %s, want %s", i+1, in.Name, want[i])
		}
	}
}

// The renumbering a grab causes keeps the overlay's selection on the agent
// that was grabbed, wherever its pane moved to.
func TestAgentNumbers_TheSelectionStaysOnTheGrabbedAgent(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	tu.agentsGrabSplice(indexOfPane(tu, "qa1"), indexOfPane(tu, "pm"), "core", true)
	if got := tu.panes[tu.agents.selected].Name(); got != "qa1" {
		t.Fatalf("after the grab the selection is on %s, want qa1", got)
	}
	wantNumbers(t, tu, "super", "pm", "qa1", "lead1", "ios", "eng4", "eng5", "qa2")
}

// A ribbon shows the agent's number, not its slot in this window's list: a
// window whose own arrangement differs from the numbers (a second window,
// numbered by window 1) shows the same number on the ribbon as in the grid.
func TestAgentNumbers_TheRibbonShowsTheNumberNotTheSlot(t *testing.T) {
	pm, super := testPane("pm"), testPane("super")
	pm.SetFleetIdx(1)
	super.SetFleetIdx(0)
	tu := newTestTUI(pm, super) // listed pm first; numbered super first
	tu.layoutState.Mode = LayoutGrid
	tu.layoutState.GridCols, tu.layoutState.GridRows = 2, 1
	got := numbersOf(t, tu)
	if got["super"] != 1 || got["pm"] != 2 {
		t.Fatalf("numbers %v, want super 1 and pm 2 on both the grid and the ribbons", got)
	}
}

// Moving a column renumbers every agent in it; the overlay's selection stays
// on the agent it was on.
func TestAgentNumbers_TheSelectionStaysWhenAColumnMoves(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.saveLayoutIfConfigured()
	tu.agents.selected = indexOfPane(tu, "lead1")
	tu.layoutState.Groups = []string{"qa", "core", "eng"}
	tu.saveLayoutIfConfigured()
	if got := tu.panes[tu.agents.selected].Name(); got != "lead1" {
		t.Fatalf("after the column moved the selection is on %s, want lead1", got)
	}
}

// Agents on another machine number after this machine's, each its own number.
func TestAgentNumbers_OtherMachinesNumberAfterThisOne(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.panes = append(tu.panes,
		&RemotePane{name: "pm", host: "far", alive: true},
		&RemotePane{name: "eng1", host: "far", alive: true})
	tu.saveLayoutIfConfigured()
	got := map[string]int{}
	for i, p := range tu.panes {
		got[agentKey(p)] = tu.agentsGridNumber(i) + 1
	}
	if got["far:pm"] != 9 || got["far:eng1"] != 10 || got["pm"] != 2 {
		t.Fatalf("numbers %v, want far:pm 9 and far:eng1 10 after the eight local agents", got)
	}
}

// The order never loses or repeats a pane, even one whose group is not a
// column (a state ensureGroups repairs before every save).
func TestAgentNumbers_AnAgentInNoColumnIsKeptLast(t *testing.T) {
	tu := jnb2Fleet(t)
	tu.layoutState.GroupOf["pm"] = "gone"
	tu.applyOverlayOrder()
	seen := map[string]int{}
	for _, p := range tu.panes {
		seen[p.Name()]++
	}
	for _, n := range hireOrder {
		if seen[n] != 1 {
			t.Fatalf("%s appears %d times after the reorder: %v", n, seen[n], seen)
		}
	}
	if last := tu.panes[len(tu.panes)-1].Name(); last != "pm" {
		t.Fatalf("last pane is %s, want pm (its group is no column)", last)
	}
}
