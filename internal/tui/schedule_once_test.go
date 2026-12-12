package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/schedule"
)

func addDated(t *testing.T, tui *TUI, late bool) {
	t.Helper()
	resp := cronIPC(t, tui, cronAddReq("eng1", CronAddRequest{
		To: "qa1", At: "2026-11-09 03:31", Message: "open", RunLate: late,
	}))
	if !resp.OK || !strings.HasPrefix(resp.Data, "added o1, owned by eng1") {
		t.Fatalf("dated add: %+v", resp)
	}
}

func oncePath(s *rigScheduler) string {
	return filepath.Join(s.root, ".initech", "schedule-once.yaml")
}

func TestOneShot_OnceAcrossRestarts(t *testing.T) {
	tui, clk := cronTUI(t)
	addDated(t, tui, false)
	due := clockAt(9, 3, 31)
	host := &fakeScheduleHost{}
	clk.set(due.Add(-time.Minute))
	s := newRigScheduler(tui.sched.root, host, clk.now)
	s.step(clk, clk.now())
	rows := s.snapshot()
	if len(rows) != 1 || rows[0].ID != "o1" || !rows[0].Next.Equal(due) {
		t.Fatalf("after restart: %+v", rows)
	}
	if got, _ := host.snap(); len(got) != 0 {
		t.Fatalf("delivered early: %q", got)
	}
	s.step(clk, due)
	if f, err := schedule.Load(oncePath(s)); err != nil || len(f.Jobs) != 0 || f.NextID != 1 {
		t.Fatalf("after delivery: %+v %v", f, err)
	}
	again := newRigScheduler(s.root, host, clk.now)
	again.step(clk, due.Add(time.Second))
	again.step(clk, due.AddDate(0, 0, 1))
	if got, sup := host.snap(); len(got) != 1 || got[0] != "qa1|eng1|[from eng1, schedule o1] open" || len(sup) != 0 {
		t.Fatalf("deliveries %q, super %q", got, sup)
	}
}

func TestOneShot_DowngradeAndIndependentIDs(t *testing.T) {
	tui, _ := cronTUI(t)
	s := tui.sched
	addDated(t, tui, false)
	readOnce := func() string {
		t.Helper()
		data, err := os.ReadFile(oncePath(s))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before := readOnce()
	// A pre-dated-cron rig reads and rewrites only schedule.yaml.
	f, err := schedule.Load(s.path)
	if err != nil || len(f.Jobs) != 0 {
		t.Fatalf("old schedule: %+v %v", f, err)
	}
	id, err := f.Add(schedule.Job{Owner: "eng1", To: "qa1", At: "03:31", Message: "daily", Created: s.now()})
	if err != nil || id != "s1" {
		t.Fatalf("recurring add: %s %v", id, err)
	}
	if err := schedule.Save(s.path, f); err != nil {
		t.Fatal(err)
	}
	if readOnce() != before {
		t.Fatal("recurring rewrite changed the one-shot file")
	}
	list := cronIPC(t, tui, IPCRequest{Action: "cron_list"})
	var rows []CronListing
	if err := json.Unmarshal([]byte(list.Data), &rows); err != nil || len(rows) != 2 || rows[0].ID != "s1" || rows[1].ID != "o1" {
		t.Fatalf("list: %+v %v", rows, err)
	}
	remove := IPCRequest{Action: "cron_remove", From: "eng2", Target: "o1"}
	if resp := cronIPC(t, tui, remove); resp.OK || !strings.Contains(resp.Error, "belongs to eng1") {
		t.Fatalf("non-owner remove: %+v", resp)
	}
	remove.From = "eng1"
	if resp := cronIPC(t, tui, remove); !resp.OK {
		t.Fatal(resp.Error)
	}
	if left := s.snapshot(); len(left) != 1 || left[0].ID != "s1" {
		t.Fatalf("after removal: %+v", left)
	}
}

func TestOneShot_PastDateRefusedWithoutWriting(t *testing.T) {
	tui, _ := cronTUI(t)
	resp := cronIPC(t, tui, cronAddReq("eng1", CronAddRequest{
		To: "qa1", At: "2026-11-03 03:31", Message: "open", RunLate: true,
	}))
	if resp.OK || resp.Error != "at \"2026-11-03 03:31\": choose a future local date and time" {
		t.Fatalf("past add: %+v", resp)
	}
	for _, path := range []string{tui.sched.path, oncePath(tui.sched)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("refused add touched %s: %v", path, err)
		}
	}
	addDated(t, tui, true)
}

func TestOneShot_LateAfterRestart(t *testing.T) {
	for _, run := range []bool{false, true} {
		logs := captureLogs(t)
		tui, clk := cronTUI(t)
		addDated(t, tui, run)
		host := &fakeScheduleHost{}
		clk.set(clockAt(9, 3, 47))
		back := newRigScheduler(tui.sched.root, host, clk.now)
		back.step(clk, clk.now())
		// A restart can recover an unsent notice. It must already have
		// reached the owner on the skip tick when the owner is available.
		if got, _ := host.snap(); !run && (len(got) != 1 || got[0] != "eng1|initech|[from initech] schedule o1 to qa1: not sent, 16m late, allowed 15m") {
			t.Fatalf("on the skip tick: %q", got)
		}
		back.step(clk, clockAt(10, 3, 31))
		newRigScheduler(back.root, host, clk.now).step(clk, clk.now())
		got, sup := host.snap()
		if len(back.snapshot()) != 0 || len(sup) != 0 {
			t.Fatalf("after late run: jobs %+v, super %q", back.snapshot(), sup)
		}
		if run {
			if len(got) != 1 || !strings.Contains(got[0], "(due 2026-11-09 03:31 while initech was down, 16m late) open") {
				t.Fatalf("run late: %q", got)
			}
		} else if len(got) != 1 || strings.Count(logs.String(), "16m late, allowed 15m (1 run skipped)") != 1 {
			t.Fatalf("skip: %q, log %q", got, logs.String())
		}
	}
}

type pausedOneShot struct {
	*fakeScheduleHost
	entered, resume chan struct{}
}

func (h *pausedOneShot) deliver(to, text, from string) SendVerdict {
	close(h.entered)
	<-h.resume
	return SendVerdict{Outcome: DeliveryDelivered}
}

func TestOneShot_ConsumedBeforeDeliveryAndCrashWarnsOnce(t *testing.T) {
	logs := captureLogs(t)
	tui, clk := cronTUI(t)
	addDated(t, tui, false)
	s := tui.sched
	host := &pausedOneShot{&fakeScheduleHost{}, make(chan struct{}), make(chan struct{})}
	s.host = host
	clk.set(clockAt(9, 3, 31))
	s.tick()
	<-host.entered
	defer func() { close(host.resume); s.wg.Wait() }()
	data, err := os.ReadFile(oncePath(s))
	if err != nil || strings.Contains(string(data), "open") || !strings.Contains(string(data), "o1") {
		t.Fatalf("during delivery, want only the receipt: %s %v", data, err)
	}
	// The first process has not recorded an outcome. Both restarts see
	// precisely the disk state left by the preceding process.
	next := &fakeScheduleHost{}
	for i := 0; i < 2; i++ {
		back := newRigScheduler(s.root, next, clk.now)
		back.step(clk, clk.now())
	}
	got, _ := next.snap()
	if len(got) != 1 || !strings.HasPrefix(got[0], "eng1|initech|") || !strings.Contains(got[0], "o1") ||
		!strings.Contains(got[0], "unconfirmed") || !strings.Contains(logs.String(), "unconfirmed") {
		t.Fatalf("want one owner warning and no replay: %q, log %q", got, logs.String())
	}
}

func TestOneShot_FailedDeliveryWarnsOwnerAndSuper(t *testing.T) {
	logs := captureLogs(t)
	tui, clk := cronTUI(t)
	addDated(t, tui, false)
	host := &fakeScheduleHost{refuse: map[string]string{"qa1": "not running"}}
	s := tui.sched
	s.host = host
	s.step(clk, clockAt(9, 3, 31))
	newRigScheduler(s.root, host, clk.now).step(clk, clk.now())
	got, sup := host.snap()
	if len(got) != 1 || !strings.HasPrefix(got[0], "eng1|initech|") || !strings.Contains(got[0], "o1") ||
		!strings.Contains(got[0], "did not deliver: not running") || len(sup) != 1 || !strings.Contains(logs.String(), "did not deliver: not running") {
		t.Fatalf("owner %q, super %q, log %q", got, sup, logs.String())
	}
}

func TestOneShot_SaveFailureCannotSend(t *testing.T) {
	tui, clk := cronTUI(t)
	addDated(t, tui, false)
	s := tui.sched
	host := &fakeScheduleHost{}
	s.host = host
	// Make the directory unwritable even as root, without changing permissions.
	dir := filepath.Dir(oncePath(s))
	if err := os.Rename(dir, dir+".kept"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.step(clk, clockAt(9, 3, 31))
	if got, _ := host.snap(); len(got) != 0 || len(s.snapshot()) != 1 {
		t.Fatalf("failed claim: deliveries %q, jobs %+v", got, s.snapshot())
	}
	if err := os.Rename(dir, dir+".blocker"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".kept", dir); err != nil {
		t.Fatal(err)
	}
	s.step(clk, clockAt(9, 3, 32))
	if got, _ := host.snap(); len(got) != 1 || !strings.Contains(got[0], "open") {
		t.Fatalf("after storage returned: %q", got)
	}
}

func TestOneShot_PaneAndQuietCommand(t *testing.T) {
	wakes := 0
	p := &Pane{name: "qa1", suspended: true, onSuspendedMessage: func(*Pane) { wakes++ }}
	tui, clk := cronTUI(t, p)
	addDated(t, tui, false)
	resp := cronIPC(t, tui, cronAddReq("eng1", CronAddRequest{
		To: "qa1", At: "2026-11-09 03:32", Command: "true", Quiet: true,
	}))
	if !resp.OK || resp.Data != "added o2, owned by eng1, quiet" {
		t.Fatalf("dated command: %+v", resp)
	}
	calls := 0
	tui.sched.runLine = func(context.Context, string, string) (string, int, error) {
		calls++
		return "", 0, nil
	}
	tui.sched.step(clk, clockAt(9, 3, 31))
	if p.QueuedMessageCount() != 1 || wakes != 1 || calls != 0 || len(tui.sched.snapshot()) != 1 {
		t.Fatalf("first minute: queued %d, wakes %d, calls %d", p.QueuedMessageCount(), wakes, calls)
	}
	tui.sched.step(clk, clockAt(9, 3, 32))
	if p.QueuedMessageCount() != 1 || wakes != 1 || calls != 1 || len(tui.sched.snapshot()) != 0 {
		t.Fatalf("quiet minute: queued %d, wakes %d, calls %d", p.QueuedMessageCount(), wakes, calls)
	}
}

func TestOneShot_FailedAddLeavesNothingPending(t *testing.T) {
	tui, clk := cronTUI(t)
	s := tui.sched
	if err := os.WriteFile(filepath.Dir(oncePath(s)), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	resp := cronIPC(t, tui, cronAddReq("eng1", CronAddRequest{
		To: "qa1", At: "2026-11-09 03:31", Message: "open",
	}))
	if resp.OK || resp.Error == "" || len(s.snapshot()) != 0 {
		t.Fatalf("failed add: %+v, jobs %+v", resp, s.snapshot())
	}
	host := &fakeScheduleHost{}
	s.host = host
	s.step(clk, clockAt(9, 3, 31))
	if got, _ := host.snap(); len(got) != 0 {
		t.Fatalf("refused add delivered %q", got)
	}
	dir := filepath.Dir(oncePath(s))
	if err := os.Rename(dir, dir+".blocker"); err != nil {
		t.Fatal(err)
	}
	clk.set(clockAt(4, 9, 0))
	addDated(t, tui, false) // The refusal consumed neither the id nor the date.
}

// A listing can be checking an owner's identity while a tick consumes the
// same job. The older read must not put the job back in memory.
func TestOneShot_SlowListCannotUndoClaim(t *testing.T) {
	tui, clk := cronTUI(t)
	addDated(t, tui, false)
	host := &fakeScheduleHost{}
	s := newRigScheduler(tui.sched.root, host, clk.now)
	entered, resume := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	s.isAgent = func(string) bool {
		if first.CompareAndSwap(false, true) {
			close(entered)
			<-resume
		}
		return true
	}
	done := make(chan []CronListing)
	go func() { done <- s.snapshot() }()
	<-entered
	s.step(clk, clockAt(9, 3, 31))
	close(resume)
	if rows := <-done; len(rows) != 0 {
		t.Fatalf("a stale listing revived %+v", rows)
	}
	s.step(clk, clockAt(9, 3, 32))
	if got, _ := host.snap(); len(got) != 1 {
		t.Fatalf("deliveries after concurrent list: %q", got)
	}
}

func TestOneShot_IndependentFileErrors(t *testing.T) {
	for _, badDated := range []bool{true, false} {
		tui, clk := cronTUI(t)
		s := tui.sched
		host := &fakeScheduleHost{}
		s.host = host
		bad, want := s.path, "o1"
		if badDated {
			bad, want = oncePath(s), "s1"
		}
		if err := os.MkdirAll(filepath.Dir(bad), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bad, []byte("jobs: [broken"), 0o600); err != nil {
			t.Fatal(err)
		}
		s.step(clk, clk.now())
		if badDated {
			resp := cronIPC(t, tui, cronAddReq("eng1", CronAddRequest{To: "qa1", At: "03:31", Message: "open"}))
			if !resp.OK {
				t.Fatal(resp.Error)
			}
		} else {
			addDated(t, tui, false)
		}
		s.step(clk, clockAt(9, 3, 31))
		got, sup := host.snap()
		if len(got) != 1 || !strings.Contains(got[0], "schedule "+want+"] open") ||
			len(sup) != 1 || !strings.Contains(sup[0], filepath.Base(bad)+" does not parse") {
			t.Fatalf("bad %s: delivered %q, super %q", bad, got, sup)
		}
		if data, err := os.ReadFile(bad); err != nil || string(data) != "jobs: [broken" {
			t.Fatalf("changed refused file %q: %v", data, err)
		}
	}
}

func TestOneShot_InterruptedWarningBeforeClear(t *testing.T) {
	tui, clk := cronTUI(t)
	s := tui.sched
	path := oncePath(s)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	const pending = "next_id: 1\nunconfirmed:\n  - {id: o1, owner: super, to: qa1}\n"
	if err := os.WriteFile(path, []byte(pending), 0o600); err != nil {
		t.Fatal(err)
	}
	// A refused warning must leave the receipt intact, with no per-tick spam.
	host := &fakeScheduleHost{refuse: map[string]string{"super": "not running"}}
	s.host = host
	s.step(clk, clk.now())
	host.refuse = nil
	s.step(clk, clk.now())
	if data, err := os.ReadFile(path); err != nil || string(data) != pending {
		t.Fatalf("cleared without owner acceptance: %q %v", data, err)
	}
	back := newRigScheduler(s.root, host, clk.now)
	back.step(clk, clk.now())
	got, sup := host.snap()
	if len(got) != 1 || !strings.HasPrefix(got[0], "super|initech|") || !strings.Contains(got[0], "unconfirmed") || len(sup) != 0 {
		t.Fatalf("want a single warning through the send path: %q %q", got, sup)
	}
	if data, err := os.ReadFile(path); err != nil || strings.Contains(string(data), "o1") {
		t.Fatalf("receipt after warning: %q %v", data, err)
	}
}

func TestOneShot_OwnerUnavailable(t *testing.T) {
	tui, clk := cronTUI(t)
	addDated(t, tui, false)
	s := tui.sched
	h := &fakeScheduleHost{refuse: map[string]string{"qa1": "not running", "eng1": "not running"}}
	s.host = h
	s.step(clk, clockAt(9, 3, 31))
	h.refuse = nil
	newRigScheduler(s.root, h, clk.now).step(clk, clk.now())
	got, sup := h.snap()
	if len(sup) != 1 || len(got) != 1 || !strings.HasPrefix(got[0], "eng1|initech|") || !strings.Contains(got[0], "unconfirmed") {
		t.Fatalf("after both refusals: %q, super %q", got, sup)
	}
}

func TestOneShot_MultipleDueTogether(t *testing.T) {
	tui, clk := cronTUI(t)
	addDated(t, tui, false)
	resp := cronIPC(t, tui, cronAddReq("eng1", CronAddRequest{
		To: "qa2", At: "2026-11-09 03:31", Message: "second",
	}))
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	s := tui.sched
	h := &fakeScheduleHost{}
	s.host = h
	s.step(clk, clockAt(9, 3, 31))
	newRigScheduler(s.root, h, clk.now).step(clk, clk.now())
	got, sup := h.snap()
	both := strings.Join(got, "\n")
	if len(got) != 2 || len(sup) != 0 || !strings.Contains(both, "qa1|eng1|[from eng1, schedule o1] open") || !strings.Contains(both, "qa2|eng1|[from eng1, schedule o2] second") {
		t.Fatalf("deliveries %q, super %q", got, sup)
	}
}
