package tui

import (
	"testing"

	"github.com/gdamore/tcell/v2"
)

// ini-jnb2, qa2's live failure: after a grab in the agents overlay the pane
// ribbons kept the old numbers until a restart. These tests drive the real
// overlay keys and read the numbers from the TUI's own plan, which is what
// the ribbons draw (render.go: pr.Index).

// liveGrabFleet is qa2's rig: hired pm eng1 qa1 super eng2 qa2, columns qa,
// eng, core, as window 1 starts it.
func liveGrabFleet(t *testing.T) *TUI {
	t.Helper()
	tu, _ := newTestTUIWithScreen("pm", "eng1", "qa1", "super", "eng2", "qa2")
	tu.projectRoot = t.TempDir()
	tu.layoutState.Groups = []string{"qa", "eng", "core"}
	tu.layoutState.GroupOf = map[string]string{
		"qa1": "qa", "qa2": "qa", "eng1": "eng", "eng2": "eng", "pm": "core", "super": "core",
	}
	tu.numberAtStart()
	tu.applyLayout()
	return tu
}

// ribbonNumbers is each drawn pane's ribbon number from the TUI's plan.
func ribbonNumbers(tu *TUI) map[string]int {
	out := map[string]int{}
	for _, pr := range tu.plan.Panes {
		out[pr.Pane.Name()] = pr.Index
	}
	return out
}

func wantRibbons(t *testing.T, tu *TUI, when string, order ...string) {
	t.Helper()
	got := ribbonNumbers(tu)
	for i, n := range order {
		if got[n] != i+1 {
			t.Errorf("%s: %s's ribbon reads %d, want %d (ribbons %v)", when, n, got[n], i+1, got)
		}
	}
	for i := range tu.panes {
		if want := tu.agentsGridNumber(i) + 1; got[tu.panes[i].Name()] != want {
			t.Errorf("%s: %s's ribbon reads %d, the overlay %d", when, tu.panes[i].Name(), got[tu.panes[i].Name()], want)
		}
	}
}

// A grab between groups: qa2 carried into eng beside eng2, dropped, overlay
// closed. The ribbons read the new numbers at once (red before the fix:
// eng1 3, qa2 2 until a restart).
func TestAgentNumbers_ARibbonFollowsALiveGrabBetweenGroups(t *testing.T) {
	tu := liveGrabFleet(t)
	wantRibbons(t, tu, "at start", "qa1", "qa2", "eng1", "eng2", "pm", "super")
	openAgentsList(tu)
	tu.agents.selected = indexOfPane(tu, "qa2")
	pressAgents(tu, tcell.KeyEnter) // grab
	pressAgents(tu, tcell.KeyRight) // into eng, beside eng2
	pressAgents(tu, tcell.KeyEnter) // drop
	pressAgents(tu, tcell.KeyEscape)
	pressAgents(tu, tcell.KeyEscape)
	if tu.layoutState.GroupOf["qa2"] != "eng" {
		t.Fatalf("precondition: qa2 in %q, want eng", tu.layoutState.GroupOf["qa2"])
	}
	wantRibbons(t, tu, "after the grab", "qa1", "eng1", "qa2", "eng2", "pm", "super")
}

// A grab within a group: eng1 carried down below eng2.
func TestAgentNumbers_ARibbonFollowsALiveGrabWithinAGroup(t *testing.T) {
	tu := liveGrabFleet(t)
	openAgentsList(tu)
	tu.agents.selected = indexOfPane(tu, "eng1")
	pressAgents(tu, tcell.KeyEnter)
	pressAgents(tu, tcell.KeyDown)
	pressAgents(tu, tcell.KeyEnter)
	pressAgents(tu, tcell.KeyEscape)
	pressAgents(tu, tcell.KeyEscape)
	wantRibbons(t, tu, "after the grab", "qa1", "qa2", "eng2", "eng1", "pm", "super")
}

// A second window's arrangement is its own: planning there never reorders
// its panes by groups, and stamps nothing.
func TestAgentNumbers_ASecondWindowKeepsItsOwnPaneOrder(t *testing.T) {
	tu, _ := newTestTUIWithScreen("qa1", "pm", "eng1")
	tu.projectRoot = t.TempDir()
	tu.windowID = "window-2"
	tu.layoutState.Groups = []string{"core", "eng", "qa"}
	tu.layoutState.GroupOf = map[string]string{"pm": "core", "eng1": "eng", "qa1": "qa"}
	tu.applyLayout()
	var got []string
	for _, p := range tu.panes {
		got = append(got, p.Name())
		if p.(*Pane).FleetIdx() >= 0 {
			t.Errorf("%s was stamped in a second window", p.Name())
		}
	}
	if got[0] != "qa1" || got[1] != "pm" || got[2] != "eng1" {
		t.Fatalf("a second window's panes were reordered to %v", got)
	}
}
