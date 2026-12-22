package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestClaudeJobs_SuspendVetoAtBothEntryPoints(t *testing.T) {
	for _, path := range []string{"manual", "pressure"} {
		for _, witness := range []string{"journal", "footer", "neither"} {
			t.Run(path+"/"+witness, func(t *testing.T) {
				p := jobSeat(t)
				p.memoryRSS = 500000
				p.safeGo = func(fn func()) { fn() }
				mode := "  ⏵⏵ bypass permissions on · 2"
				if witness == "journal" {
					turnLog(t, p, jobBash, jobResult, finishedReply)
				}
				if witness == "footer" {
					mode = "  ⏵⏵ bypass permissions on · 2 shells"
				}
				turnRows(t, p, "", mode)
				ui := newResourceTestTUI(100000, 10000, 80)
				ui.projectRoot = t.TempDir()
				ui.panes = []PaneView{p}
				if path == "manual" {
					err := ui.suspendAgent(p.Name())
					if witness != "neither" && (err == nil || !strings.Contains(err.Error(), "background")) {
						t.Errorf("no truthful refusal: %v", err)
					}
					if witness == "neither" && err != nil {
						t.Fatal(err)
					}
				} else {
					ui.checkSuspendPolicy()
				}
				want := witness == "neither"
				if p.IsSuspended() != want || p.IsAlive() == want || ui.fleetState().IsSuspended(agentKey(p)) != want {
					t.Errorf("suspended %v, alive %v, want suspended %v", p.IsSuspended(), p.IsAlive(), want)
				}
			})
		}
	}
}

func TestClaudeJobs_ConfirmedAbsenceOnlyClosesAfterThirtySeconds(t *testing.T) {
	p := jobSeat(t)
	turnLog(t, p, jobBash, jobResult, finishedReply)
	clock := p.startedAt.Add(time.Minute)
	p.pid = 100
	d2sxSampler(t, &clock, func() (string, error) { return d2sxTable(d2sxProc{100, 1, time.Minute, "claude"}), nil })
	ui := &TUI{panes: []PaneView{p}}
	turnRows(t, p, "", "  ⏵⏵ bypass permissions on · 2")
	for i := 0; i <= 30; i++ {
		ui.modalMaintenance(clock)
		if i < 30 && p.Activity() != StateBackground {
			t.Fatalf("lost job at second %d", i)
		}
		clock = clock.Add(time.Second)
	}
	if p.Activity() != StateIdle || p.activityWarning(clock) == "" {
		t.Fatalf("absent job: %v, warning %q", p.Activity(), p.activityWarning(clock))
	}
}

// A real pressure pass can lose its oldest candidate after selection. It
// must not record a park, credit memory or abandon a second idle candidate.
func TestClaudeJobs_PressureRechecksOnMainAfterSelection(t *testing.T) {
	p := jobSeat(t)
	p.safeGo = func(fn func()) { fn() }
	p.memoryRSS = 500000
	next := newResourceTestPane("other", true, StateIdle, "", p.startedAt)
	next.safeGo = func(fn func()) { fn() }
	ui := newResourceTestTUI(100000, 10000, 80)
	ui.projectRoot = t.TempDir()
	ui.panes = []PaneView{p, next}
	ui.ipcCh = make(chan ipcAction)
	done := make(chan struct{})
	go func() { defer close(done); ui.checkSuspendPolicy() }()
	ops := 0
	for {
		select {
		case op := <-ui.ipcCh:
			ops++
			if ops == 2 {
				turnLog(t, p, jobBash, jobResult, finishedReply)
			}
			op.fn()
			close(op.done)
		case <-done:
			if ops < 2 || p.IsSuspended() || !p.IsAlive() || !next.IsSuspended() {
				t.Fatalf("ops %d, parked busy %v, parked idle %v", ops, p.IsSuspended(), next.IsSuspended())
			}
			if len(ui.agentEvents) != 1 || (<-ui.agentEvents).Pane != next.Name() {
				t.Error("pressure credited a refused park")
			}
			return
		}
	}
}

func TestClaudeJobs_ShellSamplingIgnoresWidthAndAgents(t *testing.T) {
	p := jobSeat(t)
	p.pid = 100
	clock := p.startedAt.Add(time.Minute)
	reads := 0
	d2sxSampler(t, &clock, func() (string, error) {
		reads++
		return d2sxTable(d2sxProc{100, 1, time.Minute, "claude"}, d2sxProc{101, 100, 58 * time.Second, "zsh"}), nil
	})
	ui := &TUI{panes: []PaneView{p}}
	turnRows(t, p, "", "  ⏵⏵ bypass permissions on · 1 shell")
	turnLog(t, p, finishedReply)
	tick := func() { ui.modalMaintenance(clock); clock = clock.Add(time.Second) }
	tick()
	tick()
	if reads != 0 {
		t.Errorf("stale footer started %d process reads", reads)
	}
	turnRows(t, p, "", "")
	turnLog(t, p, jobResult, finishedReply)
	for range 35 {
		tick()
	}
	if reads != 35 || p.Activity() != StateBackground || p.activityWarning(clock) != "" {
		t.Errorf("hidden live job after %d reads: %v, %q", reads, p.Activity(), p.activityWarning(clock))
	}
	turnLog(t, p, jobDone, strings.Replace(jobResult, `"backgroundTaskId":"b123"`, `"agentId":"a123","isAsync":true`, 1), finishedReply)
	before := reads
	for range 35 {
		tick()
	}
	if reads != before || p.Activity() != StateBackground {
		t.Errorf("agent-only job sampled or cleared: %v, %d reads", p.Activity(), reads-before)
	}
}

func TestClaudeJobs_AbsenceRequiresContinuousSamplesAndLeavesAgents(t *testing.T) {
	p := jobSeat(t)
	p.pid = 100
	agent := strings.Replace(jobResult, `"backgroundTaskId":"b123"`, `"agentId":"agent","status":"async_launched"`, 1)
	monitor := strings.Replace(jobResult, `"backgroundTaskId":"b123"`, `"taskId":"watch","persistent":false`, 1)
	turnLog(t, p, jobResult, monitor, agent, finishedReply)
	clock := p.startedAt.Add(time.Minute)
	table := "100 1 01:00 claude"
	d2sxSampler(t, &clock, func() (string, error) { return table, nil })
	ui := &TUI{panes: []PaneView{p}}
	turnRows(t, p, "", "")
	tick := func(n int) {
		for range n {
			ui.modalMaintenance(clock)
			clock = clock.Add(time.Second)
		}
	}
	check := func(want int) {
		t.Helper()
		w, known := p.claudeJobCounts()
		if !known || w.shells != want || w.monitors != want || w.tasks != 1 || p.Activity() != StateBackground {
			t.Fatalf("counts %+v, known %v, state %v", w, known, p.Activity())
		}
	}
	tick(28)
	table = "100 1 01:00 node"
	tick(35)
	check(1)
	table = "100 1 01:00 claude"
	tick(28)
	clock = clock.Add(time.Minute)
	tick(28)
	check(1)
	table += "\n101 100 00:03 bash"
	tick(1)
	table = "100 1 01:00 claude"
	tick(30)
	check(1)
	tick(1)
	check(0)
	panes, ok := ui.AllPanes()
	if !ok || !strings.Contains(panes[0].ActivityWarning, "30s") {
		t.Fatalf("missing-end warning lost from status: %+v", panes)
	}
	turnLog(t, p, jobDone)
	if p.activityWarning(clock) == "" {
		t.Fatal("late shell notice hid the missing monitor notice")
	}
	turnLog(t, p, strings.Replace(jobDone, "b123", "watch", 1))
	if p.activityWarning(clock) != "" {
		t.Fatal("late notices did not clear warning")
	}
	check(0)
}

func TestClaudeJobs_ProcessStartDeterminesShellAge(t *testing.T) {
	p := jobSeat(t)
	p.pid = 100
	turnLog(t, p, jobResult, finishedReply)
	clock := p.startedAt.Add(time.Minute)
	d2sxSampler(t, &clock, func() (string, error) { return "100 1 01:00 claude\n101 100 00:59 zsh", nil })
	ui := &TUI{panes: []PaneView{p}}
	turnRows(t, p, "", "")
	ui.modalMaintenance(clock)
	if b := paneBusy(p, clock); b == nil || b.SinceSec != 59 || b.SeenFor {
		t.Fatalf("want job process age 59s, got %+v", b)
	}
}

func TestClaudeJobs_EmptyConversationAndFreshFooterVeto(t *testing.T) {
	p := jobSeat(t)
	p.safeGo = func(fn func()) { fn() }
	ui := newResourceTestTUI(100000, 10000, 80)
	ui.projectRoot = t.TempDir()
	ui.panes = []PaneView{p}
	turnLog(t, p)
	for _, mode := range []string{"  ⏵⏵ auto mode on · 1 monitor", "  ⏵⏵ auto mode on · 1 shell", "  ⏵⏵ auto mode on\n  ⏺ main\n  ◯ helper"} {
		turnRows(t, p, "", mode)
		if err := ui.suspendAgent(p.Name()); err == nil || p.IsSuspended() {
			t.Fatalf("parked despite footer %q: %v", mode, err)
		}
	}
	turnRows(t, p, "", "  ⏵⏵ auto mode on")
	if err := ui.suspendAgent(p.Name()); err != nil || !p.IsSuspended() {
		t.Fatalf("zero jobs: parked %v, err %v", p.IsSuspended(), err)
	}
}

func TestClaudeJobs_ExitStopsPollingAndReportingJobs(t *testing.T) {
	p := jobSeat(t)
	turnLog(t, p, jobResult, finishedReply)
	if !p.needsJobTree() || paneBusy(p, p.startedAt.Add(time.Minute)) == nil {
		t.Fatal("live job missing")
	}
	p.beginClose()
	if p.needsJobTree() || paneBusy(p, p.startedAt.Add(time.Minute)) != nil {
		t.Fatal("departed process still requests a tree or reports work")
	}
}

func TestClaudeJobs_LockedScreenCannotAuthorizeSuspension(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := jobSeat(t)
		p.safeGo = func(fn func()) { fn() }
		turnRows(t, p, "", "  ⏵⏵ auto mode on · 1 shell")
		ui := newResourceTestTUI(100000, 10000, 80)
		ui.projectRoot = t.TempDir()
		ui.panes = []PaneView{p}
		p.renderMu.Lock()
		err := ui.suspendAgent(p.Name())
		p.renderMu.Unlock()
		if err == nil || p.IsSuspended() || !p.IsAlive() {
			t.Fatalf("screen lock let a park through: %v", err)
		}
	})
}

func TestClaudeJobs_EndRequiresTerminalRecord(t *testing.T) {
	for _, text := range []string{
		strings.Replace(jobDone, "completed", "in_progress", 1),
		strings.Replace(jobDone, "enqueue", "dequeue", 1),
		strings.Replace(jobDone, "<task-notification>", "quoted <task-notification>", 1),
		strings.Replace(jobDone, "<status>completed</status>", "<event><status>completed</status></event>", 1),
		strings.Replace(jobDone, "b123", "other", 1),
	} {
		p := jobSeat(t)
		turnLog(t, p, jobResult, text, finishedReply)
		if p.Activity() != StateBackground {
			t.Errorf("closed on %s", text)
		}
	}
}
