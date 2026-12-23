package tui

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/watch"
)

const (
	shortCodexBox   = "› Ask Codex to do anything\n\n  main · Model · Context 17%\n  ← for agents"
	shortCodexIdle  = "\n\n\n\n" + shortCodexBox
	shortCodexFresh = "\n• Working (0s • esc to interrupt)\n\n\n" + shortCodexBox
	shortCodexBusy  = "\n• Working (7s • esc to interrupt)\n\n\n" + shortCodexBox
	shortCodexMsg   = "Read the example and report\nonly the result."
	shortCodexEcho  = "› Read the example and report\n  only the result.\n\n  status"
)

type codexSubmission struct {
	cols, rows           int
	before, draft, after string
	action, body, want   string
	enters               int
	setup                func(*Pane, *pkinFake)
}

func (tc codexSubmission) check(t *testing.T) {
	t.Helper()
	sendBubble(t, func(t *testing.T) {
		app, p, child, _ := narrowRig(t, "codex", tc.before, tc.cols)
		p.emu.Resize(tc.cols, tc.rows)
		child.paint(tc.before)
		child.shows, child.after = tc.draft, tc.after
		if tc.setup != nil {
			tc.setup(p, child)
		}
		v := narrowSend(t, app, p, tc.action, tc.body)
		synctest.Wait()
		got, _, _ := child.stream()
		if got != string(bracketedBody(tc.body))+strings.Repeat("\r", tc.enters) {
			t.Errorf("got %d pastes, %d Enters, want one paste and %d Enters: %q", strings.Count(got, "\x1b[200~"), child.enters.Load(), tc.enters, got)
		}
		if v.Delivery != tc.want || v.OK != (tc.want != DeliveryNotDelivered) {
			t.Fatalf("reply %+v, want %s", v, tc.want)
		}
		switch tc.want {
		case DeliverySteered:
			want := "taken by " + p.name + "'s running task; its pane is too short to show the message"
			if strings.HasPrefix(tc.after, "› ") {
				want = "steered into " + p.name + "'s running task"
			}
			if v.Data != want {
				t.Errorf("got %q, want %q", v.Data, want)
			}
		case DeliveryHeld:
			if !strings.Contains(v.Data, "do not send it again (receipt ") {
				t.Errorf("a held text does not say that initech goes on with it: %q", v.Data)
			}
		}
	})
}

// Masked Codex 0.177 captures, grouped by layout. The continuation at
// the top of a ten-row screen has lost its user-turn chevron.
func TestCodexShortSendTaken(t *testing.T) {
	const tail = "  only the result.\n\n"
	const reconnect = "\n• Server is busy, reconnecting 1/5 (0s • esc to …\n  └ Exceeded retry limit, last status: 429 Too\n    Many Requests\n\n\n" + shortCodexBox
	for _, tc := range []struct {
		cols, rows, count int
		after             string
		working           bool
	}{
		{49, 10, 4, tail + shortCodexFresh, false},
		{50, 10, 3, tail + shortCodexFresh, false},
		{49, 9, 3, "\n" + shortCodexFresh, false},
		{49, 8, 1, shortCodexFresh, false},
		{50, 8, 1, strings.Replace(shortCodexFresh, "main · Model · Context 17%", "⎇ main │ Model │ 18% │ 16% ┃▓░░░░░░░░", 1), false},
		{99, 8, 1, strings.Replace(shortCodexFresh, "main · Model · Context 17%", "Model · Context 19% used · weekly 84% left", 1), false},
		{49, 10, 1, "\n\n• Working (1m 17s • esc to interrupt) · 2 backgr…\n  └ Tip: Use /btw as an alternative to /side.\n\n\n" + shortCodexBox, true},
		{49, 9, 1, "• Working (1m 15s • esc to interrupt) · 1 backgr…\n\n• Messages to be submitted after next tool call\n  (press esc to interrupt and send immediately)\n\n" + shortCodexBox, true},
		{50, 9, 1, "\n• Working (25m 40s • esc to interrupt) · 1 backgr…\n  └ Tip: Type $ to mention a skill inline.\n\n\n" + shortCodexBox, true},
		{49, 9, 1, "\n\n• Working (23m 14s • esc to interrupt) · 1 backg…\n\n\n" + shortCodexBox, true},
		{49, 10, 2, reconnect, false},
		{49, 8, 1, "• Working (6m 14s • esc to interrupt) · 2 backgr…\n\n• Messages to be submitted after next tool call\n\n" + shortCodexBox, true},
	} {
		for range tc.count {
			t.Run(fmt.Sprintf("%dx%d", tc.cols, tc.rows), func(t *testing.T) {
				if len(rowsOf(tc.after)) != tc.rows {
					t.Fatal("capture height changed")
				}
				before, draft, want := shortCodexIdle, "\n\n"+shortCodexEcho, DeliveryDelivered
				if tc.working {
					row, _, _ := strings.Cut(strings.TrimLeft(tc.after, "\n"), "\n")
					before, draft, want = row+"\n\n\n"+shortCodexBox, row+"\n\n\n"+shortCodexEcho, DeliverySteered
				}
				codexSubmission{tc.cols, tc.rows, before, draft, tc.after, "send", shortCodexMsg, want, 1, nil}.check(t)
			})
		}
	}
}

func TestCodexShortSendStateChange(t *testing.T) {
	const body = shortCodexMsg + "\nUse the last two rows.\nStop there."
	const four = "› Read the example and report\n  only the result.\n  Use the last two rows.\n  Stop there."
	const crowded = "\n" + four + "\n\n  status\n  shortcuts"
	const working = "• Working (7s • esc to interrupt)\n\n" + four + "\n\n  tab to queue message"
	const five = "• Working (0s • esc to interrupt)\n\n\n" + four + "\n  Thank you.\n\n  tab to queue message"
	const scrolled = "\n› First visible line                            ↑\n  Read the example and report\n  only the result.\n  Use the last two rows.\n  Stop there.\n  Thank you.\n"
	const long = "This beginning is hidden. First visible line\n" + body + "\nThank you."
	for name, tc := range map[string]codexSubmission{
		"crowded":             {49, 8, shortCodexBusy, crowded, shortCodexBusy, "send", body, DeliverySteered, 1, nil},
		"began":               {49, 10, shortCodexIdle, five, shortCodexFresh, "send", body + "\nThank you.", DeliverySteered, 1, nil},
		"began with key":      {49, 10, shortCodexIdle, five, shortCodexFresh, "send", body + "\nThank you.", DeliveryUnconfirmed, 0, func(p *Pane, c *pkinFake) { c.pasted = p.noteOperatorKey }},
		"ended":               {49, 12, shortCodexBusy, "• Finished the previous request\n\n" + crowded, shortCodexFresh, "send", body, DeliveryDelivered, 1, nil},
		"after":               {49, 8, shortCodexIdle, working, shortCodexBusy, "send_after", body, DeliverySteered, 1, nil},
		"after idle":          {49, 8, shortCodexIdle, crowded, shortCodexFresh, "send_after", body, DeliveryDelivered, 1, nil},
		"changed after Enter": {49, 8, shortCodexIdle, crowded, working, "send", body, DeliveryHeld, 1, nil},
		"retry without turn":  {49, 8, shortCodexIdle, crowded, shortCodexFresh, "send", body, DeliveryHeld, 2, func(_ *Pane, c *pkinFake) { c.takes = func(n int) bool { return n == 2 } }},
		"left":                {49, 8, shortCodexIdle, crowded, "", "send", body, DeliveryHeld, 2, func(_ *Pane, c *pkinFake) { c.takes = func(int) bool { return false } }},
		"scrolled":            {49, 8, shortCodexBusy, scrolled, "› This beginning is hidden. …\n" + shortCodexBusy[1:], "send", long, DeliverySteered, 1, nil},
	} {
		t.Run(name, tc.check)
	}
}

func TestCodexShortSendNeedsProof(t *testing.T) {
	for _, scenario := range []string{"older", "key", "one sample", "no timer", "no box", "empty screen", "dialog", "latched", "partial timer", "slash", "different turn", "other draft", "timer reset", "scrolled echo"} {
		t.Run(scenario, func(t *testing.T) {
			tc := codexSubmission{49, 10, shortCodexIdle, "\n\n" + shortCodexEcho, shortCodexFresh, "send", shortCodexMsg, DeliveryHeld, 1, nil}
			switch scenario {
			case "older":
				tc.after = shortCodexBusy
			case "key":
				tc.want = DeliveryUnconfirmed // a person typed: initech is out
				tc.setup = func(p *Pane, c *pkinFake) { c.key = func(string) { p.noteOperatorKey() } }
			case "one sample":
				tc.setup = func(_ *Pane, c *pkinFake) {
					c.takes = func(int) bool {
						time.AfterFunc(composerEchoPoll+composerEchoPoll/2, func() { c.paint(shortCodexIdle) })
						return true
					}
				}
			case "no timer":
				tc.after = shortCodexIdle
			case "no box":
				tc.after = "• Working (0s • esc to interrupt)"
			case "empty screen":
				tc.after = ""
			case "dialog":
				tc.after += "\n  enter continue · esc back"
			case "latched":
				tc.setup = func(p *Pane, c *pkinFake) { c.key = func(string) { p.latchDialogOpen("approval") } }
			case "partial timer":
				tc.after = strings.Replace(tc.after, "Working (0s • esc to interrupt)", "Reviewing output (0…", 1)
			case "slash":
				tc.body, tc.draft = "/clear", "\n› /clear\n\n  status"
			case "different turn":
				tc.after = "› A different visible message\n" + tc.after
			case "other draft":
				tc.after = strings.Replace(tc.after, codexHint, "something else", 1)
			case "timer reset":
				tc.before = shortCodexBusy
				tc.draft = strings.Replace(tc.before, shortCodexBox, shortCodexEcho, 1)
			case "scrolled echo":
				tc.body = "Hidden part of the message. " + tc.body
				tc.draft = fmt.Sprintf("\n› %-46s↑\n  only the result.\n\n  status", "Read the example and report")
			}
			tc.check(t)
		})
	}
}

func TestCodexShortSendAfterRelease(t *testing.T) {
	for _, hold := range []string{"working", "do not disturb"} {
		t.Run(hold, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, c, events := narrowRig(t, "codex", shortCodexBusy, 49)
				if hold == "do not disturb" {
					p.startDND()
				}
				p.receipts = newReceiptBook()
				v := sendAfterFixture(t, app, p, shortCodexMsg)
				_, id := SplitReceipt(v.Data)
				if wire, _, _ := c.stream(); v.Delivery != DeliveryHeld || id == "" || wire != "" {
					t.Fatalf("expected a hold before paste: %+v, PTY %q", v, wire)
				}
				c.paint(shortCodexIdle)
				// The seat reads busy only during the released paste.
				c.shows = strings.Replace(shortCodexBusy, shortCodexBox, shortCodexEcho, 1)
				c.after = "› " + strings.ReplaceAll(shortCodexMsg, "\n", "\n  ") + "\n" + shortCodexIdle
				if hold == "do not disturb" {
					// Wait for drain completion. synctest.Wait alone can
					// return while the drain is between two screen reads.
					done := make(chan struct{})
					p.safeGo = func(run func()) {
						go func() { defer close(done); run() }()
					}
					p.endDND(time.Now())
					<-done
				} else {
					p.drainAgentQueue()
				}
				synctest.Wait()
				wire := string(bracketedBody(shortCodexMsg)) + "\r"
				if got, _, _ := c.stream(); got != wire || c.enters.Load() != 1 {
					t.Fatalf("release must submit exactly once, PTY %q", got)
				}
				if receipt := p.book().state(p.name, id); receipt.State != ReceiptTyped {
					t.Fatalf("release receipt: %+v", receipt)
				}
				report := ""
				for len(events) > 0 {
					if ev := <-events; ev.ToSender != "" {
						report += ev.ToSender
					}
				}
				if report != "delivered to "+p.name {
					t.Errorf("release report %q", report)
				}
				const next = "Check the next example."
				c.shows = strings.Replace(shortCodexIdle, codexHint, next, 1)
				c.after = "› " + next + "\n" + shortCodexIdle
				v = narrowSend(t, app, p, "send", next)
				if got, _, _ := c.stream(); v.Delivery != DeliveryDelivered || got != wire+string(bracketedBody(next))+"\r" {
					t.Fatalf("following send: %+v, PTY %q", v, got)
				}
			})
		})
	}
}

func TestCodexShortSendWithoutHeightLimit(t *testing.T) {
	const status = "◦ Reviewing (0s • esc…\n\n\n" + shortCodexBox
	codexSubmission{32, 8, shortCodexIdle, "\n\n" + shortCodexEcho, status, "send", shortCodexMsg, DeliveryDelivered, 1, nil}.check(t)
	codexSubmission{80, 40, shortCodexIdle, "\n\n" + shortCodexEcho, strings.Repeat("  log output\n", 33) + status, "send", shortCodexMsg, DeliveryDelivered, 1, nil}.check(t)
}

// The custom footer can replace the default one without changing proof.
// The eight-row capture has a changing heading, indented detail and two
// footer rows. Keep those boundaries when the tile gains one or two rows.
func TestCodexShortSendCustomFooter(t *testing.T) {
	const status = "• Reviewing the example (9m 28s • esc to interrupt)\n  └ Tip: Use /title to choose a window name.\n\n\n"
	const footer = "  ⎇ main │ Model 1.0 xhigh │ 25% │ 35% ┃▓▓▓░░░░░░\n  ← for agents · ? for shortcuts                                        ⚠ 2 warnings · f2 to view"
	// At seven rows even the detail disappears. A four-row paste
	// displaces the timed row until Codex clears the input.
	t.Run("7 rows crowded", func(t *testing.T) {
		const body = "Read the first row.\nRead the next row.\nCompare both totals.\nReport the result."
		const draft = "\n› Read the first row.\n  Read the next row.\n  Compare both totals.\n  Report the result.\n\n  status"
		const before = "• Working (7s • esc to interrupt)\n\n\n› " + codexHint + "\n\n" + footer
		codexSubmission{99, 7, before, draft, before, "send", body, DeliverySteered, 1, nil}.check(t)
	})
	for _, height := range []int{8, 9, 10} {
		t.Run(fmt.Sprintf("%d rows", height), func(t *testing.T) {
			before := strings.Repeat("\n", height-8) + status + "› " + codexHint + "\n\n" + footer
			draft := status + shortCodexEcho
			codexSubmission{99, height, before, draft, before, "send", shortCodexMsg, DeliverySteered, 1, nil}.check(t)
		})
	}
}

// A watch goes through the queue even when it has no human sender. The
// three-row notification displaced the previous status on a 66x8 screen.
// The task became visible after paste, before the drain could press Enter.
func TestCodexShortSendWatch(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const status = "• Working (40m 48s • esc to interrupt) · 1 background terminal ru…\n\n"
		const why = "Check the report and review the result before sharing the summary with the team."
		w := watch.Watch{ID: "w1", State: watch.Fired, Why: why, Detail: "its deadline came"}
		body := watchLineText(w)
		_, p, child, _ := narrowRig(t, "codex", shortCodexIdle, 66)
		p.emu.Resize(66, 8)
		child.paint(shortCodexIdle)
		p.receipts = newReceiptBook()
		child.shows = status + "› [from initech, watch w1] FIRED: Check the report and review the\n" +
			"  result before sharing the summary with the team.\n" +
			"  (its deadline came)\n\n  main · Model · Context 22% used · weekly 63% left\n  tab to queue message"
		child.after = status + "\n\n" + shortCodexBox
		m := QueuedMessage{Message: made(Message{Text: body, Enter: true, From: initechSender, WatchIDs: []string{w.ID}}), HeldForAgent: true}
		refusal, id := p.enqueueReceipt(m, sendAgainWhenResumes)
		if refusal != "" || id == "" {
			t.Fatalf("watch hold: %q, receipt %q", refusal, id)
		}
		p.drainAgentQueue()
		synctest.Wait()
		got, _, _ := child.stream()
		r := p.book().state(p.name, id)
		if got != string(bracketedBody(body))+"\r" || r.State != ReceiptTyped || p.QueueLen() != 0 {
			t.Fatalf("watch sent %d Enters, receipt %s, held %d, PTY %q", child.enters.Load(), r.State, p.QueueLen(), got)
		}
	})
}

// The scrolled broadcast showed six rows of its suffix and no status.
// Only the matching visible user turn can confirm this partial echo.
func TestCodexShortSendScrolledBroadcast(t *testing.T) {
	rows := []string{"Check the latest report before continuing.",
		"Read the current entries in the shared file.",
		"Find any entries with a missing category.",
		"Summarize the results by category and flag",
		"entries that require further review in the",
		"final paragraph."}
	const start = "Review the sample report. "
	tail := strings.Join(rows, " ")
	body := start + strings.Repeat("x", 330-len(start)-len(tail)-1) + " " + tail
	draft := fmt.Sprintf("\n› %-47s↑\n  %s\n", rows[0], strings.Join(rows[1:], "\n  "))
	turn := "› " + strings.TrimSpace(start) + "…\n" + shortCodexBusy[1:]
	codexSubmission{50, 8, shortCodexBusy, draft, turn, "send", body, DeliverySteered, 1, nil}.check(t)
}

// A task ends during paste in a 29x7 pane. A five-row draft can cover
// every activity cue. The saved screen only establishes the suffix, so
// the Enter and the evidence of acceptance are separate assertions.
func TestCodexShortSendTaskEndsDuringPaste(t *testing.T) {
	const footer = "  ⎇ main │ Model │ 25%…\n  ← for agents"
	const box = "› " + codexHint + "\n\n" + footer
	const before = "• Working (42s • esc to int…\n\n\n" + box
	const after = "• Working (0s • esc to inte…\n\n\n" + box
	t.Run("idle visible", func(t *testing.T) {
		const echo = "• Done.\n\n› Read the report and\n  check each item.\n\n" + footer
		codexSubmission{29, 7, before, echo, after, "send", "Read the report and check each item.", DeliveryDelivered, 1, nil}.check(t)
	})
	t.Run("idle hidden by scrolled draft", func(t *testing.T) {
		const echo = "\n› validate each item against↑\n  your final calculation\n  check the totals and list\n  items in each section now\n  mark these as closed\n"
		const msg = "Read the report first and validate each item against your final calculation check the totals and list items in each section now mark these as closed"
		codexSubmission{29, 7, before, echo, after, "send", msg, DeliveryHeld, 1, nil}.check(t)
	})
}
