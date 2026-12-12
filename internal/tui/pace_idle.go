package tui

import (
	"fmt"
	"sort"
	"time"

	"github.com/nmelo/initech/internal/progress"
)

// paceIdleMark is one idle-owner bead (ini-9dv) as the pane row shows it.
type paceIdleMark struct {
	id   string
	idle time.Duration
}

// paneIdleSpells maps each local pane that is idle to the start of its idle
// spell. A pane on another machine is not in it: this initech cannot see its
// clock, so its beads never read idle-owner here. Main loop only.
func (t *TUI) paneIdleSpells() map[string]time.Time {
	spells := map[string]time.Time{}
	for _, pv := range t.panes {
		p, ok := pv.(*Pane)
		if !ok {
			continue
		}
		if at, ok := p.IdleSpell(); ok {
			spells[p.name] = at
		}
	}
	return spells
}

// notePaceIdle shares the progress reading for in-progress beads. A named
// wait also gets a bar entry and a line, without becoming an idle owner.
// Main loop only.
func (t *TUI) notePaceIdle(beads []progress.Bead, panes map[string]string, rule progress.Rule, spells map[string]time.Time) {
	t.paceAlerts = nil
	t.paceIdle = map[string][]paceIdleMark{}
	if t.paceIdleSent == nil {
		t.paceIdleSent = map[string]time.Time{}
	}
	held := map[string]bool{}
	for _, b := range beads {
		agent := b.IdleAgent()
		if agent == "" {
			continue
		}
		key := agent + "|" + b.ID
		held[key] = true
		if !b.IdleWork(panes[agent], rule) {
			continue
		}
		if b.Status == "in_progress" {
			t.paceIdle[agent] = append(t.paceIdle[agent], paceIdleMark{id: b.ID, idle: b.OwnerIdle})
		}
		state := "idle"
		if panes[agent] == "suspended" {
			state = "suspended"
		}
		icon, _ := beadStateIcon(b.Status)
		bead := string(icon) + " " + progress.Clean(b.ID)
		who := progress.Clean(agent) + " " + state + " " + progress.Minutes(b.OwnerIdle)
		t.paceAlerts = append(t.paceAlerts, bead+" "+who)
		spell := spells[agent]
		if sent, ok := t.paceIdleSent[key]; ok && sent.Equal(spell) {
			continue
		}
		var lead string
		if t.project != nil {
			lead = t.project.Leads[agent]
		}
		// A send would wake a suspended super. Leave this spell unsent
		// until the next refresh with an awake recipient.
		if p, _ := t.leadOrSuper(lead); p != nil && p.IsSuspended() {
			continue
		}
		t.paceIdleSent[key] = spell
		t.sendInitechLineToLead(lead, fmt.Sprintf("%s on %s; check on it", who, bead))
	}
	sort.Strings(t.paceAlerts)
	// A bead its owner no longer holds in progress forgets its spell, so the
	// map does not grow; one still held keeps it while its pane is busy, so a
	// pane that flickers through background does not send twice.
	for key := range t.paceIdleSent {
		if !held[key] {
			delete(t.paceIdleSent, key)
		}
	}
}

// paceIdleText is the pane row's idle-owner part: "idle 23m · ▶ ini-abc", one
// per bead (normally one); "" when the agent holds none.
func paceIdleText(word string, marks []paceIdleMark) string {
	s := ""
	for i, m := range marks {
		if i > 0 {
			s += " · "
		}
		s += word + " " + progress.Minutes(m.idle) + " · ▶ " + progress.Clean(m.id)
	}
	return s
}
