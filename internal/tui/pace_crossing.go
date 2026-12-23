package tui

// pace_crossing.go is the pace's one read beyond the bead poll. The poll knows
// a bead's updated_at and when its comment count rose; it does not know a
// comment made before this window started, or a commit. So when what the poll
// knows says a bead could be stuck, waiting or stale, check its comments
// and the commits that name it. The panel and watches also need the moves
// of every descendant. Each lookup serves all crossings through this poll.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/progress"
	"github.com/nmelo/initech/internal/rignumbers"
)

// paceRead records which poll checked for moves and the newest move it
// found. A single read can cover several crossings in the same family.
type paceRead struct {
	checkedAt time.Time
	at        time.Time
	by        string // who made that move: "status", a comment's author, or "commit"
	// unread: the comments were not read, so at may miss one. Since one read
	// serves every bead, one failure reaches them all: such a bead is checked
	// again after commentRetryAfter, not only at its next crossing.
	unread bool
}

// paceCandidate is a bead due a crossing read.
type paceCandidate struct {
	bead   progress.Bead
	pollAt time.Time
	prev   paceRead // the bead's last check
	again  bool     // no new crossing: prev's comments were not read, and are asked for again
}

// paceReadBudget bounds the crossing reads of one poll; what it does not reach
// stays uncounted and is read at the next poll.
const paceReadBudget = beadPollInterval

// gitBeadCommits reads the commits on the clone's origin/main that mention id,
// bounded by ctx, without fetching: progress.LastMove keeps those whose subject
// names the bead. A package variable so tests stand in for git.
var gitBeadCommits = func(ctx context.Context, clone, id string) ([]progress.Commit, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", clone, "log", "origin/main", "--fixed-strings", "--grep="+id, "-n", "20", "--format=%cI%x09%s")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var commits []progress.Commit
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		when, subject, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if at, err := time.Parse(time.RFC3339, when); err == nil {
			commits = append(commits, progress.Commit{When: at, Subject: subject})
		}
	}
	return commits, nil
}

// paceClone is the clone the crossing read asks about commits: the first role's
// src checkout. "" when the project has no repo or no checkout, and then a
// crossing read makes no git call.
func (t *TUI) paceClone() string {
	if t.project == nil || len(t.project.Repos) == 0 {
		return ""
	}
	for _, role := range t.project.Roles {
		dir := filepath.Join(t.project.Root, role, "src")
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return dir
		}
	}
	return ""
}

// paceBead is a polled bead as the pace counts it.
func (t *TUI) paceBead(b bdBead, now time.Time) progress.Bead {
	return progress.Bead{ID: b.ID, Title: b.Title, Status: b.Status, Assignee: b.Assignee, UpdatedAt: b.UpdatedAt, ClosedAt: b.ClosedAt,
		Moved: t.paceMoved(b.ID, now), Wait: t.paceWaits[b.ID], OwnerIdle: t.paceIdleFor[b.Assignee]}
}

// paceFamily is each polled bead's last move as a parent counts it: the
// newest of its own and every descendant's (progress.FamilyMoved), the one
// definition the panel, the rig numbers and the pace headers read.
func (t *TUI) paceFamily(now time.Time) map[string]time.Time {
	parents := make(map[string]string, len(t.paceBeads))
	own := make(map[string]time.Time, len(t.paceBeads))
	for _, b := range t.paceBeads {
		parents[b.ID], own[b.ID] = b.Parent, t.paceBead(b, now).LastMoved()
	}
	return progress.FamilyMoved(parents, own)
}

// staleWindow is how long an in_progress bead sits before the panel and the
// rig numbers call it stale: the rig's beads.stuck_after, else
// rignumbers.NoMoveAfter.
func (t *TUI) staleWindow() time.Duration {
	if t.project != nil {
		if d, ok := t.project.Beads.StuckAfter.Set(); ok {
			return d
		}
	}
	return rignumbers.NoMoveAfter
}

// panePaceStates maps each pane to its state by name.
func (t *TUI) panePaceStates() map[string]string {
	panes := make(map[string]string, len(t.panes))
	for _, pv := range t.panes {
		panes[pv.Name()] = pv.Activity().String()
	}
	return panes
}

// staleCrossings gives each bead the latest stale crossing it can affect.
// A child can move by commit alone, even when the child is closed. Walk
// only candidate families, stopping at a cycle or an already covered edge.
func (t *TUI) staleCrossings(now time.Time) map[string]time.Time {
	family, window := t.paceFamily(now), t.staleWindow()
	children := make(map[string][]string)
	for _, b := range t.paceBeads {
		if b.Parent != "" {
			children[b.Parent] = append(children[b.Parent], b.ID)
		}
	}
	crossed := make(map[string]time.Time)
	var mark func(string, time.Time)
	mark = func(id string, at time.Time) {
		if !at.After(crossed[id]) {
			return
		}
		crossed[id] = at
		for _, child := range children[id] {
			mark(child, at)
		}
	}
	for _, b := range t.paceBeads {
		row := panelBead{ID: b.ID, Status: b.Status, LastMoved: family[b.ID]}
		if at := row.staleAt(now, window); !at.IsZero() {
			mark(b.ID, at)
		}
	}
	return crossed
}

// paceCrossings combines the independent panel and pace thresholds. A
// lookup before the latest crossing cannot rule out an intervening move.
// Beads at a new crossing are marked and stay out of the counts until the read
// lands; one only checked again keeps its last reading, so the counts do not
// blink while bd fails. Main loop only.
func (t *TUI) paceCrossings(now time.Time) []paceCandidate {
	t.paceUnread = map[string]bool{}
	if !projectHasBeads(t.projectRoot) {
		return nil
	}
	rule := t.paceRule()
	panes := t.panePaceStates()
	crossed := t.staleCrossings(now)
	var due []paceCandidate
	for _, b := range t.paceBeads {
		pb := t.paceBead(b, now)
		at := crossed[b.ID]
		if progress.Stuck(pb, panes[pb.Assignee], rule, now) || progress.Waiting(pb, panes[pb.Assignee], rule, now) {
			paceAt := pb.LastMoved().Add(rule.After)
			if paceAt.After(now) { // an explicitly ended wait can count sooner
				paceAt = pb.LastMoved()
			}
			if paceAt.After(at) {
				at = paceAt
			}
		}
		prev := t.paceReads[b.ID]
		crossing := at.After(prev.checkedAt)
		again := prev.unread && !at.IsZero() && now.Sub(prev.checkedAt) >= commentRetryAfter
		if !crossing && !again {
			continue
		}
		if crossing {
			t.paceUnread[b.ID] = true
		}
		due = append(due, paceCandidate{bead: pb, pollAt: now, prev: prev, again: !crossing})
	}
	return due
}

// readPaceCrossings runs the reads off the main loop, on the poll goroutine:
// one comment read for them all (bead_comments.go) and one git call per bead. A
// failed read still counts as the read, so a bead never costs a call per tick,
// and the bead reads by what the poll knows.
func (t *TUI) readPaceCrossings(due []paceCandidate) {
	if len(due) == 0 {
		return
	}
	ids := make([]string, len(due))
	for i, c := range due {
		ids[i] = c.bead.ID
	}
	t.pollComments.ask(ids)
	clone := t.paceClone()
	deadline := time.Now().Add(paceReadBudget)
	reads := make(map[string]paceRead, len(due))
	for _, c := range due {
		if time.Now().After(deadline) {
			break
		}
		comments, ok := t.pollComments.of(c.bead.ID)
		if !ok && c.again { // still not read: what the last check found stands, with no git call
			c.prev.checkedAt = c.pollAt
			reads[c.bead.ID] = c.prev
			continue
		}
		var commits []progress.Commit
		if clone != "" {
			ctx, cancel := context.WithTimeout(context.Background(), beadPollTimeout)
			var err error
			if commits, err = gitBeadCommits(ctx, clone, c.bead.ID); err != nil {
				LogWarn("beads", "crossing read: git log failed; the bead reads without commits", "bead", c.bead.ID, "err", err)
			}
			cancel()
		}
		at, by := progress.LastMove(c.bead, comments, commits)
		reads[c.bead.ID] = paceRead{checkedAt: c.pollAt, at: at, by: by, unread: !ok}
	}
	t.runOnMain(func() {
		if t.paceReads == nil {
			t.paceReads = map[string]paceRead{}
		}
		for id, r := range reads {
			t.paceReads[id] = r
			delete(t.paceUnread, id)
		}
		t.paceAt = time.Time{} // the lines show the answer at the next refresh
	})
}
