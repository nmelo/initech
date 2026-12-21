package tui

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// Drive both witnesses through the journal and the normal screen tick.
// Reading the list more often must neither start nor advance the hold.
func TestJobWarning_ContinuousMismatchReachesListAndClears(t *testing.T) {
	const (
		one     = "  ⏵⏵ bypass permissions on · 1 shell"
		none    = "  ⏵⏵ bypass permissions on (shift+tab to cycle)"
		warning = "background jobs disagree (footer 1, job list 0)"
	)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now := start
	d2sxSampler(t, &now, func() (string, error) { return "", nil })
	p := turnPane(t, "seat")
	p.startedAt = start
	turnLog(t, p, nextQuestion, finishedReply)
	other := turnPane(t, "other")
	ui := newTestTUI(p, other)
	check := func(sec int, want string) {
		t.Helper()
		now = start.Add(time.Duration(sec) * time.Second)
		maintainModal(ui.panes, now, &ui.lastModalMaint)
		for range 2 {
			list, ok := ui.AllPanes()
			if !ok || len(list) != 2 || list[0].ActivityWarning != want || list[1].ActivityWarning != "" {
				t.Fatalf("second %d, want warning %q on the first seat only, got %+v", sec, want, list)
			}
		}
	}
	turnRows(t, p, "", one)
	for sec := 0; sec <= 5; sec++ {
		check(sec, "")
	}
	check(6, warning)
	check(7, warning)
	turnRows(t, p, "", none)
	check(8, "")
	turnRows(t, p, "", one)
	check(9, "")
	turnRows(t, p, "", none)
	check(10, "")
}

func TestJobWarning_JournalOnlyCutHiddenAndAgreement(t *testing.T) {
	p := jobSeat(t)
	turnLog(t, p, jobBash, jobResult, finishedReply)
	start := p.startedAt.Add(10 * time.Second)
	now := start
	d2sxSampler(t, &now, func() (string, error) { return "", nil })
	ui := newTestTUI(p)
	const warning = "background jobs disagree (footer 0, job list 1)"
	const idle = "  ⏵⏵ bypass permissions on (shift+tab to cycle)"
	check := func(sec int, mode, want string) {
		t.Helper()
		now = start.Add(time.Duration(sec) * time.Second)
		turnRows(t, p, "", mode)
		maintainModal(ui.panes, now, &ui.lastModalMaint)
		list, ok := ui.AllPanes()
		if !ok || len(list) != 1 || list[0].ActivityWarning != want || list[0].Activity != "background" || p.IsSuspended() {
			t.Fatalf("second %d: want %q, background and awake, got %+v", sec, want, list)
		}
	}
	check(0, idle, "")
	check(6, idle, warning)
	p.ResizeExact(24, 35)
	check(7, "  ⏵⏵ bypass permissions on · 2", "")
	check(20, "  ⏵⏵ bypass permissions on · 2", "")
	p.ResizeExact(24, 80)
	check(21, idle, "")
	p.SetVisible(false)
	check(27, idle, "")
	p.SetVisible(true)
	check(28, idle, "")
	check(34, idle, warning)
	check(35, "  ⏵⏵ bypass permissions on · 1 shell", "")
}

func TestJobWarning_OnlyCompleteEvidenceCountsTowardHold(t *testing.T) {
	const mode = "  ⏵⏵ auto mode on · 1 shell"
	zero, one := 0, 1
	read := Footer{Shells: &one, Monitors: &zero, Tasks: &zero}
	for _, tc := range []struct {
		name      string
		interrupt func(*Pane, *Footer, *string)
	}{
		{"missing list", func(p *Pane, _ *Footer, _ *string) { p.jobs.known = false }},
		{"no footer", func(_ *Pane, f *Footer, _ *string) { *f = Footer{} }},
		{"no monitors", func(_ *Pane, f *Footer, _ *string) { f.Monitors = nil }},
		{"no agents", func(_ *Pane, f *Footer, _ *string) { f.Tasks = nil }},
		{"no shells", func(_ *Pane, f *Footer, _ *string) { f.Shells = nil }},
		{"obscured", func(_ *Pane, _ *Footer, m *string) { *m = "" }},
		{"cut hint", func(_ *Pane, _ *Footer, m *string) { *m = "  ⏵⏵ auto mode on (shift+tab" }},
		{"ellipsis", func(_ *Pane, _ *Footer, m *string) { *m += " · ← 2 ag…" }},
		{"cut separator", func(_ *Pane, _ *Footer, m *string) { *m += " ·" }},
		{"edge", func(_ *Pane, _ *Footer, m *string) { *m = strings.Repeat("x", 78) }},
		{"dead", func(p *Pane, _ *Footer, _ *string) { p.alive = false }},
		{"suspended", func(p *Pane, _ *Footer, _ *string) { p.suspended = true }},
		{"hidden", func(p *Pane, _ *Footer, _ *string) { p.visible = false }},
		{"agreement", func(p *Pane, _ *Footer, _ *string) { p.jobs.counts.shells = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := jobSeat(t)
			p.jobs.known = true
			start := p.startedAt
			observe := func(sec int, f Footer, m string, want bool) {
				t.Helper()
				p.observeJobDisagreement(start.Add(time.Duration(sec)*time.Second), f, m, 80)
				if got := p.withJobWarning(""); (got != "") != want {
					t.Fatalf("second %d, want warning %t, got %q", sec, want, got)
				}
			}
			f, m := read, mode
			observe(0, read, mode, false)
			observe(6, read, mode, true)
			tc.interrupt(p, &f, &m)
			observe(7, f, m, false)
			observe(15, f, m, false)
			p.alive, p.suspended, p.visible = true, false, true
			p.jobs.known, p.jobs.counts.shells = true, 0
			observe(16, read, mode, false)
			observe(22, read, mode, true)
		})
	}
}

func TestJobWarning_NothingAndOtherAgentsStayQuiet(t *testing.T) {
	p := jobSeat(t)
	for _, sec := range []int{0, 10} {
		p.observeJobDisagreement(p.startedAt.Add(time.Duration(sec)*time.Second), Footer{}, "", 0)
		if got := p.withJobWarning(""); got != "" {
			t.Fatalf("no inputs: %q", got)
		}
	}
	one, zero := 1, 0
	p.jobs.known = true
	for _, kind := range []string{config.AgentTypeCodex, config.AgentTypeGeneric} {
		p.agentType = kind
		for _, sec := range []int{0, 10} {
			p.observeJobDisagreement(p.startedAt.Add(time.Duration(sec)*time.Second), Footer{Shells: &one, Monitors: &zero, Tasks: &zero}, "  ⏵⏵ auto mode on · 1 shell", 80)
		}
		if got := p.withJobWarning(""); got != "" {
			t.Fatalf("%s: %q", kind, got)
		}
	}
}

func TestJobWarning_CountsAllKindsAndPreservesOtherWarnings(t *testing.T) {
	p := jobSeat(t)
	p.jobs.known = true
	p.jobs.counts = backgroundWork{monitors: 1, tasks: 1}
	now := p.startedAt.Add(2 * time.Minute)
	p.activity = StateRunning
	p.evidenceMissingSince = p.startedAt
	p.jobs.missing = map[string]bool{"ended": true}
	const existing = "activity evidence missing for 1m · background end notice missing, no job shell for 30s"
	f, mode := parseFooterAndMode(lvxwFixture(t, "haiku310_footer_bgagent.txt"), 160)
	p.observeJobDisagreement(now, f, mode, 160)
	p.observeJobDisagreement(now.Add(6*time.Second), f, mode, 160)
	if got := p.withJobWarning(p.activityWarning(now)); got != existing+" · background jobs disagree (footer 3, job list 2)" {
		t.Fatalf("combined warning %q", got)
	}
	p.jobs.counts.shells = 1
	p.observeJobDisagreement(now.Add(7*time.Second), f, mode, 160)
	if got := p.withJobWarning(p.activityWarning(now)); got != existing {
		t.Fatalf("other warning lost: %q", got)
	}
}

// Each captured shape goes through the warning path as well as the public
// counts. A partial footer must stay quiet even opposite a nonempty list.
func checkJobFooter(t *testing.T, name string, rows []string, width int, want Footer) {
	t.Helper()
	p := testPane("seat")
	p.agentType = config.AgentTypeClaudeCode
	p.jobs.known = true
	expected := ""
	if want.Shells == nil || want.Monitors == nil || want.Tasks == nil {
		p.jobs.counts.shells = 1
	} else if total := *want.Shells + *want.Monitors + *want.Tasks; total > 0 {
		expected = fmt.Sprintf("background jobs disagree (footer %d, job list 0)", total)
	}
	f, mode := parseFooterAndMode(rows, width)
	for _, sec := range []int64{0, 6} {
		p.observeJobDisagreement(time.Unix(sec, 0), f, mode, width)
	}
	if got := p.withJobWarning(""); got != expected {
		t.Errorf("%s warning %q, want %q", name, got, expected)
	}
}

func TestJobWarning_SkippedScreenReadBreaksTheHold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := jobSeat(t)
		turnLog(t, p, nextQuestion, finishedReply)
		turnRows(t, p, "", "  ⏵⏵ auto mode on · 1 shell")
		ui := newTestTUI(p)
		start := time.Now()
		d2sxSampler(t, &start, func() (string, error) { return "", nil })
		check := func(sec int, warn bool) {
			t.Helper()
			maintainModal(ui.panes, start.Add(time.Duration(sec)*time.Second), &ui.lastModalMaint)
			if got := p.withJobWarning(""); (got != "") != warn {
				t.Fatalf("second %d, warning %q, want present %t", sec, got, warn)
			}
		}
		check(0, false)
		check(6, true)
		p.renderMu.Lock()
		check(7, false)
		p.renderMu.Unlock()
		check(8, false)
		check(14, true)
	})
}
