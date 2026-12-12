package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/progress"
	"github.com/nmelo/initech/internal/rignumbers"
	"github.com/nmelo/initech/internal/watch"
)

// staleBead carries the panel's crossing time. A zero time means the
// panel is still checking the bead or a descendant for a newer move.
type staleBead struct {
	id, owner, name string
	at              time.Time
	window          time.Duration
}

// StaleBeads reads the same moves as the panel, once per pass with a stale
// watch. No extra bd or git calls run on the main goroutine.
func (w *passWorld) StaleBeads() []staleBead {
	if w.stale != nil {
		return w.stale
	}
	w.stale = []staleBead{}
	window := w.t.staleWindow()
	// Set can run between polls. Only the last answered poll has checked
	// the comments and commits for a crossing up to that time.
	read := w.BeadsReadAt()
	family := w.t.paceFamily(read)
	pending := map[string]bool{}
	for id := range w.t.paceUnread {
		for id != "" && !pending[id] {
			pending[id] = true
			b, _ := w.Bead(id)
			id = b.Parent
		}
	}
	for _, b := range w.t.paceBeads {
		if pending[b.ID] && b.Status == "in_progress" {
			w.stale = append(w.stale, staleBead{id: b.ID, owner: b.Assignee})
			continue
		}
		row := panelBead{ID: b.ID, Status: b.Status, LastMoved: family[b.ID]}
		if at := row.staleAt(read, window); !at.IsZero() {
			icon, _ := beadStateIcon(b.Status)
			name := fmt.Sprintf("%s (%c %s)", progress.Clean(b.Title), icon, progress.Clean(b.ID))
			w.stale = append(w.stale, staleBead{id: b.ID, owner: b.Assignee, name: strings.TrimSpace(name), at: at, window: window})
		}
	}
	sort.Slice(w.stale, func(i, j int) bool { return w.stale[i].id < w.stale[j].id })
	return w.stale
}

type beadStaleCheck struct{}

func (beadStaleCheck) Kind() watch.Kind { return watch.KindBeadStale }

func (beadStaleCheck) Validate(p map[string]string, _ string, w World) error {
	if p["mine"] == "true" {
		if !w.HasBeads() {
			return fmt.Errorf("this rig has no beads")
		}
		return needParams(p, "mine")
	}
	if err := needParams(p, "bead"); err != nil {
		return err
	}
	if err := validBead(p["bead"], w); err != nil {
		return err
	}
	for _, b := range w.StaleBeads() {
		if b.id == p["bead"] && !b.at.IsZero() {
			return fmt.Errorf("%s is already stale", b.name)
		}
	}
	return nil
}

func (beadStaleCheck) Key(wt watch.Watch) string {
	if wt.Params["mine"] == "true" {
		return "bead_stale|mine|" + wt.Owner
	}
	return "bead_stale|bead|" + wt.Params["bead"]
}

// alreadyStale names the owner's existing crossings at set. They cannot
// fire the new watch until the bead moves and crosses again.
func alreadyStale(owner string, w World) string {
	var names []string
	for _, b := range w.StaleBeads() {
		if b.owner == owner && !b.at.IsZero() {
			names = append(names, b.name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "\nalready stale: " + strings.Join(names, ", ")
}

func (beadStaleCheck) Judge(wt watch.Watch, w World) Verdict {
	v := Verdict{ReadAt: w.BeadsReadAt()}
	mine := wt.Params["mine"] == "true"
	var names []string
	var window time.Duration
	for _, b := range w.StaleBeads() {
		if mine && b.owner != wt.Owner || !mine && b.id != wt.Params["bead"] {
			continue
		}
		// Finish the poll's crossing reads before choosing a quiet ending
		// or listing only some of the owner's newly stale beads.
		if b.at.IsZero() {
			return Verdict{Unknown: true}
		}
		// A timer or failed poll cannot prove no move since the last read.
		if !b.at.After(wt.Set) || b.at.After(v.ReadAt) {
			continue
		}
		// Named checks can be shared across deadlines. The pass compares
		// their single crossing with each deadline separately.
		if mine && b.at.After(wt.Deadline) {
			continue
		}
		names = append(names, b.name)
		if v.At.IsZero() || b.at.Before(v.At) {
			v.At = b.at
		}
		window = b.window
	}
	if len(names) == 0 {
		return v
	}
	verb := "has"
	if len(names) > 1 {
		verb = "have"
	}
	v.True = true
	v.Detail = fmt.Sprintf("%s %s not moved for %s", strings.Join(names, ", "), verb, rignumbers.WindowText(window))
	if mine {
		v.Detail += "; set the watch again to keep watching"
	}
	return v
}
