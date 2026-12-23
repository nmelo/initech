package tui

import (
	"strings"
	"testing"
	"time"
)

// The handles the Claude tests have on the record of a text in the box. No
// test of it waits on a clock: lookAtBox makes reads that count one after the
// other, and ageBox moves the record into the past.

// keepText gives the pane the record a Claude send leaves behind, for ps.
func keepText(p *Pane, ps *pendingSubmit) *boxText {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	p.keepClaudeText(ps)
	return p.boxText
}

// armWithheld is keepText for a send that pressed no Enter into an empty box.
func armWithheld(p *Pane, body string) *boxText {
	ps := newPendingSubmit(body, "bracketed", "")
	ps.screenBefore = emptyClaudeBox
	return keepText(p, ps)
}

var emptyClaudeBox = strings.Split("Done.\n"+strings.Repeat("─", 40)+"\n❯ \n"+strings.Repeat("─", 40), "\n")

// standing is the text initech still goes on with, nil when there is none.
func standing(p *Pane) *boxText {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if p.boxText == nil || p.boxText.left {
		return nil
	}
	return p.boxText
}

// lookAtBox takes n looks that all count.
func lookAtBox(p *Pane, n int) {
	for range n {
		p.sendMu.Lock()
		if p.boxText != nil {
			p.boxText.countedAt = time.Time{}
		}
		p.tendBoxTextLocked()
		p.sendMu.Unlock()
	}
}

// ageBox makes everything the record waits for start d earlier.
func ageBox(p *Pane, d time.Duration) {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	b := p.boxText
	for _, at := range []*time.Time{&b.waitSince, &b.lastEnter, &b.dialogFrom, &b.passed, &b.gone, &b.boxAt} {
		if !at.IsZero() {
			*at = at.Add(-d)
		}
	}
}

// clearBox forgets the record without an end.
func clearBox(p *Pane) {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	p.setBoxText(nil)
}

// drew is the agent printing something.
func drew(p *Pane) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastOutputTime = time.Now()
}

// toldFailed reads the one report of a failed end and checks what it says.
func toldFailed(t *testing.T, events <-chan AgentEvent, want string) AgentEvent {
	t.Helper()
	ev := nextReport(t, events)
	if ev.End != endFailed || !strings.Contains(ev.ToSender, want) {
		t.Fatalf("report %+v, want a failed end that says %q", ev, want)
	}
	return ev
}

// nextReport is the next report beside the receipt changes. The bound is no
// wait: a report that never comes fails its test, and not the whole run.
func nextReport(t *testing.T, events <-chan AgentEvent) AgentEvent {
	t.Helper()
	bound := time.After(10 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.Receipt == nil {
				return ev
			}
		case <-bound:
			t.Fatal("no report came")
		}
	}
}

// checkHeld checks the answer of a send that initech goes on with.
func checkHeld(t *testing.T, p *Pane, v SendVerdict, want string) *boxText {
	t.Helper()
	b := standing(p)
	if v.Outcome != DeliveryHeld || !strings.Contains(v.Reason, want) || v.Receipt == "" || b == nil || b.msg.Receipt != v.Receipt {
		t.Fatalf("answer %+v with the record %+v, want held, %q", v, b, want)
	}
	return b
}

const (
	inTheBox   = "not submitted yet; initech submits it"
	notSeenYet = "not seen yet; initech keeps looking"
)
