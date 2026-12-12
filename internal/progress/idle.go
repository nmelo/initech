package progress

import (
	"fmt"
	"time"
)

// idleOwnerStates are the owner pane states that count as quiet for the
// idle-owner reading: idle, or idle with text left in the box. A running pane
// is working; a background one waits on its own work; waiting is on a dialog
// (the needs-input list names it). Suspension starts a new quiet period.
var idleOwnerStates = map[string]bool{"idle": true, "pending": true, "suspended": true}

// IdleAgent returns the role whose clock matters for this work. A handoff
// changes only this reading. The assignee still owns the bead.
func (b Bead) IdleAgent() string {
	if b.Status == "in_progress" && b.Wait.Agent == "" {
		return b.Assignee
	}
	if b.Status == "in_progress" || b.Status == "waiting" && !b.Wait.Over {
		return b.Wait.Agent
	}
	return ""
}

// IdleWork reports whether work is waiting on a quiet agent, including a
// named wait that does not belong in the in-progress owner count.
func (b Bead) IdleWork(state string, rule Rule) bool {
	return b.IdleAgent() != "" && rule.IdleAfter > 0 && idleOwnerStates[state] && b.OwnerIdle >= rule.IdleAfter
}

// IdleOwner is the one definition of the idle-owner reading: an in_progress
// bead with an owner or named reviewer whose pane is idle, pending or suspended and
// has been for rule.IdleAfter or more (b.OwnerIdle, set by the caller from the
// pane). The bead's own moves do not enter it: it is the pane that is quiet.
// It is independent of Stuck, so a bead can read both; a waiting bead never
// reads it. A zero OwnerIdle (not known, or not idle) or a zero IdleAfter
// reads nothing.
func IdleOwner(b Bead, ownerState string, rule Rule) bool {
	return b.Status == "in_progress" && b.IdleWork(ownerState, rule)
}

// IdleRow is one idle-owner bead in the report: the bead, its owner and how
// long the owner's pane has been idle, in whole minutes.
type IdleRow struct {
	ID      string `json:"id"`
	Owner   string `json:"owner"`
	IdleMin int    `json:"idle_min"`
}

// Minutes is a duration as the idle-owner surfaces print it: "23m", whole
// minutes, rounded down.
func Minutes(d time.Duration) string {
	return fmt.Sprintf("%dm", int(d/time.Minute))
}
