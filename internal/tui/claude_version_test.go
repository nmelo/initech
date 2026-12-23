package tui

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	iexec "github.com/nmelo/initech/internal/exec"
)

// Existing proof fixtures have no Claude child. Give them a completed failed
// lookup so they stay independent of whichever CLI is installed on the host.
func measuredOnlyVersionProbe() *claudeVersionProbe {
	p := newClaudeVersionProbe(nil)
	p.once.Do(func() { close(p.done) })
	return p
}

func awaitVersionSurface(t *testing.T, events <-chan AgentEvent) AgentEvent {
	t.Helper()
	ev := nextReport(t, events)
	if ev.End != endFailed || !strings.Contains(ev.ToSender, "not submitted") || strings.Contains(ev.ToSender, "measured") {
		t.Fatalf("not the report of a failed end: %+v", ev)
	}
	return ev
}

func TestClaudeVersion_OffsetMismatchSurfacesBothVersions(t *testing.T) {
	p, _, events := proofPane(t)
	runner := &iexec.FakeRunner{Output: "2.1.240 (Claude Code)"}
	p.claudeVersion = newClaudeVersionProbe(func(_ context.Context, name string, args ...string) (string, error) {
		return runner.Run(name, args...)
	})
	armWithheld(p, longBody(60))
	// A different CLI convention uses offset 2. Our measured offset 1 is
	// now mismatched: the real proof must reject this literal 60-line/58 pair.
	const changedConvention = "[Pasted text #1 +58 lines]"
	p.emu.Write([]byte(proofScreen("❯ " + changedConvention)))
	if p.boxText.claude.provesSubmit(p, emuRowsBlocking(p.emu), false) {
		t.Fatal("fixture did not reach the failed ownership proof")
	}
	lookAtBox(p, 2)
	ageBox(p, emptyBoxHoldBound)
	lookAtBox(p, 1)
	ev := awaitVersionSurface(t, events)
	for _, want := range []string{"measured against " + collapsedPasteMeasuredVersion, "running 2.1.240", "+58 lines; ours would read +59"} {
		if !strings.Contains(ev.Detail, want) {
			t.Fatalf("missing %q: %s", want, ev.Detail)
		}
	}
	if len(runner.Calls) != 1 || runner.Calls[0] != "|claude --version" {
		t.Fatal(runner.Calls)
	}
	checkVersionsInEventLog(t, ev, collapsedPasteMeasuredVersion, "2.1.240")
	// The record is over: no second report and no second lookup.
	lookAtBox(p, 2)
	if got := drainRetryEvents(events); len(got) != 0 {
		t.Fatalf("duplicate report: %+v", got)
	}
}

// The version pair is still readable when the operator opens the event log.
func checkVersionsInEventLog(t *testing.T, ev AgentEvent, measured, running string) {
	t.Helper()
	s := tcell.NewSimulationScreen("")
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	defer s.Fini()
	s.SetSize(180, 24)
	u := newTestTUI()
	u.screen = s
	ev.End = notLate // whom a failed end is told is another test (TestAgentEvent_WhoHearsOfALateEnd)
	u.handleAgentEvent(ev)
	if len(u.notifications) != 0 {
		t.Errorf("delivery diagnostics queued a toast: %+v", u.notifications)
	}
	u.renderEventLog()
	visible := readScreenRect(s, 0, 0, 180, 24)
	for _, version := range []string{measured, running} {
		if !strings.Contains(visible, version) {
			t.Errorf("event log missing %s: %s", version, visible)
		}
	}
}

func TestClaudeVersion_SuccessfulProofNeverQueriesVersion(t *testing.T) {
	p, submits, _ := proofPane(t)
	var calls atomic.Int32
	p.claudeVersion = newClaudeVersionProbe(func(context.Context, string, ...string) (string, error) {
		calls.Add(1)
		return "2.1.240", nil
	})
	armWithheld(p, longBody(60))
	p.emu.Write([]byte(proofScreen("❯ [Pasted text #1 +59 lines]")))
	lookAtBox(p, 2)
	if keys := (&e1Rig{p: p, submits: submits}).keys(t); keys != "\r" {
		t.Fatal("positive proof did not submit")
	}
	if calls.Load() != 0 {
		t.Fatal("version lookup ran on successful delivery")
	}
	select {
	case <-p.claudeVersion.done:
		t.Fatal("cache was started on the happy path")
	default:
	}
}

func TestClaudeVersion_ConcurrentFailuresShareOneSessionLookup(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	probe := newClaudeVersionProbe(func(ctx context.Context, _ string, _ ...string) (string, error) {
		calls.Add(1)
		select {
		case <-release:
			return "2.1.240 (Claude Code)", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	events := make(chan AgentEvent, 8)
	for i := 0; i < 4; i++ {
		p := &Pane{name: "eng", eventCh: events, claudeVersion: probe}
		p.reportClaudeEnd(newPendingSubmit("a message that cannot be proven", "bracketed", ""),
			AgentEvent{End: endFailed, ToSender: "not submitted: proof failed"})
	}
	close(release)
	for i := 0; i < 4; i++ {
		if !strings.Contains(awaitVersionSurface(t, events).Detail, "running 2.1.240") {
			t.Fatal("cached version missing")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("executed %d times", calls.Load())
	}
}

func TestClaudeVersion_MissingBinaryIsCachedAndReportsMeasuredOnly(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var calls atomic.Int32
	probe := newClaudeVersionProbe(func(ctx context.Context, name string, args ...string) (string, error) {
		calls.Add(1)
		return (&iexec.DefaultRunner{}).RunContext(ctx, name, args...)
	})
	for i := 0; i < 2; i++ {
		p, _, events := proofPane(t)
		p.claudeVersion = probe
		armWithheld(p, longBody(60))
		p.emu.Write([]byte(proofScreen("❯ [Pasted text #1 +58 lines]")))
		ageBox(p, emptyBoxHoldBound)
		lookAtBox(p, 1)
		ev := awaitVersionSurface(t, events)
		if !strings.Contains(ev.Detail, "measured against "+collapsedPasteMeasuredVersion) || strings.Contains(ev.Detail, "running ") {
			t.Fatal(ev.Detail)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("missing binary retried %d times", calls.Load())
	}
}

func TestClaudeVersion_HungLookupDoesNotHoldSendLockAndTimesOut(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, _, events := proofPane(t)
		started := make(chan struct{})
		p.claudeVersion = newClaudeVersionProbe(func(ctx context.Context, _ string, _ ...string) (string, error) {
			close(started)
			<-ctx.Done()
			return "2.1.240", ctx.Err() // Partial output after timeout is not a version result.
		})
		armWithheld(p, longBody(60))
		p.emu.Write([]byte(proofScreen("❯ [Pasted text #1 +58 lines]")))
		returned := make(chan struct{})
		ageBox(p, emptyBoxHoldBound)
		go func() { lookAtBox(p, 1); close(returned) }()
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("lookup not reached")
		}
		select {
		case <-returned:
		case <-time.After(100 * time.Millisecond):
			t.Fatal("readLoop stalled behind lookup")
		}
		if !p.sendMu.TryLock() {
			t.Fatal("lookup retained the send lock")
		}
		p.sendMu.Unlock()
		ev := awaitVersionSurface(t, events)
		if !strings.Contains(ev.Detail, "measured against "+collapsedPasteMeasuredVersion) || strings.Contains(ev.Detail, "running ") {
			t.Fatal(ev.Detail)
		}
	})
}

func TestClaudeVersion_FailedOrUnparseableOutputDoesNotInventVersion(t *testing.T) {
	for _, tc := range []struct {
		output string
		err    error
	}{
		{"2.1.240", errors.New("failed")}, {"unexpected output", nil}, {"", nil}, {"2.1.240\x1b[31m", nil},
	} {
		probe := newClaudeVersionProbe(func(context.Context, string, ...string) (string, error) { return tc.output, tc.err })
		got := make(chan string, 1)
		probe.report(func(s string) { got <- s })
		select {
		case s := <-got:
			if s != "Claude measured against "+collapsedPasteMeasuredVersion {
				t.Fatal(s)
			}
		case <-time.After(time.Second):
			t.Fatal("lookup did not report")
		}
	}
}
