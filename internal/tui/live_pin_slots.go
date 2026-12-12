package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// pastGridNoticeFor is how long the bar shows the line naming pins that have
// no free live slot on entry to a fixed Live grid.
const pastGridNoticeFor = 5 * time.Second

// placePastGridPins runs once on entry to Live. A pin made in a live split
// may carry a slot number past the current grid (agentsToggleLivePin).
// In slot order, move those pins to the lowest free slots. The rest keep
// their numbers until a later entry has room. A fixed grid names them once.
func (t *TUI) placePastGridPins() {
	numSlots := t.layoutState.GridCols * t.layoutState.GridRows
	type pin struct {
		key  string
		slot int
	}
	occupied := make(map[int]bool, len(t.layoutState.LivePinned))
	var extra []pin
	for k, s := range t.layoutState.LivePinned {
		if s < numSlots {
			occupied[s] = true
		} else {
			extra = append(extra, pin{k, s})
		}
	}
	sort.Slice(extra, func(i, j int) bool {
		if extra[i].slot != extra[j].slot {
			return extra[i].slot < extra[j].slot
		}
		return extra[i].key < extra[j].key
	})
	var waiting []string
	free := 0
	for _, e := range extra {
		for free < numSlots && occupied[free] {
			free++
		}
		if free >= numSlots || t.setLiveSlot(e.key, free, true) != nil {
			waiting = append(waiting, e.key)
			continue
		}
		occupied[free] = true
	}
	// TickAuto shows every pin, even beyond the last fixed grid.
	if len(waiting) == 0 || t.layoutState.LiveAuto {
		return
	}
	t.cmd.notice = pastGridNotice(waiting)
	t.cmd.noticeUntil = time.Now().Add(pastGridNoticeFor)
}

// pastGridNotice is the bar's one line for pins with no free live slot.
func pastGridNotice(agents []string) string {
	if len(agents) == 1 {
		return fmt.Sprintf("%s is pinned with no free live slot; it shows when one is free", agents[0])
	}
	return fmt.Sprintf("%s are pinned with no free live slot; they show when one is free", strings.Join(agents, ", "))
}
