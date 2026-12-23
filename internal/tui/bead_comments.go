package tui

// bead_comments.go is the bead poll's one comment reader (ini-s4uv). The
// waits, the crossings and the comment watches need the comments of some
// beads. The poll asks for all of them together, so what it costs does not
// grow with them: once for the watched and waiting beads, once for the
// crossings now due. An answer is kept by bead at the comment count bd's list
// showed: bd has no command that edits a comment, so an unchanged count is an
// unchanged answer.

import (
	"context"
	"time"

	"github.com/nmelo/initech/internal/beadcomments"
	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/progress"
)

// commentRetryAfter is the least time from a read that did not give a bead's
// comments to the next one that asks for them.
const commentRetryAfter = time.Minute

// bdBeadComments reads the comments of the beads in needs with one bd. A
// package variable so tests stand in for bd.
var bdBeadComments = func(ctx context.Context, r *beadcomments.Reader, needs []beadcomments.Need) (beadcomments.All, error) {
	return r.Beads(ctx, needs)
}

// pollComments is the comments the poll has read. The poll goroutine's alone.
type pollComments struct {
	reader *beadcomments.Reader
	listed map[string]beadcomments.Need // this poll's list
	now    time.Time
	kept   map[string]keptComments
}

// keptComments is what the last read that asked for a bead gave, at at: its
// comments as need had them, or ok false when they were not read.
type keptComments struct {
	need beadcomments.Need
	cs   []progress.Comment
	ok   bool
	at   time.Time
}

// current reports whether k answers for the bead as n lists it: the same
// count, and not a closed bead's summary for one that reopened or is watched.
func (k keptComments) current(n beadcomments.Need) bool {
	return k.ok && k.need.Count == n.Count && (n.Closed || !k.need.Closed)
}

// begin takes one poll's list, read before any comment of this poll, and
// forgets the beads that left it. A closed bead's summary is enough but for
// the watched: a comment watch looks for its author's first comment after it
// was set, and a summary holds the newest.
func (c *pollComments) begin(dir string, beads []bdBead, watched map[string]bool, now time.Time) {
	if c.reader == nil || c.reader.Dir != dir {
		c.reader = &beadcomments.Reader{Runner: &iexec.DefaultRunner{}, Dir: dir}
		c.kept = map[string]keptComments{}
	}
	c.now = now
	c.listed = make(map[string]beadcomments.Need, len(beads))
	for _, b := range beads {
		c.listed[b.ID] = beadcomments.Need{ID: b.ID, Count: b.CommentCount, Closed: b.Status == "closed" && !watched[b.ID]}
	}
	for id := range c.kept {
		if _, ok := c.listed[id]; !ok {
			delete(c.kept, id)
		}
	}
}

// ask reads, with one bd, those of ids that current does not answer for, and
// starts none when there are none. A bead a read did not
// give is not asked for again within commentRetryAfter; no other bead waits
// for it.
func (c *pollComments) ask(ids []string) {
	var needs []beadcomments.Need
	seen := map[string]bool{}
	for _, id := range ids {
		n, listed := c.listed[id]
		k, have := c.kept[id]
		if !listed || seen[id] || k.current(n) || (have && !k.ok && c.now.Sub(k.at) < commentRetryAfter) {
			continue
		}
		seen[id] = true
		needs = append(needs, n)
	}
	if len(needs) == 0 {
		return
	}
	all, err := bdBeadComments(context.Background(), c.reader, needs)
	short := 0
	for _, n := range needs {
		cs, ok := all[n.ID]
		if !ok {
			short++
		}
		c.kept[n.ID] = keptComments{need: n, cs: cs, ok: ok, at: c.now}
	}
	if short > 0 { // the read failed, or with no err bd gave fewer than its list counted
		LogWarn("beads", "comments not read; the waits, crossings and watches that need them read as they do without", "beads", short, "err", err)
	}
}

// of is bead id's comments as of this poll's list, from what was asked. ok is
// false when they are not read: never an answer from before, and never "no
// comments". It starts no bd.
func (c *pollComments) of(id string) (cs []progress.Comment, ok bool) {
	if k := c.kept[id]; k.current(c.listed[id]) {
		return k.cs, true
	}
	return nil, false
}
