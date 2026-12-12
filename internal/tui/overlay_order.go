package tui

// overlay_order.go: an agent's number is its place in the agents overlay,
// read down each column (a group), columns left to right, tiers top to bottom
// and remote machines last, the order the overlay draws them in (ini-jnb2).
// The panes are laid out in that order, and every consumer of the number (the
// pane ribbons, the overlay's number cell, its search and grab, Option+arrows,
// the list action behind status, patrol, the panel and the app) reads the one
// stamp applyOverlayOrder writes.

// overlayOrder returns t.panes' indices in the overlay's reading order: the
// overlay's own tier and column walk (agentsTierGroups), each column's members
// in pane order (which is how a move within a column is kept), then any pane
// no column holds.
func (t *TUI) overlayOrder() []int {
	members := t.groupMembersIn(nil)
	seen := make(map[int]bool, len(t.panes))
	out := make([]int, 0, len(t.panes))
	for _, tier := range t.agentsTierGroups(t.agentsAssignment(), t.agentsTiersActive()) {
		for _, g := range tier.groups {
			for _, i := range members[g] {
				if !seen[i] {
					seen[i] = true
					out = append(out, i)
				}
			}
		}
	}
	for i := range t.panes {
		if !seen[i] {
			out = append(out, i)
		}
	}
	return out
}

// applyOverlayOrder lays t.panes out in the overlay's order and numbers each
// local pane by its place in it. The overlay's selection stays on the agent it
// was on. Main goroutine.
func (t *TUI) applyOverlayOrder() {
	if len(t.panes) == 0 {
		t.publishAgentOrder()
		return
	}
	var selected string
	if t.agents.selected >= 0 && t.agents.selected < len(t.panes) {
		selected = agentKey(t.panes[t.agents.selected])
	}
	order := t.overlayOrder()
	reordered := make([]PaneView, len(order))
	for k, i := range order {
		reordered[k] = t.panes[i]
	}
	copy(t.panes, reordered)
	n := 0
	for i, p := range t.panes {
		if selected != "" && agentKey(p) == selected {
			t.agents.selected = i
		}
		if lp, ok := p.(*Pane); ok && !paneIsRemoteMachine(p) {
			lp.SetFleetIdx(n)
			n++
		}
	}
	t.publishAgentOrder()
}

// paneNumber is the 0-based number of panes[idx]: its stamp, or for a pane
// with none (a remote machine's), a place after every stamped number, in pane
// order among the unstamped, so no two agents share a number.
func paneNumber(panes []PaneView, idx int) int {
	p := panes[idx]
	if fn, ok := p.(fleetNumbered); ok && !paneIsRemoteMachine(p) {
		if i := fn.FleetIdx(); i >= 0 {
			return i
		}
	}
	maxStamped := -1
	for _, q := range panes {
		if fn, ok := q.(fleetNumbered); ok && !paneIsRemoteMachine(q) {
			if i := fn.FleetIdx(); i > maxStamped {
				maxStamped = i
			}
		}
	}
	rank := 0
	for j := 0; j < idx; j++ {
		q := panes[j]
		fn, ok := q.(fleetNumbered)
		if !ok || fn.FleetIdx() < 0 || paneIsRemoteMachine(q) {
			rank++
		}
	}
	return maxStamped + 1 + rank
}
