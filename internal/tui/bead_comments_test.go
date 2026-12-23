package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/beadcomments"
	"github.com/nmelo/initech/internal/progress"
	"github.com/nmelo/initech/internal/rignumbers"
	"github.com/nmelo/initech/internal/watch"
)

// ini-s4uv: the poll's one comment reader, by its own rules.

// exportRig stands in for bd export: all is its answer, err its failure.
type exportRig struct {
	all   beadcomments.All
	err   error
	reads int
}

func useExports(t *testing.T) *exportRig {
	t.Helper()
	r := &exportRig{all: beadcomments.All{}}
	orig := bdAllComments
	t.Cleanup(func() { bdAllComments = orig })
	bdAllComments = func(context.Context, string) (beadcomments.All, error) { r.reads++; return r.all, r.err }
	return r
}

func comments(n int) []progress.Comment { return make([]progress.Comment, n) }

// at begins the poll at s seconds with these comment counts.
func (c *pollComments) at(s int, counts map[string]int) *pollComments {
	var beads []bdBead
	for id, n := range counts {
		beads = append(beads, bdBead{ID: id, CommentCount: n})
	}
	c.begin("", beads, s4uvT0.Add(time.Duration(s)*time.Second))
	return c
}

func (c *pollComments) want(t *testing.T, id string, n int, ok bool) {
	t.Helper()
	if cs, got := c.of(id); got != ok || len(cs) != n {
		t.Errorf("%s: %d comments, read %v; want %d, %v", id, len(cs), got, n, ok)
	}
}

func (r *exportRig) want(t *testing.T, when string, n int) {
	t.Helper()
	if r.reads != n {
		t.Errorf("%s: %d reads, want %d", when, r.reads, n)
	}
}

// One read answers every bead, and again only when a bead asked for changed.
func TestPollComments_OneReadForEveryBeadUntilOneChanges(t *testing.T) {
	r := useExports(t)
	r.all = beadcomments.All{"a": comments(2), "b": comments(1), "c": nil}
	var c pollComments
	c.at(0, map[string]int{"a": 2, "b": 1, "c": 0})
	r.want(t, "nothing asked", 0)
	c.want(t, "a", 2, true)
	c.want(t, "b", 1, true)
	c.want(t, "c", 0, true)
	c.at(10, map[string]int{"a": 2, "b": 2, "c": 0}).want(t, "a", 2, true)
	r.want(t, "b changed, a asked", 1)
	r.all["b"] = comments(2)
	c.want(t, "b", 2, true)
	r.want(t, "b asked", 2)
	c.at(20, map[string]int{"a": 2, "b": 2, "c": 0, "new": 0}).want(t, "new", 0, true)
	r.want(t, "a new bead asked", 3)
	c.want(t, "not in the list", 0, false)
	r.want(t, "a bead the list does not hold", 3)
}

// A comment written between the list and the export is in the answer; the
// next list counts it, and is read for it once.
func TestPollComments_ACommentBetweenTheListAndTheExport(t *testing.T) {
	r := useExports(t)
	r.all = beadcomments.All{"a": comments(2)}
	var c pollComments
	c.at(0, map[string]int{"a": 1}).want(t, "a", 2, true)
	c.at(10, map[string]int{"a": 2}).want(t, "a", 2, true)
	c.at(20, map[string]int{"a": 2}).want(t, "a", 2, true)
	r.want(t, "three polls", 2)
}

// A failed read is one read for the poll and none for a minute; a bead that
// changed since the last good answer is not read, never that old answer; one
// that did not change still is.
func TestPollComments_AFailedReadWaitsAMinuteAndShowsNoOldAnswer(t *testing.T) {
	r := useExports(t)
	r.all = beadcomments.All{"a": comments(1), "b": comments(1)}
	var c pollComments
	c.at(0, map[string]int{"a": 1, "b": 1}).want(t, "a", 1, true)
	r.err = errors.New("database is locked")
	c.at(10, map[string]int{"a": 2, "b": 1}).want(t, "a", 0, false)
	c.want(t, "a", 0, false)
	c.want(t, "b", 1, true)
	for s := 20; s < 70; s += 10 {
		c.at(s, map[string]int{"a": 2, "b": 1}).want(t, "a", 0, false)
	}
	r.want(t, "within a minute of the failure", 2)
	r.err, r.all = nil, beadcomments.All{"a": comments(2), "b": comments(1)}
	c.at(70, map[string]int{"a": 2, "b": 1}).want(t, "a", 2, true)
	r.want(t, "a minute after", 3)
}

// An export short of the list's count for one bead leaves that bead not read,
// is not tried for it again for a minute, and holds no other bead back.
func TestPollComments_AShortAnswerIsNotReadAndHoldsNoOtherBack(t *testing.T) {
	r := useExports(t)
	r.all = beadcomments.All{"b": comments(1)}
	var c pollComments
	c.at(0, map[string]int{"a": 3, "b": 1}).want(t, "a", 0, false)
	c.want(t, "b", 1, true)
	c.at(10, map[string]int{"a": 3, "b": 1}).want(t, "a", 0, false)
	r.want(t, "ten seconds on", 1)
	r.all["b"] = comments(2)
	c.at(20, map[string]int{"a": 3, "b": 2}).want(t, "b", 2, true)
	r.want(t, "another bead's comment", 2)
	c.at(70, map[string]int{"a": 3, "b": 2}).want(t, "a", 0, false)
	r.want(t, "still within a minute of a's last try", 2)
	c.at(80, map[string]int{"a": 3, "b": 2}).want(t, "a", 0, false)
	r.want(t, "a minute after a's last try", 3)
}

// One failed read reaches every crossing bead at once, so they are checked
// again a minute later instead of reading by the poll until they next cross:
// a lock at window start does not leave false stuck beads. While it still
// fails, no more git runs.
func TestCrossing_AFailedReadIsCheckedAgainAfterAMinute(t *testing.T) {
	now := time.Now()
	r := &crossingRig{
		beads:    []bdBead{{ID: "ini-c.2", Status: "in_progress", Assignee: "p03", UpdatedAt: now.Add(-3 * time.Hour), CommentCount: 1}},
		comments: map[string][]progress.Comment{"ini-c.2": {{Author: "eng1", CreatedAt: now.Add(-5 * time.Minute)}}},
		bdErr:    errors.New("database is locked"),
	}
	tui := crossingTUI(t, r)
	for s := 0; s <= 60; s += 10 {
		if got := crossingPoll(tui, now.Add(time.Duration(s)*time.Second)); got != "ini-c.2" {
			t.Fatalf("at %d s, not read: stuck %q, want what the poll knows", s, got)
		}
		if at := tui.paceReads["ini-c.2"].checkedAt; s < 60 && !at.Equal(now) {
			t.Fatalf("at %d s the bead was checked again (%v after the first), want not within a minute", s, at.Sub(now))
		}
	}
	if bd, git := r.calls(); bd != 2 || git != 1 {
		t.Errorf("a minute of failed reads: bd %d git %d, want 2 and 1", bd, git)
	}
	r.bdErr = nil
	if got := crossingPoll(tui, now.Add(2*time.Minute)); got != "" {
		t.Errorf("read at last: stuck %q, want none (a comment 7 minutes old)", got)
	}
	crossingPoll(tui, now.Add(4*time.Minute))
	if bd, git := r.calls(); bd != 3 || git != 2 {
		t.Errorf("after the good read: bd %d git %d, want 3 and 2, then no more", bd, git)
	}
}

// The comment read may take longer than one git call is given, so git's time
// starts after it: a slow bd does not make the commits unread.
func TestCrossing_ASlowCommentReadTakesNoTimeFromGit(t *testing.T) {
	now := time.Now()
	r := &crossingRig{beads: []bdBead{{ID: "ini-c.2", Status: "in_progress", Assignee: "p03", UpdatedAt: now.Add(-time.Hour)}}}
	tui := crossingTUI(t, r)
	var readEnded, gitDeadline time.Time
	r.duringRead = func() { readEnded = time.Now() }
	stub := gitBeadCommits // restored by crossingTUI's cleanup
	gitBeadCommits = func(ctx context.Context, clone, id string) ([]progress.Commit, error) {
		gitDeadline, _ = ctx.Deadline()
		return stub(ctx, clone, id)
	}
	crossingPoll(tui, now)
	if readEnded.IsZero() || gitDeadline.Before(readEnded.Add(beadPollTimeout)) {
		t.Errorf("comments read at %v, git's deadline %v: want the whole %v after the read", readEnded, gitDeadline, beadPollTimeout)
	}
}

// A bead whose comments were not read and that has moved since is not due: it
// is checked at its next crossing like any other.
func TestCrossing_AFailedReadOfABeadThatMovedIsNotCheckedAgain(t *testing.T) {
	now := time.Now()
	r := &crossingRig{beads: []bdBead{{ID: "ini-c.2", Status: "in_progress", Assignee: "p03", UpdatedAt: now.Add(-3 * time.Hour)}}, bdErr: errors.New("database is locked")}
	tui := crossingTUI(t, r)
	crossingPoll(tui, now)
	r.bdErr, r.beads[0].UpdatedAt = nil, now.Add(time.Minute)
	crossingPoll(tui, now.Add(2*time.Minute))
	if bd, git := r.calls(); bd != 1 || git != 1 {
		t.Errorf("the bead moved a minute ago: bd %d git %d, want no read after the first", bd, git)
	}
}

// A comment watch whose bead's comments are not read past its deadline keeps
// waiting: it may have the comment it waits for. The read a minute later
// decides.
func TestWatchWiring_ACommentWatchNotReadDoesNotEndMissed(t *testing.T) {
	stubAfter(t)
	tu, path := wiredTUI(t, wcT0)
	r := useExports(t)
	r.err = errors.New("database is locked")
	stubBeads(t, func() []bdBead { return []bdBead{{ID: "ini-a", Status: "in_progress", CommentCount: 1}} })
	id, err := tu.watches.Add(watch.Watch{Owner: "eng4", Kind: watch.KindBeadComment, Why: "verdict", Deadline: wcT0.Add(time.Minute),
		Params: map[string]string{"bead": "ini-a", "author": "qa2"}}, wcT0)
	if err != nil {
		t.Fatal(err)
	}
	tu.pollBeadsOnce(wcT0.Add(70 * time.Second))
	if got := storedState(t, path, id); got != watch.Waiting {
		t.Fatalf("%s with the comments not read, want waiting", got)
	}
	r.err, r.all = nil, beadcomments.All{"ini-a": {{Author: "qa2", CreatedAt: wcT0.Add(30 * time.Second)}}}
	tu.pollBeadsOnce(wcT0.Add(130 * time.Second))
	if got := storedState(t, path, id); got != watch.Fired {
		t.Fatalf("%s once read, want fired: the comment came before the deadline", got)
	}
}

// boardShows is what the board counts for ini-c.2 now: the pace line's stuck
// beads, the panel's stale ones, and the rig number a threshold is set on.
func boardShows(tui *TUI, now time.Time) (string, rignumbers.Numbers) {
	tui.paceAt = time.Time{}
	tui.refreshPaceLines(now)
	agents, beads := tui.panelSnapshot(now)
	stale := ""
	for _, a := range panelTitleOf(beads, agents, now, tui.staleWindow()).Alarms {
		if strings.HasPrefix(a.Label, "stale") {
			stale = strings.Join(a.Names, " ")
		}
	}
	return "stuck " + strings.Join(tui.paceStuckIDs["p03"], " ") + ", stale " + stale, rignumbers.Compute(tui.rigInput(now))
}

// While bd keeps failing, the board stands still: a check made again leaves
// the bead's last reading in place until an answer lands, so the counts do not
// drop and come back, and a threshold on them sends one line, not one a retry.
func TestCrossing_ACheckMadeAgainDoesNotBlinkTheBoard(t *testing.T) {
	now := time.Now()
	r := &crossingRig{beads: []bdBead{{ID: "ini-c.2", Status: "in_progress", Assignee: "p03", UpdatedAt: now.Add(-3 * time.Hour)}}, bdErr: errors.New("database is locked")}
	tui := crossingTUI(t, r)
	crossingPoll(tui, now)
	var alarm rignumbers.Alarm
	var lines []string
	look := func(at time.Time, when string) {
		shows, n := boardShows(tui, at)
		if shows != "stuck ini-c.2, stale ini-c.2" {
			t.Errorf("%s: %s, want ini-c.2 in both", when, shows)
		}
		lines = append(lines, alarm.Check(n, rignumbers.Thresholds{"no_move_20m_max": 0})...)
	}
	look(now, "after the first failed read")
	again := now.Add(time.Minute)
	during := 0
	r.duringRead = func() { during++; look(again, "while the check made again runs") }
	crossingPoll(tui, again)
	look(again, "after the check made again")
	if during != 1 || len(lines) != 1 {
		t.Errorf("%d checks made again, lines %q; want one check and one line", during, lines)
	}
}

// A bead that moved after a failed read and crosses again is a new crossing:
// its commits are read though its comments still cannot be.
func TestCrossing_ANewCrossingReadsTheCommitsThoughBdStillFails(t *testing.T) {
	now := time.Now()
	r := &crossingRig{beads: []bdBead{{ID: "ini-c.2", Status: "in_progress", Assignee: "p03", UpdatedAt: now.Add(-3 * time.Hour)}}, bdErr: errors.New("database is locked")}
	tui := crossingTUI(t, r)
	crossingPoll(tui, now)
	r.beads[0].UpdatedAt = now.Add(time.Minute)
	crossingPoll(tui, now.Add(2*time.Minute))
	r.commits = map[string][]progress.Commit{"ini-c.2": {{Subject: "fix (ini-c.2)", When: now.Add(15 * time.Minute)}}}
	if got := crossingPoll(tui, now.Add(20*time.Minute)); got != "" {
		t.Errorf("stuck %q with a commit 5 minutes old, want none", got)
	}
	if _, git := r.calls(); git != 2 {
		t.Errorf("%d git calls over two crossings, want 2", git)
	}
}

// One failed read is one line in the log however many beads it reaches, and
// so is an export short of the list's counts.
func TestCrossing_AFailedReadLogsOneLine(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name string
		err  error
	}{{"failed", errors.New("database is locked")}, {"short", nil}} {
		t.Run(c.name, func(t *testing.T) {
			r := &crossingRig{bdErr: c.err}
			for _, id := range []string{"ini-c.2", "ini-c.3", "ini-c.4"} {
				r.beads = append(r.beads, bdBead{ID: id, Status: "in_progress", Assignee: "p03", UpdatedAt: now.Add(-3 * time.Hour), CommentCount: 2})
			}
			tui := crossingTUI(t, r)
			logs := captureLogs(t)
			crossingPoll(tui, now)
			if n := strings.Count(logs.String(), "comments not read"); n != 1 {
				t.Errorf("%d lines for one read, want 1:\n%s", n, logs)
			}
		})
	}
}
