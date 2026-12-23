package tui

// bead_comments.go is the bead poll's one comment reader (ini-s4uv). The
// waits, the crossings and the comment watches need the comments of some
// beads; one bd export holds every bead's, so what a poll costs does not grow
// with them. The answer is kept by bead at the comment count bd's list showed:
// bd has no command that edits a comment, so an unchanged count is an
// unchanged answer.

import (
	"context"
	"time"

	"github.com/nmelo/initech/internal/beadcomments"
	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/progress"
)

// commentRetryAfter is the least time from a comment read that failed to the
// next one.
const commentRetryAfter = time.Minute

// bdAllComments reads every bead's comments of the rig at dir with one bd
// export. A package variable so tests stand in for bd.
var bdAllComments = func(ctx context.Context, dir string) (beadcomments.All, error) {
	return beadcomments.Read(ctx, &iexec.DefaultRunner{}, dir)
}

// pollComments is the comments the poll has read. The poll goroutine's alone.
type pollComments struct {
	dir    string
	counts map[string]int // this poll's list: each bead's comment count
	now    time.Time

	kept   map[string]keptComments
	failed time.Time // when a read last failed whole; zero when none has
}

// keptComments is one bead's comments when its list count was count; ok is
// false when a read had fewer than that (at at), and cs is then nil.
type keptComments struct {
	count int
	cs    []progress.Comment
	ok    bool
	at    time.Time
}

// begin takes one poll's list, read before any comment of this poll.
func (c *pollComments) begin(dir string, beads []bdBead, now time.Time) {
	c.dir, c.now = dir, now
	c.counts = make(map[string]int, len(beads))
	for _, b := range beads {
		c.counts[b.ID] = b.CommentCount
	}
}

// of is bead id's comments as of this poll's list. ok is false when they are
// not read: never an answer from before, and never "no comments". It reads bd
// only when id is new to the list or its count changed. One read settles every
// bead of the list, good or short, and neither a short answer nor a failed
// read is tried again within commentRetryAfter, so a poll reads at most once.
func (c *pollComments) of(id string) (cs []progress.Comment, ok bool) {
	count, listed := c.counts[id]
	if !listed {
		return nil, false
	}
	k, have := c.kept[id]
	current := have && k.count == count
	if current && k.ok {
		return k.cs, true
	}
	switch {
	case current && c.now.Sub(k.at) < commentRetryAfter:
		return nil, false // a read had fewer than the list counts: not again at once
	case c.now.Sub(c.failed) < commentRetryAfter:
		return nil, false
	}
	all, err := bdAllComments(context.Background(), c.dir)
	if err != nil {
		LogWarn("beads", "comments not read: bd export failed; the waits, crossings and watches that need them read as they do without", "err", err)
		c.failed = c.now
		return nil, false
	}
	c.kept = make(map[string]keptComments, len(c.counts))
	short := 0
	for bead, n := range c.counts {
		cs, ok := all.Of(bead, n)
		if !ok {
			short++
		}
		c.kept[bead] = keptComments{count: n, cs: cs, ok: ok, at: c.now}
	}
	if short > 0 {
		LogWarn("beads", "comments not read: bd export held fewer than bd list counted", "beads", short)
	}
	k = c.kept[id]
	return k.cs, k.ok
}
