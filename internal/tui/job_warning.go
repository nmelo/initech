package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"
)

// A job start and its footer repaint arrive separately. Only the regular
// maintenance read advances the hold, never a request for status.
const jobDisagreementHold = 5 * time.Second

type jobDisagreement struct {
	since          time.Time
	footer, listed int
	show           bool
}

// A truncated mode hint can establish zero for display, and a cut line
// can still contain both complete counters. Neither is a complete witness.
func wholeJobLine(mode string, width int) bool {
	row := strings.TrimRight(mode, " ")
	if row == "" || runewidth.StringWidth(row) >= width-footerRightMargin || strings.Contains(row, "…") || strings.HasSuffix(row, "·") {
		return false
	}
	_, hint, found := strings.Cut(row, modeLineHint)
	return !found || strings.Contains(hint, ")")
}

// Compare only the current screen read. bgFooter may still carry counts
// from an earlier frame, and bgWork can be capped by the process tree.
func (p *Pane) observeJobDisagreement(now time.Time, f Footer, mode string, width int) {
	if !p.usesClaudeTurns() {
		return
	}
	work, known := p.claudeJobCounts()
	readable := known && f.fullyReadable() && wholeJobLine(mode, width)
	p.mu.Lock()
	defer p.mu.Unlock()
	d := &p.jobDisagreement
	if !readable || !p.alive || p.suspended || !p.visible {
		*d = jobDisagreement{}
		return
	}
	footer := *f.Shells + *f.Monitors + *f.Tasks
	listed := work.shells + work.monitors + work.tasks
	if footer == listed {
		*d = jobDisagreement{}
		return
	}
	if d.since.IsZero() {
		d.since = now
	}
	d.footer, d.listed = footer, listed
	d.show = now.Sub(d.since) > jobDisagreementHold
}

// withJobWarning preserves independent activity warnings in the same list field.
func (p *Pane) withJobWarning(existing string) string {
	p.mu.Lock()
	d := p.jobDisagreement
	show := d.show && p.alive && !p.suspended && p.visible
	p.mu.Unlock()
	if !show {
		return existing
	}
	if existing != "" {
		existing += " · "
	}
	return existing + fmt.Sprintf("background jobs disagree (footer %d, job list %d)", d.footer, d.listed)
}
