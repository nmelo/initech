package tui

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/beadcomments"
	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/progress"
	"github.com/nmelo/initech/internal/watch"
	"gopkg.in/yaml.v3"
)

func staleRequest(id string, until time.Time) WatchSetRequest {
	p := map[string]string{"bead": id}
	if id == "" {
		p = map[string]string{"mine": "true"}
	}
	return WatchSetRequest{Kind: "bead_stale", Params: p, Why: "check progress", Deadline: until}
}

func stalePoll(tu *TUI, at time.Time, beads ...bdBead) {
	tu.notePaceComments(beads, at)
	tu.notePaceAnswer(beads, true)
	tu.noteWatchBeads(beads, true, at)
}

// The real poll publishes the same family evidence to the panel and watches.
func TestWatchStaleNamed(t *testing.T) {
	stubAfter(t)
	tu, path := wiredTUI(t, wcT0)
	tu.paceChainRead.Store(true)
	tu.project = &config.Project{}
	if err := yaml.Unmarshal([]byte("stuck_after: 35s\n"), &tu.project.Beads); err != nil {
		t.Fatal(err)
	}
	b := bdBead{ID: "a", Title: "Build", Status: "in_progress", Assignee: "eng2", UpdatedAt: wcT0}
	stubBeads(t, func() []bdBead { return []bdBead{b} })
	tu.pollBeadsOnce(wcT0)
	id, err := watchAdd(tu.watches, "eng4", staleRequest("a", wcT0.Add(time.Hour)), wcT0)
	if err != nil {
		t.Fatal(err)
	}
	at := wcT0.Add(35 * time.Second)
	tu.pollBeadsOnce(at.Add(-time.Nanosecond))
	tu.judgeWatchPass(at) // a timer on an older poll cannot prove no move
	if got := storedState(t, path, id); got != watch.Waiting {
		t.Fatalf("ended before an answered poll at the crossing: %s", got)
	}
	tu.pollBeadsOnce(at)
	if got := storedState(t, path, id); got != watch.Fired {
		t.Fatalf("at the rig's 35s boundary: %s, want fired", got)
	}
	w := tu.watches.Snapshot(at)[0]
	if !strings.Contains(w.Detail, "Build (▶ a) has not moved for 35s") || watchSegsText(watchWaitsFor(w, tu.watchWorld(at))) != "▶ a Build turns stale" {
		t.Fatalf("named watch: %+v", w)
	}
}

func TestWatchStaleFamily(t *testing.T) {
	tu := newTestTUI()
	bs := []bdBead{
		{ID: "parent", Status: "in_progress", UpdatedAt: wcT0},
		{ID: "child", Parent: "parent", Status: "open", UpdatedAt: wcT0},
		{ID: "grandchild", Parent: "child", Status: "closed", UpdatedAt: wcT0},
		{ID: "waiting", Status: "waiting", UpdatedAt: wcT0},
		{ID: "release", Status: "waiting_for_release", UpdatedAt: wcT0},
		{ID: "deferred", Status: "deferred", UpdatedAt: wcT0},
		{ID: "unknown", Status: "in_progress"},
	}
	s := &fakeWatchStore{}
	for _, b := range bs {
		s.ws = append(s.ws, wcWatch(b.ID, "bead_stale", map[string]string{"bead": b.ID}, time.Hour))
	}
	stalePoll(tu, wcT0, bs...)
	bs[2].CommentCount++
	at := wcT0.Add(20 * time.Minute)
	stalePoll(tu, at, bs...)
	judgeWatches(s, tu.watchWorld(at), nil)
	if len(s.ends) != 0 {
		t.Fatalf("parked, unknown or moving family fired: %+v", s.ends)
	}
	at = at.Add(20 * time.Minute)
	stalePoll(tu, at, bs...)
	judgeWatches(s, tu.watchWorld(at), nil)
	if len(s.ends) != 1 || s.ends[0].id != "parent" || s.ends[0].state != watch.Fired || !s.ends[0].at.Equal(at) {
		t.Fatalf("want just parent at its grandchild's crossing: %+v", s.ends)
	}
}

func TestWatchStaleMine(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		r := newDeliverRig(t, t.TempDir())
		r.owner.startDND()
		stalePoll(r.tu, wdT0)
		end := wdT0.Add(30 * time.Minute)
		id, err := watchAdd(r.tu.watches, "eng4", staleRequest("", end), wdT0)
		if err != nil {
			t.Fatal(err)
		}
		r.tu.judgeWatchPass(wdT0)
		if r.tu.watches.WaitingFor("eng4") != 1 {
			t.Fatal("empty watch did not wait in one slot")
		}
		bead := func(id, owner string, offset time.Duration) bdBead {
			return bdBead{ID: id, Title: "Work " + id, Assignee: owner, Status: "in_progress", UpdatedAt: wdT0.Add(offset)}
		}
		bs := []bdBead{bead("z", "eng4", 10*time.Minute), bead("a", "eng4", time.Minute),
			bead("other", "eng2", 0), bead("old", "eng4", -20*time.Minute), bead("late", "eng4", 11*time.Minute)}
		stalePoll(r.tu, wdT0.Add(11*time.Minute), bs...)
		r.tu.judgeWatchPass(wdT0.Add(11 * time.Minute))
		if len(dndQueue(r.owner)) != 0 {
			t.Fatal("existing staleness triggered a new watch")
		}
		// The first poll after the deadline includes two in time and one too late.
		at := end.Add(time.Minute)
		stalePoll(r.tu, at, bs...)
		r.tu.judgeWatchPass(at)
		r.tu.judgeWatchPass(at)
		q := dndQueue(r.owner)
		if len(q) != 1 || len(q[0].WatchIDs) != 1 || q[0].WatchIDs[0] != id || q[0].Text != "[from initech, watch w1] FIRED: check progress (Work a (▶ a), Work z (▶ z) have not moved for 20m; set the watch again to keep watching)" {
			t.Fatalf("want one line naming both later assignments exactly once, got %+v", q)
		}
		dndSet(t, r.tu, "eng4", "off")
		r.settle()
		if strings.Count(r.typed(), "[from initech, watch w1]") != 1 || r.watch(id).Delivery.Delivered.IsZero() {
			t.Fatalf("typed %q delivery %+v", r.typed(), r.watch(id).Delivery)
		}
	})
}

func TestWatchStaleIPC(t *testing.T) {
	validator := watchValidatorFor
	tu := watchTUI(t)
	watchValidatorFor = validator // exercise the actual connection-side check
	stubAfter(t)
	end := opsT0.Add(time.Hour)
	a := bdBead{ID: "a", Title: "First", Status: "in_progress", Assignee: "eng4", UpdatedAt: opsT0.Add(-time.Hour)}
	b := bdBead{ID: "b", Title: "Next", Status: "in_progress", Assignee: "eng6", UpdatedAt: opsT0.Add(-time.Hour)}
	stalePoll(tu, opsT0)
	if got := watchIPC(t, tu, setIPC("eng1", staleRequest("", end))); !got.OK || got.Data != "w1" {
		t.Errorf("empty rig with bd: %+v", got)
	}
	stalePoll(tu, opsT0, a, b)
	for _, p := range []map[string]string{nil, {"mine": "eng6"}, {"bead": "a", "mine": "true"}, {"bead": "absent"}, {"bead": "a"}} {
		req := staleRequest("", end)
		req.Params = p
		if got := watchIPC(t, tu, setIPC("eng4", req)); got.OK || got.Error == "" || (p["bead"] == "a" && len(p) == 1 && !strings.Contains(got.Error, "already stale")) {
			t.Errorf("bad refusal for %v: %+v", p, got)
		}
	}
	set := func(owner string) IPCResponse { return watchIPC(t, tu, setIPC(owner, staleRequest("", end))) }
	if got := set("eng4"); !got.OK || got.Data != "w2\nalready stale: First (▶ a)" {
		t.Fatalf("set: %+v", got)
	}
	if got := set("eng4"); got.OK || !strings.Contains(got.Error, "already waits") {
		t.Fatalf("duplicate: %+v", got)
	}
	if got := set("eng6"); !got.OK || got.Data != "w3\nalready stale: Next (▶ b)" {
		t.Fatalf("second owner: %+v", got)
	}
	ws := tu.watches.Snapshot(opsT0)
	if len(ws) != 3 || watchKey(ws[1]) == watchKey(ws[2]) {
		t.Fatalf("owners share a condition: %+v", ws)
	}
	at := opsT0.Add(21 * time.Minute)
	a.UpdatedAt = opsT0.Add(time.Minute)
	stalePoll(tu, at, a, b)
	judgeWatches(tu.watches, tu.watchWorld(at), nil)
	ws = tu.watches.Snapshot(at)
	if ws[0].State != watch.Waiting || ws[1].State != watch.Fired || !strings.Contains(ws[1].Detail, "First (▶ a)") || ws[2].State != watch.Waiting {
		t.Fatalf("only the bead that moved and turned stale again should fire: %+v", ws)
	}
}

func TestWatchStaleDeadline(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		r := newDeliverRig(t, t.TempDir())
		r.owner.startDND()
		end := wdT0.Add(time.Hour)
		id, err := watchAdd(r.tu.watches, "eng4", staleRequest("", end), wdT0)
		if err != nil {
			t.Fatal(err)
		}
		stalePoll(r.tu, end)
		r.tu.judgeWatchPass(end)
		r.tu.judgeWatchPass(end.Add(time.Second))
		synctest.Wait() // sendInitechLine uses its own goroutine
		q := dndQueue(r.owner)
		if len(q) != 1 || q[0].Text != "[from initech] watch "+id+" ended: no watched bead turned stale by "+end.Local().Format("15:04") || len(r.superLines()) != 0 {
			t.Fatalf("all-clear: owner %+v super %v", q, r.superLines())
		}
		v := buildWatchesView([]watch.Watch{r.watch(id)}, r.tu.watchWorld(end), func(string) bool { return false }, end)
		if v.missed != 0 || len(v.ended) != 1 || v.ended[0].deadline != "ended, nothing stale · held" || v.ended[0].mark != '✓' ||
			strings.Contains(strings.Join(watchDetailLines(v.ended[0], end), " "), "missed") {
			t.Fatalf("wrong modal ending: %+v", v)
		}
	})
}

func TestWatchStaleOutage(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		r := newDeliverRig(t, t.TempDir())
		r.owner.startDND()
		end := wdT0.Add(time.Hour)
		_, err := watchAdd(r.tu.watches, "eng4", staleRequest("", end), wdT0)
		if err != nil {
			t.Fatal(err)
		}
		stalePoll(r.tu, wdT0, bdBead{ID: "a", Status: "in_progress", Assignee: "eng4", UpdatedAt: wdT0})
		r.tu.judgeWatchPass(end.Add(watchUnreadBound - time.Second))
		synctest.Wait()
		if len(dndQueue(r.owner)) != 0 || len(r.superLines()) != 0 {
			t.Fatal("old poll used to prove a deadline or a crossing")
		}
		r.tu.judgeWatchPass(end.Add(watchUnreadBound))
		r.tu.judgeWatchPass(end.Add(watchUnreadBound + time.Second))
		synctest.Wait()
		q := dndQueue(r.owner)
		if len(q) != 1 || !strings.Contains(q[0].Text, "MISSED: check progress (could not tell: bd did not answer since") || len(r.superLines()) != 1 || !strings.Contains(r.superLines()[0], "could not tell") {
			t.Fatalf("unread: owner %+v super %v", q, r.superLines())
		}
	})
}

// A restart after the ending was written can still owe the line. Only
// an answered stale watch gets the quiet ending, even with identical text.
func TestWatchStaleStoredEnding(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		root := t.TempDir()
		r := newDeliverRig(t, root)
		end := wdT0.Add(time.Hour)
		for _, kind := range []watch.Kind{"bead_stale", watch.KindSendHeld} {
			req := staleRequest("", end)
			if kind == watch.KindSendHeld {
				req.Kind, req.Params = kind, map[string]string{"pane": "eng3", "receipt": "r7", "for": "5m"}
			}
			id, err := watchAdd(r.tu.watches, "eng4", req, wdT0)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.tu.watches.End(id, watch.Missed, "no watched bead turned stale", end, end); err != nil {
				t.Fatal(err)
			}
		}
		restarted := newDeliverRigWith(t, root, nil, func(p *Pane) { p.startDND() })
		restarted.tu.deliverWatches(end)
		restarted.settle()
		q, lines := dndQueue(restarted.owner), restarted.superLines()
		if len(q) != 1 || !strings.Contains(q[0].Text, "watch w1 ended: no watched bead turned stale by ") || !strings.Contains(q[0].Text, "watch w2] MISSED") || len(lines) != 1 || !strings.Contains(lines[0], "watch w2] MISSED") {
			t.Fatalf("after restart: owner %+v super %v", q, lines)
		}
	})
}

func TestWatchStaleAtDeadlinePoll(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		name := "no move"
		if fresh {
			name = "recent comment"
		}
		t.Run(name, func(t *testing.T) {
			stubAfter(t)
			tu, _ := wiredTUI(t, wcT0)
			tu.paceChainRead.Store(true)
			tu.panes = []PaneView{&mockPaneView{name: "eng2", activity: StateIdle}}
			tu.project = &config.Project{}
			if err := yaml.Unmarshal([]byte("stuck_after: 1m\n"), &tu.project.Beads); err != nil {
				t.Fatal(err)
			}
			has, comments := projectHasBeads, bdAllComments
			t.Cleanup(func() { projectHasBeads, bdAllComments = has, comments })
			projectHasBeads = func(string) bool { return true }
			reads := 0
			bdAllComments = func(context.Context, string) (beadcomments.All, error) {
				reads++
				if fresh {
					return beadcomments.All{"a": {{CreatedAt: wcT0.Add(time.Second)}}}, nil
				}
				return beadcomments.All{}, nil
			}
			stubBeads(t, func() []bdBead {
				return []bdBead{{ID: "a", Title: "Build", Status: "in_progress", Assignee: "eng2", UpdatedAt: wcT0}}
			})
			deadline := wcT0.Add(time.Minute)
			if _, err := watchAdd(tu.watches, "eng4", staleRequest("a", deadline), wcT0); err != nil {
				t.Fatal(err)
			}
			tu.pollBeadsOnce(deadline)
			w := tu.watches.Snapshot(deadline)[0]
			if reads != 1 || (!fresh && w.State != watch.Fired) || (fresh && w.Detail != "no watched bead turned stale") {
				t.Fatalf("after %d crossing reads: %s %q", reads, w.State, w.Detail)
			}
		})
	}
}

func TestWatchStaleSharedCheckUsesEachDeadline(t *testing.T) {
	w := newFakeWorld(wcT0.Add(time.Hour))
	w.stale = []staleBead{{id: "a", name: "Build (▶ a)", at: wcT0.Add(20 * time.Minute), window: 20 * time.Minute}}
	p := map[string]string{"bead": "a"}
	short := wcWatch("w1", watch.KindBeadStale, p, 10*time.Minute)
	long := wcWatch("w2", watch.KindBeadStale, p, time.Hour)
	long.Owner = "eng6"
	s := &fakeWatchStore{ws: []watch.Watch{short, long}}
	judgeWatches(s, w, nil)
	first, _ := wcEndOf(t, s, "w1")
	second, _ := wcEndOf(t, s, "w2")
	if first.state != watch.Missed || first.detail != watch.NothingStaleDetail || second.state != watch.Fired || !second.at.Equal(w.stale[0].at) {
		t.Fatalf("same crossing, two deadlines: %+v", s.ends)
	}
}

// The first poll after a restart has no comment-count delta. Only the
// crossing read can see a pre-start comment or a git-only move.
func TestWatchStaleRestartReadsFamilyBeforeEnding(t *testing.T) {
	for _, tc := range []struct {
		name          string
		state         ActivityState
		age           time.Duration
		commit, child bool
	}{
		{"running owner", StateRunning, time.Hour, false, false},
		{"default window", StateIdle, 25 * time.Minute, true, false},
		{"grandchild", StateRunning, time.Hour, true, true},
	} {
		for _, moved := range []bool{false, true} {
			twin := "quiet"
			if moved {
				twin = "recent move"
			}
			t.Run(tc.name+"/"+twin, func(t *testing.T) {
				stubAfter(t)
				now := wcT0.Add(tc.age)
				recent := now.Add(-5 * time.Minute)
				b := bdBead{ID: "work", Status: "in_progress", Title: "Build", Assignee: "worker", UpdatedAt: wcT0, CommentCount: 4}
				r := &crossingRig{beads: []bdBead{b}}
				target := b.ID
				if tc.child {
					r.beads = append(r.beads, bdBead{ID: "part", Parent: b.ID, Status: "open", UpdatedAt: wcT0},
						bdBead{ID: "leaf", Parent: "part", Status: "closed", UpdatedAt: wcT0})
					target = "leaf"
				}
				// bd exports every comment its list counts.
				old := progress.Comment{CreatedAt: wcT0, Author: "worker"}
				r.comments = map[string][]progress.Comment{b.ID: {old, old, old, old}}
				if moved && tc.commit {
					r.commits = map[string][]progress.Commit{target: {{Subject: "fix (" + target + ")", When: recent}}}
				} else if moved {
					r.comments[target][3].CreatedAt = recent
				}
				prev, path := wiredTUI(t, wcT0)
				if _, err := watchAdd(prev.watches, "worker", staleRequest("", now.Add(time.Hour)), wcT0); err != nil {
					t.Fatal(err)
				}
				tu := crossingTUI(t, r)
				tu.panes = []PaneView{&mockPaneView{name: "worker", activity: tc.state}}
				tu.project.Beads = config.BeadsConfig{}
				var note string
				tu.watches, note = watch.Open(path, now)
				if note != "" {
					t.Fatal(note)
				}
				tu.pollBeadsOnce(now)
				tu.refreshPaceLines(now)
				if tu.paceStuck["worker"] || len(tu.paceIdle["worker"]) != 0 {
					t.Fatalf("a stale lookup changed pace: stuck %v, idle %v", tu.paceStuck, tu.paceIdle)
				}
				w := tu.watches.Snapshot(now)[0]
				want := watch.Fired
				if moved {
					want = watch.Waiting
				}
				if w.State != want {
					t.Errorf("first poll: %s %q, want %s", w.State, w.Detail, want)
				}
				err := tu.validateWatch(watch.KindBeadStale, map[string]string{"bead": b.ID}, "other", now)
				mine := alreadyStale("worker", tu.watchWorld(now))
				if moved && (err != nil || mine != "") || !moved && (err == nil || !strings.Contains(mine, "Build (▶ work)")) {
					t.Errorf("set after restart: named %v, mine %q", err, mine)
				}
				if got := tu.paceFamily(now)[b.ID]; moved && !got.Equal(recent) {
					t.Errorf("panel used %v, want %v", got, recent)
				}
				tu.pollBeadsOnce(now.Add(beadPollInterval))
				if r.bdCalls != 1 {
					t.Errorf("%d comment reads for the family, want one", r.bdCalls)
				}
				for _, member := range r.beads {
					if r.gitCalls[member.ID] != 1 {
						t.Errorf("%s reads: git %v", member.ID, r.gitCalls)
					}
				}
				if moved {
					tu.pollBeadsOnce(recent.Add(20 * time.Minute))
					if got := tu.watches.Snapshot(now)[0]; got.State != watch.Fired || got.Late {
						t.Errorf("true crossing: %+v", got)
					}
				}
			})
		}
	}
}

func TestWatchStaleSetWaitsForTheCrossingPoll(t *testing.T) {
	tu := newTestTUI()
	at := wcT0.Add(20 * time.Minute)
	b := bdBead{ID: "work", Title: "Build", Assignee: "worker", Status: "in_progress", UpdatedAt: wcT0}
	stalePoll(tu, at.Add(-time.Second), b)
	p := map[string]string{"bead": b.ID}
	if err := tu.validateWatch(watch.KindBeadStale, p, "worker", at); err != nil || alreadyStale("worker", tu.watchWorld(at)) != "" {
		t.Fatalf("called a bead stale from a poll before the crossing: %v", err)
	}
	stalePoll(tu, at, b)
	if err := tu.validateWatch(watch.KindBeadStale, p, "worker", at); err == nil || alreadyStale("worker", tu.watchWorld(at)) == "" {
		t.Fatal("quiet crossing on an answered poll was not reported")
	}
}

// An old lookup on a quiet child cannot settle a later crossing of its
// parent. The child can gain a commit without any change in bd.
func TestWatchStaleParentRechecksChildOnNextCrossing(t *testing.T) {
	stubAfter(t)
	r := &crossingRig{beads: []bdBead{
		{ID: "parent", Status: "in_progress", Assignee: "worker", UpdatedAt: wcT0},
		{ID: "child", Parent: "parent", Status: "closed", UpdatedAt: wcT0},
		{ID: "unrelated", Status: "closed", UpdatedAt: wcT0},
	}}
	tu := crossingTUI(t, r)
	now := wcT0.Add(15 * time.Minute)
	tu.pollBeadsOnce(now)
	move := now.Add(time.Minute)
	r.beads[0].UpdatedAt = move
	tu.pollBeadsOnce(move)
	if got := r.gitCalls["child"]; got != 1 {
		t.Errorf("child reads before second crossing: %d, want one", got)
	}
	tu.watches = opsStore(t)
	end := move.Add(time.Hour)
	if _, err := watchAdd(tu.watches, "worker", staleRequest("parent", end), move); err != nil {
		t.Fatal(err)
	}
	r.commits = map[string][]progress.Commit{"child": {{Subject: "update child", When: move.Add(10 * time.Minute)}}}
	tu.pollBeadsOnce(move.Add(15 * time.Minute))
	tu.pollBeadsOnce(move.Add(16 * time.Minute))
	if w := tu.watches.Snapshot(end)[0]; w.State != watch.Waiting || r.gitCalls["child"] != 2 || r.gitCalls["unrelated"] != 0 {
		t.Fatalf("expected a fresh child commit and no unrelated read: %s, calls %v", w.State, r.gitCalls)
	}
}
