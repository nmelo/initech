package tui

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/beadcomments"
	"github.com/nmelo/initech/internal/progress"
	"github.com/nmelo/initech/internal/rignumbers"
	"github.com/nmelo/initech/internal/watch"
)

// ini-s4uv: the poll's one comment reader, by its own rules.

// answerComments is a bdBeadComments that answers from a rig's comments as the
// reader does: a bead the rig holds fewer comments of than its list counted is
// not in the answer, and a closed one has each author's newest, without text.
func answerComments(rig func() (beadcomments.All, error)) func(context.Context, *beadcomments.Reader, []beadcomments.Need) (beadcomments.All, error) {
	return func(_ context.Context, _ *beadcomments.Reader, needs []beadcomments.Need) (beadcomments.All, error) {
		has, err := rig()
		if err != nil {
			return nil, err
		}
		all := beadcomments.All{}
		for _, n := range needs {
			cs := has[n.ID]
			if len(cs) < n.Count {
				continue
			}
			if n.Closed {
				newest := map[string]progress.Comment{}
				for _, c := range cs {
					if had, ok := newest[c.Author]; !ok || c.CreatedAt.After(had.CreatedAt) {
						newest[c.Author] = progress.Comment{Author: c.Author, CreatedAt: c.CreatedAt}
					}
				}
				cs = slices.Collect(maps.Values(newest))
			}
			all[n.ID] = cs
		}
		return all, nil
	}
}

// commentRig stands in for bd: all is what the rig holds, err its failure,
// asked the beads of each read.
type commentRig struct {
	all   beadcomments.All
	err   error
	asked []string
}

func useCommentRig(t *testing.T) *commentRig {
	t.Helper()
	r := &commentRig{all: beadcomments.All{}}
	orig := bdBeadComments
	t.Cleanup(func() { bdBeadComments = orig })
	answer := answerComments(func() (beadcomments.All, error) { return r.all, r.err })
	bdBeadComments = func(ctx context.Context, rd *beadcomments.Reader, needs []beadcomments.Need) (beadcomments.All, error) {
		var ids []string
		for _, n := range needs {
			ids = append(ids, n.ID)
		}
		r.asked = append(r.asked, strings.Join(ids, " "))
		return answer(ctx, rd, needs)
	}
	return r
}

func comments(n int) []progress.Comment { return make([]progress.Comment, n) }

// at begins the poll at s seconds with these comment counts; an id with a
// trailing x is a closed bead's.
func (c *pollComments) at(s int, counts map[string]int) *pollComments {
	var beads []bdBead
	for id, n := range counts {
		b := bdBead{ID: strings.TrimSuffix(id, "x"), CommentCount: n, Status: "waiting"}
		if b.ID != id {
			b.Status = "closed"
		}
		beads = append(beads, b)
	}
	c.begin("", beads, nil, s4uvT0.Add(time.Duration(s)*time.Second))
	return c
}

// want asks for ids together, then reads the first: n comments, read or not.
func (c *pollComments) want(t *testing.T, n int, ok bool, ids ...string) {
	t.Helper()
	c.ask(ids)
	if cs, got := c.of(ids[0]); got != ok || len(cs) != n {
		t.Errorf("%s: %d comments, read %v; want %d, %v", ids[0], len(cs), got, n, ok)
	}
}

// want is what was asked for since the last call, a read each.
func (r *commentRig) want(t *testing.T, when string, reads ...string) {
	t.Helper()
	if strings.Join(r.asked, "; ") != strings.Join(reads, "; ") {
		t.Errorf("%s: asked for %q, want %q", when, r.asked, reads)
	}
	r.asked = nil
}

// One read asks for every bead needed, and later only for those that changed;
// what was read before stays.
func TestPollComments_AsksOnceForAllAndAgainOnlyForWhatChanged(t *testing.T) {
	r := useCommentRig(t)
	r.all = beadcomments.All{"a": comments(2), "b": comments(1), "c": nil}
	var c pollComments
	c.at(0, map[string]int{"a": 2, "b": 1, "c": 0, "d": 5}).want(t, 2, true, "a", "b", "c", "a", "gone")
	r.want(t, "the first poll", "a b c")
	c.at(10, map[string]int{"a": 2, "b": 1, "c": 0}).want(t, 1, true, "b", "a", "c")
	r.want(t, "nothing changed")
	r.all["b"] = comments(2)
	c.at(20, map[string]int{"a": 2, "b": 2, "c": 0, "new": 0}).want(t, 2, true, "b", "a", "c", "new")
	r.want(t, "b changed and one is new", "b new")
	c.want(t, 2, true, "a")
	c.want(t, 0, false, "gone")
	r.want(t, "kept, and not in the list")
	c.at(30, map[string]int{"b": 2})
	if len(c.kept) != 1 {
		t.Errorf("%d beads kept, want only the one still listed", len(c.kept))
	}
}

// A comment written between the list and the read is in the answer; the next
// list counts it, and is read for it once.
func TestPollComments_ACommentBetweenTheListAndTheRead(t *testing.T) {
	r := useCommentRig(t)
	r.all = beadcomments.All{"a": comments(2)}
	var c pollComments
	c.at(0, map[string]int{"a": 1}).want(t, 2, true, "a")
	c.at(10, map[string]int{"a": 2}).want(t, 2, true, "a")
	c.at(20, map[string]int{"a": 2}).want(t, 2, true, "a")
	r.want(t, "three polls", "a", "a")
}

// A failed read holds back only the beads it asked for, for a minute; one of
// them that was read before is not read now, never its old answer; the others
// keep theirs and new ones are asked for.
func TestPollComments_AFailedReadHoldsBackOnlyWhatItAsked(t *testing.T) {
	r := useCommentRig(t)
	r.all = beadcomments.All{"a": comments(1), "b": comments(1), "n": nil}
	var c pollComments
	c.at(0, map[string]int{"a": 1, "b": 1}).want(t, 1, true, "a", "b")
	r.err = errors.New("database is locked")
	c.at(10, map[string]int{"a": 2, "b": 1}).want(t, 0, false, "a", "b")
	c.want(t, 1, true, "b", "a")
	r.want(t, "then the failure, once", "a b", "a")
	r.err = nil
	c.at(20, map[string]int{"a": 3, "b": 1, "n": 0}).want(t, 0, false, "a", "b", "n")
	c.want(t, 0, true, "n")
	r.want(t, "within a minute", "n")
	r.all["a"] = comments(3)
	c.at(69, map[string]int{"a": 3, "b": 1}).want(t, 0, false, "a")
	c.at(70, map[string]int{"a": 3, "b": 1}).want(t, 3, true, "a", "b")
	r.want(t, "a minute after", "a")
}

// An answer short of the list's count for one bead leaves that bead not read
// and is not asked again for it for a minute; it holds no other bead back.
func TestPollComments_AShortAnswerIsNotReadAndHoldsNoOtherBack(t *testing.T) {
	r := useCommentRig(t)
	r.all = beadcomments.All{"b": comments(1)}
	var c pollComments
	c.at(0, map[string]int{"a": 3, "b": 1}).want(t, 0, false, "a", "b")
	c.want(t, 1, true, "b")
	r.all["b"] = comments(2)
	c.at(20, map[string]int{"a": 3, "b": 2}).want(t, 2, true, "b", "a")
	r.want(t, "twenty seconds on", "a b", "b")
	c.at(60, map[string]int{"a": 3, "b": 2}).want(t, 0, false, "a", "b")
	r.want(t, "a minute after a's last try", "a")
}

// A closed bead is read as a summary, with no text. When it reopens it is
// asked for again though its count did not change, or its WAIT comment would
// read as an empty one. A bead that closes keeps what was read.
func TestPollComments_ABeadThatReopensIsAskedForAgain(t *testing.T) {
	r := useCommentRig(t)
	r.all = beadcomments.All{"a": comments(2)}
	var c pollComments
	c.at(0, map[string]int{"ax": 2}).want(t, 1, true, "a") // its one author's newest
	c.at(10, map[string]int{"a": 2})
	if _, ok := c.of("a"); ok {
		t.Error("the closed bead's summary reads as the reopened bead's comments")
	}
	c.want(t, 2, true, "a")
	r.want(t, "closed, then reopened", "a", "a")
	c.at(20, map[string]int{"ax": 2}).want(t, 2, true, "a")
	r.want(t, "closed again")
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
	r := useCommentRig(t)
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
			if c.err != nil && !strings.Contains(logs.String(), c.err.Error()) {
				t.Errorf("the line does not say why:\n%s", logs)
			}
		})
	}
}

// A comment watch looks for its author's first comment after it was set. The
// author wrote on a closed bead a minute before the deadline and a minute
// after it, and the window reads it only then: the watch fires, by the first.
// A closed bead's summary holds the newest alone, and would end it missed.
func TestWatchWiring_AClosedBeadsWatchTakesTheFirstCommentNotTheNewest(t *testing.T) {
	stubAfter(t)
	tu, path := wiredTUI(t, wcT0)
	deadline := wcT0.Add(10 * time.Minute)
	r := useCommentRig(t)
	r.all = beadcomments.All{"ini-a": {{Author: "qa2", CreatedAt: deadline.Add(-time.Minute)}, {Author: "qa2", CreatedAt: deadline.Add(time.Minute)}}}
	stubBeads(t, func() []bdBead { return []bdBead{{ID: "ini-a", Status: "closed", CommentCount: 2}} })
	id, err := tu.watches.Add(watch.Watch{Owner: "eng4", Kind: watch.KindBeadComment, Why: "verdict", Deadline: deadline,
		Params: map[string]string{"bead": "ini-a", "author": "qa2"}}, wcT0)
	if err != nil {
		t.Fatal(err)
	}
	tu.pollBeadsOnce(deadline.Add(2 * time.Minute))
	if got := storedState(t, path, id); got != watch.Fired {
		t.Fatalf("%s, want fired: the first comment came before the deadline", got)
	}
	if cs := tu.watchComments["ini-a"].cs; len(cs) != 2 {
		t.Errorf("the watch read %d comments, want both", len(cs))
	}
}
