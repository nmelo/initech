// layout.go contains the rendering architecture: LayoutState captures layout
// intent, computeLayout produces a RenderPlan, and the render loop consumes
// the plan without making layout decisions.
//
// It also contains layout persistence: SaveLayout/LoadLayout/DeleteLayout
// serialize the persistent subset of LayoutState to .initech/layout.yaml.

package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// LayoutState captures the complete layout intent. It is the single authority
// on what the screen should look like. Trivially serializable to YAML for
// persistent layout.
type LayoutState struct {
	Mode     LayoutMode `yaml:"mode"`
	GridCols int        `yaml:"grid_cols"`
	GridRows int        `yaml:"grid_rows"`
	Zoomed   bool       `yaml:"zoomed,omitempty"`
	Focused  string     `yaml:"focused"` // Pane key, not index.
	// Hidden and Protected are a DERIVED PROJECTION of FleetState
	// (ini-9ka.10), not owned state. They are session-GLOBAL facts kept in
	// .initech/fleet-state.yaml; this struct is PER-WINDOW, so a copy stored
	// here is a read cache only. Refreshed store->memory and never the
	// reverse; never persisted (PersistentLayout carries neither); never
	// written directly -- route changes through TUI.setHidden/setProtected,
	// which go through FleetState so every window agrees. A direct write here
	// will not survive a reload, and a guardrail test asserts exactly that.
	Hidden    map[string]bool `yaml:"-"`
	Protected map[string]bool `yaml:"-"`
	Order     []string        `yaml:"order,omitempty"` // Pane keys in display order (from show command).
	Overlay   bool            `yaml:"overlay"`

	// GridExplicit is true when the user chose grid dimensions via :grid CxR
	// or Alt+2/Alt+3. When set, recalcGrid skips auto-recalculation so peer
	// updates and hot-adds don't overwrite the user's choice.
	GridExplicit bool `yaml:"grid_explicit,omitempty"`

	// Per-column and per-row proportional sizing (future).
	// nil means uniform. Values are relative weights (e.g., [60, 40] = 60%/40%).
	ColWeights []int `yaml:"col_weights,omitempty"`
	RowWeights []int `yaml:"row_weights,omitempty"`

	// Live mode: dynamic pane rotation by conviction score.
	// LivePinned is the same derived projection of FleetState as Hidden and
	// Protected above -- global, stored in fleet-state.yaml, cached here,
	// never persisted from this struct. Route changes through
	// TUI.setLiveSlot.
	LivePinned map[string]int `yaml:"-"`
	LiveSlots  []string       `yaml:"live_slots,omitempty"` // Current agent name per slot (updated by live engine).
	LiveAuto   bool           `yaml:"live_auto,omitempty"`  // True = auto-size grid from active agent count.

	// Agents-grid modal (ini-2rc): band membership. Groups is the ordered
	// list of band labels (top-to-bottom); GroupOf maps a pane key to its
	// band label. Deliberately NOT a per-band member list: within a band, a
	// pane's relative position is just its position in Order/t.panes, so a
	// same-band swap is an ordinary Order swap and a cross-band grab is
	// GroupOf reassignment plus an Order splice -- one flat source of truth
	// for ordering, Groups/GroupOf is a pure additive layer on top of it.
	Groups  []string          `yaml:"groups,omitempty"`
	GroupOf map[string]string `yaml:"group_of,omitempty"`

	// Split and Held are the split this layout sits under as layout.yaml
	// stores it (ini-aa8a): splitLive or splitFocus, and the pane key held on
	// the left. They are never the live truth, which is t.liveFocus and
	// t.focusSplitPrev: LoadLayout reports them from the file, Run restores
	// the split from them once, and persistableLayout derives them afresh for
	// every save.
	Split string `yaml:"-"`
	Held  string `yaml:"-"`
	// ListRows and ListCols are the live list split's grid (ini-3g39,
	// ini-3o4b). While the mode is on ListRows is above 0, and with
	// RightSetActive they make the right column a fixed ListCols x ListRows
	// grid (ListCols 0 means liveListDefaultCols). LoadLayout reports the
	// saved values here like Split and Held, and adoptLoadedSplit takes them
	// off again; outside the mode both are always 0.
	ListRows int `yaml:"-"`
	ListCols int `yaml:"-"`

	// Live focus split (ini-92wm, Option+Shift+F). When RightSetActive is
	// true in Layout2Col, the right column holds exactly RightSet (in order)
	// instead of every other pane, and the left column keeps its 40% even
	// when RightSet is empty. The live focus split refreshes RightSet each
	// tick; Option+f inside it freezes the set. Session-only: neither field
	// is in PersistentLayout, and the tags say so.
	RightSet       []string `yaml:"-"`
	RightSetActive bool     `yaml:"-"`

	// AgentsForm is layout.yaml's agents_form as the file holds it: read and
	// written back unchanged, never acted on (ini-cdgj; the rig panel has one
	// form), so an older initech sharing the file keeps its own behaviour.
	AgentsForm string `yaml:"-"`
	// PanelRows is the rig panel's box height in rows; 0 is the default
	// (ini-cdgj). layout.yaml stores it as panel_rows.
	PanelRows int `yaml:"-"`
}

// The two forms the Agents overlay had (ini-5d3), still the values an older
// initech writes to agents_form.
const (
	agentsFormFloating = "floating"
	agentsFormPinned   = "pinned"
)

// panelRowsMin is the least height panel_rows may hold; below it, or any
// value that is not a count of rows, reads as the default with one WARN.
const panelRowsMin = 3

// readPanelRows is the height a stored panel_rows means: absent is the
// default (0); panelRowsMin or more is itself; anything else is the default
// with one WARN naming it.
func readPanelRows(v int) int {
	if v == 0 || v >= panelRowsMin {
		return v
	}
	LogWarn("layout", "panel_rows is under 3; reading it as the default 8", "panel_rows", v)
	return 0
}

// RenderPlan is the complete set of instructions for one frame.
// Produced by computeLayout, consumed by the render loop.
type RenderPlan struct {
	Panes    []PaneRender // One entry per pane to draw (ordered).
	Dividers []Divider    // Vertical lines between pane columns.
	ScreenW  int
	ScreenH  int

	// ValidatedFocus is the name of the pane that actually receives input:
	// always a pane this plan draws, the one drawn as focused (ini-mos5).
	// May differ from LayoutState.Focused if that pane is hidden or not
	// drawn; applyLayout writes it back.
	ValidatedFocus string

	// Waiting is the live list split's boxes no agent fills (ini-3g39). They
	// keep their place in the fixed grid and draw nothing (ini-lpnu).
	Waiting []Region
}

// PaneRender describes how to render a single pane.
type PaneRender struct {
	Pane    PaneView
	Region  Region
	Index   int  // 1-based agent number: its place in the agents overlay (ini-jnb2).
	Focused bool // Receives keyboard input.
	Dimmed  bool // Render with reduced contrast.
}

// Divider describes a vertical or horizontal line between panes.
type Divider struct {
	X, Y     int
	Len      int
	Vertical bool
}

// computeLayout takes layout intent + pane list + screen dimensions and
// produces the complete render plan. ALL visibility, sizing, positioning,
// focus validation, and divider calculation lives here.
func computeLayout(state LayoutState, panes []PaneView, screenW, screenH int) RenderPlan {
	plan := RenderPlan{ScreenW: screenW, ScreenH: screenH}
	if len(panes) == 0 || screenW < 1 || screenH < 1 {
		return plan
	}

	// Build pane index map (1-based, from position in full pane list).
	// Uses paneKey for uniqueness (host:name for remote, name for local).
	paneIndex := make(map[string]int, len(panes))
	for i, p := range panes {
		paneIndex[agentKey(p)] = paneNumber(panes, i) + 1 // the overlay's number (ini-jnb2)
	}

	// 1. Filter visible panes (preserve order).
	visible := make([]PaneView, 0, len(panes))
	for _, p := range panes {
		if !state.Hidden[agentKey(p)] {
			visible = append(visible, p)
		}
	}
	if len(visible) == 0 {
		return plan
	}

	// 2. Validate focus. If the focused pane is hidden or unknown, snap to
	// the first visible pane.
	focus := state.Focused
	focusValid := false
	for _, p := range visible {
		if agentKey(p) == focus {
			focusValid = true
			break
		}
	}
	if !focusValid {
		focus = agentKey(visible[0])
	}

	// 3. Compute regions based on layout mode.
	var regions []Region
	n := len(visible)

	if state.Zoomed || state.Mode == LayoutFocus {
		// Single pane: find the focused one, give it the full screen.
		regions = []Region{{X: 0, Y: 0, W: screenW, H: screenH}}
		for _, p := range visible {
			if agentKey(p) == focus {
				plan.Panes = append(plan.Panes, PaneRender{
					Pane:    p,
					Region:  regions[0],
					Index:   paneIndex[agentKey(p)],
					Focused: true,
					Dimmed:  false,
				})
				break
			}
		}
		plan.ValidatedFocus = focus
		return plan
	}

	switch state.Mode {
	case LayoutLive:
		// Live mode: reorder visible panes by slot assignment.
		// If LiveSlots is pre-computed (persistent engine on TUI), use it directly.
		// Otherwise fall back to stateless liveTickSlots (tests, first frame).
		slotNames := state.LiveSlots
		if len(slotNames) == 0 {
			slotNames = liveTickSlots(visible, state.LivePinned, state.GridCols*state.GridRows)
		}
		reordered := make([]PaneView, 0, len(slotNames))
		paneByKey := make(map[string]PaneView, len(visible))
		for _, p := range visible {
			paneByKey[agentKey(p)] = p
		}
		for _, name := range slotNames {
			if p, ok := paneByKey[name]; ok {
				reordered = append(reordered, p)
			}
		}
		visible = reordered
		n = len(visible)
		// Re-validate focus against the live-visible set. An evicted agent
		// passes the earlier focus validation (not hidden) but is not in the
		// render plan. Snap focus to the first visible pane if the current
		// focus is not in the live-visible set.
		focusInLive := false
		for _, p := range visible {
			if agentKey(p) == focus {
				focusInLive = true
				break
			}
		}
		if !focusInLive && len(visible) > 0 {
			focus = agentKey(visible[0])
		}
		liveCols, liveRows := state.GridCols, state.GridRows
		if state.LiveAuto {
			liveCols, liveRows = autoGrid(n)
		}
		regions = gridRegions(liveCols, liveRows, n, screenW, screenH,
			state.ColWeights, state.RowWeights)
	case LayoutGrid:
		regions = gridRegions(state.GridCols, state.GridRows, n, screenW, screenH,
			state.ColWeights, state.RowWeights)
	case Layout2Col:
		// Reorder so the focused pane is first: calcMainVertical is purely
		// positional (region 0 is the big slot), and the focused pane must
		// always land there for Option+F's promotion to work (ini-vtki).
		// Mirrors the LayoutLive reorder above; uses the already-validated
		// `focus`, so a focused pane that was hidden/removed is handled for
		// free (it was already snapped to visible[0] in step 2).
		reordered := make([]PaneView, 0, len(visible))
		var focusedPane PaneView
		for _, p := range visible {
			if agentKey(p) == focus {
				focusedPane = p
			} else {
				reordered = append(reordered, p)
			}
		}
		if state.RightSetActive {
			// Live focus split (ini-92wm): the right column is RightSet only,
			// in its order. A pane not in the set is simply not drawn — it is
			// still listed in the agents overlay and status, as a live
			// eviction is.
			byKey := make(map[string]PaneView, len(reordered))
			for _, p := range reordered {
				byKey[agentKey(p)] = p
			}
			right := make([]PaneView, 0, len(state.RightSet))
			for _, k := range state.RightSet {
				if p, ok := byKey[k]; ok {
					right = append(right, p)
				}
			}
			if state.ListRows > 0 {
				// Live list split (ini-3g39): the boxes are fixed by the row
				// count, never by how many are filled; the ones left over
				// are drawn as waiting tiles.
				cols := state.ListCols
				if cols < 1 {
					cols = liveListDefaultCols
				}
				boxes := cols * state.ListRows
				if len(right) > boxes {
					right = right[:boxes]
				}
				all := calcLiveListSplit(cols, state.ListRows, screenW, screenH)
				cells := all[1:]
				visible, regions = right, cells[:len(right)]
				if focusedPane != nil {
					visible = append([]PaneView{focusedPane}, right...)
					regions = append([]Region{all[0]}, regions...)
				}
				plan.Waiting = cells[len(right):]
				n = len(visible)
				break
			}
			visible = right
			if focusedPane != nil {
				visible = append([]PaneView{focusedPane}, right...)
			}
			n = len(visible)
			regions = calcLiveFocusSplit(n, screenW, screenH)
			break
		}
		if focusedPane != nil {
			visible = append([]PaneView{focusedPane}, reordered...)
		}
		regions = calcMainVertical(n, screenW, screenH)
	default:
		regions = gridRegions(state.GridCols, state.GridRows, n, screenW, screenH,
			state.ColWeights, state.RowWeights)
	}

	// 4. Assign regions to panes. Set focus and dimmed flags.
	for i, p := range visible {
		if i >= len(regions) {
			break
		}
		pk := agentKey(p)
		plan.Panes = append(plan.Panes, PaneRender{
			Pane:    p,
			Region:  regions[i],
			Index:   paneIndex[pk],
			Focused: pk == focus,
			Dimmed:  pk != focus,
		})
	}

	// 4b. THE PANE THAT GETS THE KEYS IS THE PANE DRAWN AS FOCUSED (ini-mos5).
	// Focus was validated against the visible panes, but a mode may draw
	// fewer: live evicts agents from its slots, and an explicit grid smaller
	// than the fleet drops the panes past cols x rows. A focus left on an
	// undrawn pane highlighted nothing (or another pane) while every key went
	// to the undrawn one. So the focus is decided here, against what this
	// plan draws: if the focused pane is not drawn, it moves to the first
	// drawn pane, which is highlighted, and that value is what applyLayout
	// writes back.
	if len(plan.Panes) > 0 {
		drawn := false
		for _, pr := range plan.Panes {
			if pr.Focused {
				drawn = true
				break
			}
		}
		if !drawn {
			plan.Panes[0].Focused, plan.Panes[0].Dimmed = true, false
			focus = agentKey(plan.Panes[0].Pane)
		}
		plan.ValidatedFocus = focus
	}

	// 5. Compute dividers from region boundaries (per row).
	plan.Dividers = computeDividers(plan.Panes)

	return plan
}

// gridRegions computes regions for a grid layout with optional weighted sizing.
// If colWeights or rowWeights are nil, sizing is uniform.
func gridRegions(cols, rows, numPanes, screenW, screenH int,
	colWeights, rowWeights []int) []Region {
	if numPanes <= 0 || cols <= 0 || rows <= 0 {
		return nil
	}

	// Number of rows actually needed.
	actualRows := (numPanes + cols - 1) / cols
	if actualRows > rows {
		actualRows = rows
	}

	// Row heights.
	rowHeights := distributeWeighted(screenH, actualRows, rowWeights)

	regions := make([]Region, 0, numPanes)
	y := 0
	placed := 0
	for r := 0; r < actualRows && placed < numPanes; r++ {
		h := rowHeights[r]

		// How many panes in this row?
		colsThisRow := cols
		remaining := numPanes - placed
		if remaining < cols {
			colsThisRow = remaining
		}

		// Column widths for this row.
		// For the last (partial) row, recalculate weights for fewer columns.
		var weights []int
		if colWeights != nil && colsThisRow == cols {
			weights = colWeights
		}
		colWidths := distributeWeighted(screenW, colsThisRow, weights)

		x := 0
		for c := 0; c < colsThisRow; c++ {
			w := colWidths[c]
			ownedW := w
			if c < colsThisRow-1 {
				// Reserve this column's LAST cell as the gutter for the
				// divider computeDividers draws to this pane's right (ini-czi:
				// contiguous tiling left no gap, so the divider landed on and
				// erased this pane's real last column). x still advances by
				// the FULL w so the next column's start is unchanged and the
				// reserved cell -- computeDividers' existing X = nextX-1 --
				// falls on a column this pane no longer claims.
				ownedW = w - 1
				if ownedW < 1 {
					ownedW = 1
				}
			}
			regions = append(regions, Region{X: x, Y: y, W: ownedW, H: h})
			x += w
			placed++
		}
		y += h
	}
	return regions
}

// distributeWeighted distributes total across n items, using weights if
// provided. If weights is nil or wrong length, distributes uniformly.
func distributeWeighted(total, n int, weights []int) []int {
	if n <= 0 {
		return nil
	}
	sizes := make([]int, n)

	if len(weights) == n {
		// Proportional distribution.
		sum := 0
		for _, w := range weights {
			sum += w
		}
		if sum <= 0 {
			sum = n // fallback to uniform
			weights = nil
		}
		if weights != nil {
			remaining := total
			for i, w := range weights {
				if i == n-1 {
					sizes[i] = remaining
				} else {
					sizes[i] = total * w / sum
					remaining -= sizes[i]
				}
			}
			return sizes
		}
	}

	// Uniform distribution.
	base := total / n
	extra := total - base*n
	for i := 0; i < n; i++ {
		sizes[i] = base
		if i < extra {
			sizes[i]++
		}
	}
	return sizes
}

// computeDividers generates vertical divider lines between pane columns.
// Each row may have different column boundaries (last row can be wider).
func computeDividers(panes []PaneRender) []Divider {
	if len(panes) < 2 {
		return nil
	}

	// Group panes by row (same Y AND H -- not Y alone). In Layout2Col the
	// full-height left pane shares Y=0 with the top grid row but has a
	// different H (screenH vs. the row's own height); keying on Y alone let
	// whichever pane arrived first set rowInfo.h for the whole group, so the
	// left pane (always first, as regions[0]) poisoned every top-row
	// divider's length to screenH, running dividers through the row below
	// (ini-mdj5). The left pane's own X=0 already excludes it from
	// contributing an xs entry (guard below), so keying on (Y,H) separates
	// it from the top row's group with no other change needed.
	type rowKey struct{ y, h int }
	type rowInfo struct {
		y, h int
		xs   []int
	}
	rowMap := make(map[rowKey]*rowInfo)
	for _, pr := range panes {
		r := pr.Region
		k := rowKey{r.Y, r.H}
		ri, ok := rowMap[k]
		if !ok {
			ri = &rowInfo{y: r.Y, h: r.H}
			rowMap[k] = ri
		}
		if r.X > 0 {
			ri.xs = append(ri.xs, r.X)
		}
	}

	var dividers []Divider
	for _, ri := range rowMap {
		for _, x := range ri.xs {
			dividers = append(dividers, Divider{
				X:        x - 1,
				Y:        ri.y,
				Len:      ri.h,
				Vertical: true,
			})
		}
	}
	return dividers
}

// DefaultLayoutState creates a LayoutState with auto-calculated grid
// dimensions for the given pane names.
func DefaultLayoutState(paneNames []string) LayoutState {
	cols, rows := autoGrid(len(paneNames))
	focused := ""
	if len(paneNames) > 0 {
		focused = paneNames[0]
	}
	// Super is protected by default (coordination hub, never auto-suspended).
	protected := make(map[string]bool)
	for _, name := range paneNames {
		if name == "super" {
			protected[name] = true
		}
	}
	return LayoutState{
		Mode:      LayoutGrid,
		GridCols:  cols,
		GridRows:  rows,
		Focused:   focused,
		Hidden:    make(map[string]bool),
		Protected: protected,
		Overlay:   true,
	}
}

// ── Layout Persistence ──────────────────────────────────────────────

// PersistentLayout is the subset of LayoutState that survives sessions.
// Focused pane is deliberately excluded (momentary choice, not a preference),
// and so are weights.
type PersistentLayout struct {
	Grid         string `yaml:"grid"`                    // e.g. "3x2"
	GridExplicit bool   `yaml:"grid_explicit,omitempty"` // True = user chose CxR explicitly; don't auto-resize.
	// Hidden/Protected/DepPinned/LivePinned are LEGACY (pre-ini-9ka.10).
	// These global facts now live in .initech/fleet-state.yaml. They remain
	// declared so the loader can still PARSE an old file -- import-once reads
	// them exactly once, when fleet-state.yaml is absent -- but SaveLayout no
	// longer populates them, so they are never written again. Old files keep
	// their copies as dead data forever: the file is never rewritten to strip
	// them (adoption-in-place, ini-9ka.3), because a rewrite opens a window in
	// which the operator's state can be lost and stripping buys nothing.
	Hidden     []string          `yaml:"hidden,omitempty"`
	Protected  []string          `yaml:"protected,omitempty"`
	DepPinned  []string          `yaml:"pinned,omitempty"`
	Order      []string          `yaml:"order,omitempty"`       // Pane keys in display order (from show command).
	Mode       string            `yaml:"mode"`                  // "grid", "focus", "main", "live"
	LivePinned map[string]int    `yaml:"live_pinned,omitempty"` // Legacy; see above.
	LiveAuto   bool              `yaml:"live_auto,omitempty"`   // True = auto-size grid from active agent count.
	Groups     []string          `yaml:"groups,omitempty"`      // Agents-grid band labels, in order.
	GroupOf    map[string]string `yaml:"group_of,omitempty"`    // Pane key -> band label.
	// Split and Held are written only while a split is on (ini-aa8a); mode,
	// grid, grid_explicit and live_auto are then the layout UNDERNEATH it,
	// the one its second press restores. Last in the struct and omitempty, so
	// a file saved with no split is byte for byte what v2.25.4 wrote, and an
	// older initech reading a newer file ignores both (non-strict decode).
	Split string `yaml:"split,omitempty"` // splitLive, splitFocus or splitList.
	Held  string `yaml:"held,omitempty"`  // Pane key on the split's left.
	// ListRows is the live list split's row count, written only while that
	// split is on (ini-3g39). Absent means liveListDefaultRows.
	ListRows int `yaml:"list_rows,omitempty"`
	// ListCols is its column count, with the same lifecycle (ini-3o4b):
	// written only while the split is on; absent means liveListDefaultCols.
	ListCols int `yaml:"list_cols,omitempty"`
	// Overlay is whether the Agents overlay is shown (ini-ye1x). Every save
	// writes it, true or false; a file without it (written before the key
	// existed) loads shown, and an older initech ignores it.
	Overlay *bool `yaml:"overlay,omitempty"`
	// AgentsForm is kept as the file had it (ini-cdgj): never acted on, so
	// an older initech reading the file keeps its own form.
	AgentsForm string `yaml:"agents_form,omitempty"`
	// PanelRows is the rig panel's box height (ini-cdgj); absent is 8. An
	// older initech ignores it.
	PanelRows int `yaml:"panel_rows,omitempty"`
}

// The two splits layout.yaml can carry (ini-aa8a).
const (
	splitLive  = "live"  // Option+Shift+F, the live focus split.
	splitFocus = "focus" // Option+f, the plain Focus split.
	splitList  = "list"  // Option+Shift+L, the live list split (ini-3g39).
)

// layoutDir returns the .initech directory path under projectRoot.
func layoutDir(projectRoot string) string {
	return filepath.Join(projectRoot, ".initech")
}

// layoutPath returns THE layout file for a project: one file, project-scoped.
//
// A VIEWER'S ARRANGEMENT IS SESSION-SCOPED BY DESIGN and starts fresh on every
// attach. That is a decision, not a gap: ini-9ka.3 added a per-window layout
// file API, ini-i7fr's census then proved those files were never written or
// read in ANY release (the only writer resolved the empty window identity, so
// every window shared this one path), and on 2026-08-13 the operator chose to
// make reality official rather than build the memory. The dated reversal, with
// the declined alternative named, is recorded in
// pm/specs/multi-monitor-windows.md; the retirement is ini-qodm.
//
// So there is no per-window layout file, no window identity in this path, and
// nothing to migrate. What a viewer DOES keep across a restart is fleet-scoped
// state -- band membership and group assignment -- which lives in the
// authority's stores and reaches the viewer by the follower read path
// (ini-la97). Arrangement is the part that resets.
func layoutPath(projectRoot string) string {
	return filepath.Join(layoutDir(projectRoot), "layout.yaml")
}

// windowAliasKeyRe matches group_of keys written under the WINDOW-ALIAS
// family -- xq4r's exact irregular trio (window1:, window-N:, windowN:) as a
// key prefix. Only viewer panes ever carry these hosts, and a viewer pane is
// an alias of a window-1 agent, never a distinct one. Cross-machine hosts
// (workbench:) are distinct agents and MUST NOT match.
// Built from windowAliasHostPattern (window_display.go) so the irregular
// family has ONE spelling anchored two ways -- as a whole host there, as a key
// prefix here -- rather than two patterns that can drift apart (ini-9isx).
var windowAliasKeyRe = regexp.MustCompile(`^` + windowAliasHostPattern + `:(.+)$`)

// normalizeGroupOfKeys collapses window-alias-prefixed group_of keys onto the
// canonical bare agent name. Bare wins a conflict (logged once per agent at
// WARN, naming both values); an agent present ONLY under a prefixed key keeps
// its group under the bare name rather than being dropped.
func normalizeGroupOfKeys(in map[string]string) (map[string]string, bool) {
	if len(in) == 0 {
		return in, false
	}
	out := make(map[string]string, len(in))
	healed := false
	// Bare keys first, so the conflict rule is order-independent.
	for k, v := range in {
		if !windowAliasKeyRe.MatchString(k) {
			out[k] = v
		}
	}
	for k, v := range in {
		m := windowAliasKeyRe.FindStringSubmatch(k)
		if m == nil {
			continue
		}
		healed = true
		bare := m[1]
		if existing, ok := out[bare]; ok {
			if existing != v {
				LogWarn("layout", "group_of identity-family conflict; bare key wins",
					"agent", bare, "bare_group", existing, "aliased_group", v, "aliased_key", k)
			}
			continue
		}
		out[bare] = v
	}
	return out, healed
}

// stampFleetThenApplyOrder stamps each local pane's fleet-canonical number
// from its CREATION position, then applies the window's saved arrangement.
//
// The sequence is the contract (ini-6m4): panes arrive here in creation
// (config) order, which is also what the window server snapshots and serves to
// viewers as the ordered hello_ok list -- so every window's modal numbers from
// the same sequence. Stamping AFTER the reorder would bake this window's saved
// arrangement into the "canonical" numbers, quietly recreating the two-windows-
// two-numberings bug whenever a layout file exists. One function rather than
// two calls in Run so the order of the two steps is a testable property
// instead of a line-adjacency hope.
func stampFleetThenApplyOrder(panes []PaneView, order []string) {
	for i, p := range panes {
		if lp, ok := p.(*Pane); ok {
			lp.SetFleetIdx(i)
		}
	}
	if len(order) > 0 {
		reorderPanes(panes, order)
	}
}

// formatGrid renders a grid for disk through clampGrid, so no caller -- present
// or future -- writes one the next load rejects (ini-g242).
func formatGrid(cols, rows int) string {
	c, r := clampGrid(cols, rows)
	return fmt.Sprintf("%dx%d", c, r)
}

// SaveLayout writes the layout state to .initech/layout.yaml using atomic write
// (temp file + rename) to prevent corruption. Creates .initech/ if it doesn't exist.
//
// The layout file is ONE file per project (ini-qodm).
func SaveLayout(projectRoot string, state LayoutState) error {
	// The save's number, taken with its content (state, which the caller
	// snapshotted on the main goroutine).
	ticket := takeSaveTicket(layoutPath(projectRoot))
	// WRITE GUARD (ini-qkwc AC4): no window-alias key ever persists again,
	// regardless of which future caller built the map. Read-side healing
	// without this is a leak with a mop -- a viewer whose paneKeys carry the
	// window1: host would re-contaminate its file on every save.
	normalizedGroupOf, _ := normalizeGroupOfKeys(state.GroupOf)
	pl := PersistentLayout{
		Grid:         formatGrid(state.GridCols, state.GridRows),
		GridExplicit: state.GridExplicit,
		Mode:         layoutModeToString(state.Mode),
		Order:        state.Order,
		LiveAuto:     state.LiveAuto,
		Groups:       state.Groups,
		GroupOf:      normalizedGroupOf,
		Split:        state.Split,
		Held:         state.Held,
		ListRows:     state.ListRows,
		ListCols:     state.ListCols,
		Overlay:      &state.Overlay,
		AgentsForm:   state.AgentsForm,
		PanelRows:    state.PanelRows,
	}
	// Hidden/Protected/LivePinned are deliberately NOT written: they are
	// session-global and live in fleet-state.yaml (ini-9ka.10). A layout file
	// carries arrangement only.

	dir := layoutDir(projectRoot)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create .initech/: %w", err)
	}

	data, err := yaml.Marshal(&pl)
	if err != nil {
		return fmt.Errorf("marshal layout: %w", err)
	}

	// Atomic write: write to temp file, then rename. The staging path is
	// derived from the PER-WINDOW path, not the shared project path: two
	// windows saving concurrently would otherwise stage through the same
	// .tmp and rename over each other, cross-contaminating final files that
	// look independent by name (ini-9ka.3).
	if err := writeFileAtomic(ticket, data, 0600); err != nil {
		return fmt.Errorf("write layout: %w", err)
	}
	return nil
}

// LoadLayout reads .initech/layout.yaml and merges it into a LayoutState.
// The caller passes the currently known pane keys. Unknown remote pane keys
// (host:name) are preserved so delayed peer reconnects can reuse saved hidden
// and order preferences, while stale local-only names are filtered out.
// Returns false if the file doesn't exist, is empty, contains invalid YAML,
// or would result in all currently known panes hidden.
// The layout file is ONE file per project (ini-qodm).
func LoadLayout(projectRoot string, paneKeys []string) (LayoutState, bool) {
	return LoadLayoutFor(projectRoot, paneKeys, true)
}

// LoadLayoutFor is LoadLayout for a process that owns the file (window 1) or
// does not (a second window). Only the owner sets aside a file that does not
// parse at all, and only the owner saves a heal: a viewer's load never writes
// layout.yaml. Field-level repairs are the same for both.
func LoadLayoutFor(projectRoot string, paneKeys []string, owner bool) (LayoutState, bool) {
	data, err := os.ReadFile(layoutPath(projectRoot))
	if err != nil {
		return LayoutState{}, false
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return LayoutState{}, false
	}

	var pl PersistentLayout
	if err := yaml.Unmarshal(data, &pl); err != nil {
		// A file that does not parse at all is set aside, so the next save
		// does not overwrite the operator's file; the window starts on
		// defaults as before.
		if owner {
			setAsideStateFile("layout", layoutPath(projectRoot), fmt.Errorf("%w: %v", errStateUnparseable, err))
		}
		return LayoutState{}, false
	}
	// Canonicalize BEFORE any field is consumed. Healing later would leave
	// every field that was already read carrying the aliased form -- which is
	// how the order field escaped ini-qkwc's fence in the first place.
	healed := normalizePersistedIdentities(&pl)

	// Parse grid dimensions.
	// A GRID THE LOADER CANNOT USE LOSES ONLY THE GRID (ini-g242). This used
	// to return false, and a false here discards the WHOLE file -- groups,
	// membership, order and mode -- to be replaced by role-catalog defaults.
	// The operator lost six hand-built groups that way on every other restart.
	// The grid is the one field that is always recomputable; nothing else is.
	cols, rows, ok := parseGrid(pl.Grid, len(paneKeys))
	if !ok {
		LogWarn("layout", "saved grid unreadable; recomputing it and keeping the rest of the layout", "grid", pl.Grid)
		cols, rows = autoGrid(len(paneKeys))
	}

	// Build known pane set for filtering stale references.
	known := make(map[string]bool, len(paneKeys))
	for _, name := range paneKeys {
		known[name] = true
	}

	// pl.Hidden / pl.Protected / pl.DepPinned / pl.LivePinned are LEGACY dead
	// data (ini-9ka.10). They are still PARSED so importLegacyFleetState can
	// read them exactly once, but they are deliberately NOT consumed here:
	// these are session-global facts owned by fleet-state.yaml, and the TUI
	// projects them onto LayoutState after this returns. Consuming them would
	// be actively wrong twice over -- an old file's stale hidden set would
	// briefly overwrite the global truth, and the all-hidden guard below would
	// reject a perfectly good arrangement on the strength of data that no
	// longer governs anything.
	hidden := make(map[string]bool)
	protected := make(map[string]bool)
	currentHiddenCount := 0

	// Edge case: all currently known panes hidden -> nonsensical, fall back to defaults.
	if len(paneKeys) > 0 && currentHiddenCount >= len(paneKeys) {
		return LayoutState{}, false
	}

	// Determine visible count for grid auto-recalc.
	visCount := len(paneKeys) - currentHiddenCount
	mode := stringToLayoutMode(pl.Mode)

	// If grid can't hold visible panes, auto-recalculate.
	// Skip for live mode: the grid is a viewport, intentionally smaller
	// than total agents — conviction scoring rotates the rest.
	if mode != LayoutLive && cols*rows < visCount {
		cols, rows = autoGrid(visCount)
	}

	focused := ""
	if len(paneKeys) > 0 {
		focused = paneKeys[0]
	}

	// Preserve remote pane-key placeholders in the saved order so later peer
	// reconnects can slot remote panes back into position. Stale local-only
	// names are dropped. Currently known panes not present in the saved order
	// are appended.
	var order []string
	if len(pl.Order) > 0 {
		orderSet := make(map[string]bool)
		for _, name := range pl.Order {
			if shouldKeepPersistedPaneKey(name, known) && !orderSet[name] {
				order = append(order, name)
				orderSet[name] = true
			}
		}
		for _, name := range paneKeys {
			if !orderSet[name] {
				order = append(order, name)
			}
		}
	}

	// GroupOf: same staleness filter as Hidden/Protected/Order. Groups is
	// then pruned to labels that still have at least one surviving member --
	// the same "no empty bands surface" invariant the agents-grid modal
	// enforces on close, applied here too since a stale-key filter is
	// exactly the other way a band can end up empty (ini-2rc).
	// NORMALIZE THE IDENTITY FAMILY FIRST (ini-qkwc, the xq4r class one store
	// over): group_of may hold window-alias-prefixed keys ("window1:eng1")
	// alongside bare ones, written by a viewer whose paneKeys carry the host
	// alias. Those are the SAME agents, not distinct ones -- and resolving
	// them per-window split the fleet: window 1 read the bare family, window
	// 2 read the prefixed family, and agents whose prefixed keys pointed at a
	// group absent from the groups list silently vanished from the viewer's
	// modal. Bare wins a conflict (it is what window 1 writes today), logged
	// once at WARN. Cross-machine host prefixes (workbench:eng1) are REAL
	// distinct agents and pass through untouched.
	normalized := pl.GroupOf

	var groupOf map[string]string
	memberCount := make(map[string]int)
	for name, label := range normalized {
		// Cross-machine keys never load a group: machine sections are derived
		// per frame, and a persisted group routes the pane to a window that
		// has no stream for it — it renders NOWHERE (support:pm, 2026-08-15).
		// Window-alias keys were normalized to bare above, so any ':' left
		// here is a real machine prefix.
		if strings.Contains(name, ":") {
			continue
		}
		if shouldKeepPersistedPaneKey(name, known) {
			if groupOf == nil {
				groupOf = make(map[string]string)
			}
			groupOf[name] = label
			memberCount[label]++
		}
	}
	var groups []string
	inGroups := make(map[string]bool)
	for _, label := range pl.Groups {
		if memberCount[label] > 0 {
			groups = append(groups, label)
			inGroups[label] = true
		}
	}
	// DEAD-GROUP RULE (ini-qkwc AC3, surfacing chosen over swallowing): a
	// group referenced by a surviving group_of entry but absent from the
	// groups list is APPENDED, sorted for stability -- the operator grouped
	// those agents deliberately, and the alternative was agents silently
	// missing from the modal.
	var resurfaced []string
	for label, n := range memberCount {
		if n > 0 && !inGroups[label] {
			resurfaced = append(resurfaced, label)
		}
	}
	sort.Strings(resurfaced)
	groups = append(groups, resurfaced...)

	// PERSIST THE HEAL ONCE (ini-m495's rule applied to this store): the
	// loading window owns its layout file, so writing the normalized form
	// back is per-window property, not shared session state -- civ satisfied
	// by ownership. Without this the heal re-runs and re-logs on every load
	// forever, and the disk form never converges.
	if healed && owner {
		pl.GroupOf = normalized
		ticket := takeSaveTicket(layoutPath(projectRoot))
		if data, err := yaml.Marshal(&pl); err == nil {
			if err := writeFileAtomic(ticket, data, 0600); err != nil {
				LogWarn("layout", "could not persist group_of heal; will re-heal next load", "err", err)
			}
		}
	}

	return LayoutState{
		Mode:         mode,
		GridCols:     cols,
		GridRows:     rows,
		GridExplicit: pl.GridExplicit,
		Focused:      focused,
		Hidden:       hidden,
		Protected:    protected,
		Order:        order,
		Overlay:      pl.Overlay == nil || *pl.Overlay, // Absent: shown (ini-ye1x).
		LiveAuto:     pl.LiveAuto,
		Groups:       groups,
		GroupOf:      groupOf,
		Split:        pl.Split,
		Held:         pl.Held,
		ListRows:     pl.ListRows,
		ListCols:     pl.ListCols,
		AgentsForm:   pl.AgentsForm,
		PanelRows:    readPanelRows(pl.PanelRows),
	}, true
}

// shouldKeepPersistedPaneKey reports whether a saved pane identifier should
// survive LoadLayout filtering. Current panes are always kept. Unknown remote
// pane keys are also kept so saved layout preferences survive delayed peer
// reconnects.
func shouldKeepPersistedPaneKey(name string, known map[string]bool) bool {
	if known[name] {
		return true
	}
	return strings.Contains(name, ":")
}

// DeleteLayout removes .initech/layout.yaml. Returns nil if the file
// doesn't exist (idempotent).
//
// The layout file is ONE file per project (ini-qodm).
func DeleteLayout(projectRoot string) error {
	err := os.Remove(layoutPath(projectRoot))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// reorderPanes rearranges the panes slice to match the given order.
// Names in order that don't match a pane are skipped. Panes not in order
// are appended at the end in their current relative order.
func reorderPanes(panes []PaneView, order []string) {
	if len(order) == 0 {
		return
	}
	// Snapshot the original order before mutating. Without this, panes not
	// in the explicit order would be appended in random map iteration order,
	// causing non-deterministic positioning for hot-added panes or incomplete
	// order lists loaded from a prior session.
	orig := make([]PaneView, len(panes))
	copy(orig, panes)

	byKey := make(map[string]PaneView, len(panes))
	for _, p := range panes {
		byKey[agentKey(p)] = p
	}
	placed := make(map[string]bool, len(order))
	idx := 0
	for _, name := range order {
		if p, ok := byKey[name]; ok && !placed[name] {
			panes[idx] = p
			placed[name] = true
			idx++
		}
	}
	// Append unspecified panes in their original slice order.
	for _, p := range orig {
		pk := agentKey(p)
		if !placed[pk] {
			panes[idx] = p
			placed[pk] = true
			idx++
		}
	}
}

// layoutModeToString converts a LayoutMode to its YAML string.
func layoutModeToString(m LayoutMode) string {
	switch m {
	case LayoutFocus:
		return "focus"
	case LayoutGrid:
		return "grid"
	case Layout2Col:
		return "main"
	case LayoutLive:
		return "live"
	default:
		return "grid"
	}
}

// stringToLayoutMode converts a YAML string to a LayoutMode.
func stringToLayoutMode(s string) LayoutMode {
	switch s {
	case "focus":
		return LayoutFocus
	case "grid":
		return LayoutGrid
	case "main":
		return Layout2Col
	case "live":
		return LayoutLive
	default:
		return LayoutGrid
	}
}

// LoadFleetScopedLayout reads ONLY the fleet-scoped fields of the layout store:
// the band universe and the agent -> band map, exactly as persisted, under
// their canonical bare-name keys.
//
// It deliberately does NOT go through LoadLayout. That path filters
// persisted keys against the caller's own known pane keys, which is correct for
// adopting an ARRANGEMENT (a stale local name should not linger) and actively
// wrong for reading FLEET state: a viewer's pane keys are alias-prefixed
// presentation identities, so the filter drops every canonically-keyed
// membership entry and the viewer sees no membership at all (ini-la97 round 2,
// found by qa1). Fleet-scoped state is read as written; the caller maps it onto
// its own panes by canonical name.
//
// Read-only by construction: it opens the file and returns values. ok is false
// for a missing, empty, or unparseable store, so a caller can keep what it has
// rather than blanking on a transient failure.
func LoadFleetScopedLayout(projectRoot string) (groups []string, groupOf map[string]string, ok bool) {
	data, err := os.ReadFile(layoutPath(projectRoot))
	if err != nil || len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil, false
	}
	var pl PersistentLayout
	if err := yaml.Unmarshal(data, &pl); err != nil {
		return nil, nil, false
	}
	// Normalize in memory ONLY. Both loaders unmarshal the same file, so a
	// canonicalization on one and not the other is the per-field-fence shape
	// this bead removes -- but this loader must not PERSIST the result the way
	// LoadLayout does: followers call it, and a viewer writing
	// project-root state is exactly what ini-la97 closed. Convergence is the
	// authority's job, on its own load.
	normalizePersistedIdentities(&pl)
	return pl.Groups, pl.GroupOf, true
}

// normalizePersistedIdentities extends the ini-qkwc group_of heal to EVERY
// identity-bearing field of the store (ini-yc03).
//
// qkwc healed group_of and left order untouched, and the class promptly walked
// into the unfenced field: ini-i7fr froze a live store whose order was
// entirely window1:-prefixed. Fencing one field at a time is the pattern this
// bead ends, so the heal now covers the whole store and a new identity-bearing
// field is added HERE rather than growing a second heal beside it.
//
// It reports whether anything changed, so the caller can apply ini-m495's
// convergence rule: persist once, and the next load finds a clean file and
// heals nothing. A heal that never persists re-heals and re-logs forever --
// measured on the assignment store in ini-i7fr, where the same normalization
// re-fired every two seconds for hours.
//
// Cross-machine host prefixes are DISTINCT agents and pass through untouched;
// that boundary is drawn once, in canonicalStoreKey.
func normalizePersistedIdentities(pl *PersistentLayout) bool {
	healed := false
	if out, h := normalizeGroupOfKeys(pl.GroupOf); h {
		pl.GroupOf = out
		healed = true
	}
	if out, h := dedupeGroupLabels(pl.Groups); h {
		pl.Groups = out
		healed = true
	}
	if out, h := normalizeKeyList(pl.Order); h {
		pl.Order = out
		healed = true
	}
	// The legacy global fields are dead data (ini-9ka.10) but are still PARSED
	// for import-once, so an alias in them would be imported into live state.
	for _, f := range []*[]string{&pl.Hidden, &pl.Protected, &pl.DepPinned} {
		if out, h := normalizeKeyList(*f); h {
			*f = out
			healed = true
		}
	}
	if len(pl.LivePinned) > 0 {
		out := make(map[string]int, len(pl.LivePinned))
		for k, v := range pl.LivePinned {
			c := canonicalStoreKey(k)
			if c != k {
				healed = true
			}
			if _, dup := out[c]; !dup {
				out[c] = v
			}
		}
		pl.LivePinned = out
	}
	return healed
}

// normalizeKeyList canonicalizes a list of agent keys, preserving order and
// collapsing the duplicates a strip can create (two forms of one agent become
// one identity, and one slot in the arrangement rather than two).
func normalizeKeyList(keys []string) ([]string, bool) {
	if len(keys) == 0 {
		return keys, false
	}
	out := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	healed := false
	for _, k := range keys {
		c := canonicalStoreKey(k)
		if c != k {
			healed = true
		}
		if seen[c] {
			healed = true
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out, healed
}

// dedupeGroupLabels removes later occurrences of a duplicate group label,
// keeping the first (ini-9y3s).
//
// EVERY LOOKUP ALREADY RESOLVES TO THE FIRST OCCURRENCE, which is the bug:
// two bands sharing a label make create/rename/move/delete on "the second
// one" silently act on the first instead. So there is nothing to merge that
// is not already merged -- GroupOf is a flat agent -> label STRING map with
// no field recording which physical band an agent was dropped into, so no
// agent can be identified as belonging to the LATER occurrence specifically;
// every agent pointing at the label already resolves to whichever occurrence
// sorts first. The later list entry is therefore not a band with members
// waiting to be recovered, it is an EMPTY duplicate nobody could have
// populated -- dropped rather than renamed to a phantom "<name> (2)" that
// would sit in the modal with nothing in it and nothing that could ever
// reach it (operator + super decision, ini-9y3s).
//
// CASE-SENSITIVE, NO WHITESPACE FOLDING: matches groupNameExists exactly,
// on purpose -- "Eng" and "eng" are different labels, never collapsed.
func dedupeGroupLabels(groups []string) ([]string, bool) {
	if len(groups) == 0 {
		return groups, false
	}
	out := make([]string, 0, len(groups))
	seen := make(map[string]bool, len(groups))
	healed := false
	for _, g := range groups {
		if seen[g] {
			healed = true
			LogWarn("layout", "duplicate group name merged into the first occurrence",
				"group", g)
			continue
		}
		seen[g] = true
		out = append(out, g)
	}
	return out, healed
}
