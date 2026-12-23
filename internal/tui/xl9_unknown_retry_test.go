package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ini-xl9 (d): a send whose outcome was UNKNOWN is kept. Our own text provably
// in the box gets another Enter; a box that reads without it ends the record; a
// screen with no box waits to the bound; a dialog is never answered; the next
// send waits behind it.

// xl9Kept is a pane with an UNKNOWN send kept, as the send path leaves it: the
// text was in the box, one Enter went out, and what became of it was not seen.
// The agent has drawn since.
func xl9Kept(t *testing.T, body, screen string) (*Pane, <-chan AgentEvent, func() int32) {
	t.Helper()
	p, submits, events := proofPane(t)
	n := nma5Enters(t, submits, func(int) {})
	nma5Paint(p, screen)
	ps := newPendingSubmit(body, "bracketed", "")
	ps.echoed, ps.enters, ps.enteredAt = true, 1, time.Now().Add(-boxEnterGap)
	keepText(p, ps)
	drew(p)
	return p, events, func() int32 { time.Sleep(60 * time.Millisecond); return n.Load() }
}

func xl9Boxed(row string) string {
	rule := strings.Repeat("─", 60)
	return "Done.\r\n" + rule + "\r\n" + row + "\r\n" + rule
}

// xl9Pending is the text the pane still goes on with (standing).
func xl9Pending(p *Pane) *boxText { return standing(p) }

// AC9: our body still in the box behind a lost Enter: it gets one more, and
// no third before its gap is over.
func TestUnknownRetry_OurBodyInTheBoxGetsOneEnter(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, events, enters := xl9Kept(t, nma5Body, xl9Boxed("❯ "+nma5Body))
		lookAtBox(p, 1)
		if n := enters(); n != 0 {
			t.Fatalf("one look pressed %d Enters", n)
		}
		lookAtBox(p, 3)
		if n := enters(); n != 1 {
			t.Fatalf("%d Enters, want exactly 1", n)
		}
		nma5Paint(p, xl9Boxed("❯ "))
		lookAtBox(p, 2)
		if standing(p) != nil || len(repaintReports(events)) != 0 {
			t.Error("the text left the box: the record ends, and silently")
		}
	})
}

// A box that reads and no longer holds our text ends it: no Enter, no report.
func TestUnknownRetry_ABoxWithoutOurTextEndsQuietly(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		for _, row := range []string{"❯ ", "❯ lunch order: two of the usual"} {
			p, events, enters := xl9Kept(t, nma5Body, xl9Boxed(row))
			lookAtBox(p, 1)
			if standing(p) == nil {
				t.Fatalf("%q: one look ended it", row)
			}
			lookAtBox(p, 1)
			if n := enters(); n != 0 || standing(p) != nil {
				t.Fatalf("%q: %d Enters, still standing %v", row, n, standing(p) != nil)
			}
			if got := repaintReports(events); len(got) != 0 {
				t.Errorf("%q: reported %+v", row, got)
			}
		}
	})
}

// Feed it nothing: no box on screen waits, then ends at the bound, and its
// sender hears that it may have arrived.
func TestUnknownRetry_NoBoxWaitsToTheBound(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, events, enters := xl9Kept(t, nma5Body, "Loading conversation...")
		lookAtBox(p, 3)
		if standing(p) == nil {
			t.Fatal("a screen with no box ended the kept send before its bound")
		}
		ageBox(p, emptyBoxHoldBound)
		lookAtBox(p, 1)
		toldFailed(t, events, "may or may not have arrived")
		if n := enters(); n != 0 || standing(p) != nil {
			t.Fatalf("%d Enters with no box on screen, still standing %v", n, standing(p) != nil)
		}
	})
}

// Never into a dialog: our text quoted under an open prompt gets no Enter.
func TestUnknownRetry_ADialogIsNeverAnswered(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, _, enters := xl9Kept(t, nma5Body, xl9Boxed("❯ "+nma5Body))
		latch := func(open bool) {
			p.mu.Lock()
			p.dialogOpen = open // the dialog is latched; our text is still on screen
			p.mu.Unlock()
		}
		latch(true)
		lookAtBox(p, 3)
		if n := enters(); n != 0 || standing(p) == nil {
			t.Fatalf("%d Enters under a dialog, still standing %v", n, standing(p) != nil)
		}
		latch(false) // the twin: the dialog closes, our text still there
		lookAtBox(p, 2)
		if n := enters(); n != 1 {
			t.Fatalf("%d Enters once the dialog closed, want 1", n)
		}
	})
}

// The next send waits behind it, also with a draft beside our text, which
// gets no Enter.
func TestUnknownRetry_TheNextSendWaitsBehindIt(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, _, enters := xl9Kept(t, nma5Body, xl9Boxed("❯ "+nma5Body+" and also my own note"))
		p.sendMu.Lock()
		v := sendPaneTextLocked(p, "Paint the gate green and oil its hinges", true)
		p.sendMu.Unlock()
		if v.Outcome != DeliveryHeld || !strings.Contains(v.Reason, "its box still holds an unsent message") || p.QueueLen() != 1 {
			t.Fatalf("answer %+v, %d waiting", v, p.QueueLen())
		}
		lookAtBox(p, 3)
		if n := enters(); n != 0 {
			t.Fatalf("%d Enters with a draft beside our text, want 0", n)
		}
	})
}

// xl9Capture is a testdata capture as a screen to paint, with old replaced.
func xl9Capture(t *testing.T, name, old, new string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.TrimRight(string(b), "\n")
	if old != "" {
		if !strings.Contains(s, old) {
			t.Fatalf("%s holds no %q", name, old)
		}
		s = strings.Replace(s, old, new, 1)
	}
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// The 2.1.318 shapes (eng4's captures). Mid-turn, a taken Enter queues our
// line above the box and the box reads Claude's hint: it went in. A pasted body
// behind a lost Enter shows only as a placeholder with our count: ours when the
// box did not show that same placeholder before the paste.
func TestUnknownRetry_TheCapturedShapes(t *testing.T) {
	for _, w := range []string{"100", "40"} {
		t.Run("queued_w"+w, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				screen := xl9Capture(t, "haiku318_queued_midturn_w"+w+".txt", "a queued line typed mid-turn", nma5Body)
				p, events, enters := xl9Kept(t, nma5Body, screen)
				lookAtBox(p, 2)
				if n := enters(); n != 0 || standing(p) != nil || len(repaintReports(events)) != 0 {
					t.Fatalf("%d Enters with our line queued mid-turn, still standing %v", n, standing(p) != nil)
				}
			})
		})
	}
	label := []string{"Done.", emptyClaudeBox[1], "❯ [Pasted text #1 +5 lines]", emptyClaudeBox[1]}
	for name, tc := range map[string]struct {
		before []string
		tail   string
		want   int32
	}{
		"empty before":       {emptyClaudeBox, "", 1},
		"the same before":    {label, "[Pasted text #1 +5 lines]", 0},
		"no box read before": {[]string{"Loading conversation..."}, "", 0},
		"nothing read":       {nil, "", 0},
	} {
		t.Run("pasted_w100 "+name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, submits, _ := proofPane(t)
				n := nma5Enters(t, submits, func(int) {})
				nma5Paint(p, xl9Capture(t, "haiku318_composer_pasted_w100.txt", "", ""))
				ps := newPendingSubmit("line one of six\nline two\nline three\nline four\nline five\nline six", "bracketed", tc.tail)
				ps.enters, ps.enteredAt, ps.screenBefore = 1, time.Now().Add(-boxEnterGap), tc.before
				keepText(p, ps)
				drew(p)
				lookAtBox(p, 2)
				time.Sleep(60 * time.Millisecond)
				if got := n.Load(); got != tc.want {
					t.Fatalf("%d Enters, want %d", got, tc.want)
				}
			})
		})
	}
}

// pm's two-sided proof: our text and nothing else. A draft typed after or
// before the stuck body gets no Enter; a box cropped to the body's last
// lines (its prompt row scrolled off) still gets its one.
func TestUnknownRetry_OnlyOurTextInTheBoxGetsTheEnter(t *testing.T) {
	rule := strings.Repeat("─", 60)
	const four = "first line of the stuck body\nsecond line of the stuck body\nthird line of the stuck body\nfourth line ends it"
	for name, c := range map[string]struct {
		body, screen string
		want         int32
	}{
		"draft after":               {nma5Body, xl9Boxed("❯ " + nma5Body + " and also my own note"), 0},
		"draft before":              {nma5Body, xl9Boxed("❯ my own note first " + nma5Body), 0},
		"only ours":                 {nma5Body, xl9Boxed("❯ " + nma5Body), 1},
		"a short piece only":        {"ok\n" + nma5Body, xl9Boxed("❯ ok"), 0},
		"cropped to its last lines": {four, "third line of the stuck body\r\nfourth line ends it\r\n" + rule + "\r\n  Haiku 5.5 │ Solo │ 4%", 1},
		"cropped with a draft after": {four,
			"third line of the stuck body\r\nfourth line ends it plus mine\r\n" + rule + "\r\n  Haiku 5.5 │ Solo │ 4%", 0},
	} {
		t.Run(name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, _, enters := xl9Kept(t, c.body, c.screen)
				lookAtBox(p, 2)
				if got := enters(); got != c.want {
					t.Fatalf("%d Enters, want %d", got, c.want)
				}
			})
		})
	}
}
