package tui

import (
	"strings"
	"testing"
	"testing/synctest"
)

// ini-rwci: agy scrolls a message taller than its box and shows "> ↑ 1 more
// lines" in place of the hidden rows. Measured on a product rig (3.3.0,
// 48 columns): the reader read that marker as the draft's first words, so
// the send never saw its own text, never pressed Enter, and answered
// unknown while the message sat typed in the box.

const rwciScrolled = "rig-agy-w48-scrolled-draft"

// rwciScrolledScreens is the capture, the message it shows (a hidden first
// line, then the visible rows), and the same screen with an empty box.
func rwciScrolledScreens(t *testing.T) (shows, body, idle string) {
	t.Helper()
	shows = agentCapture(t, rwciScrolled)
	rows := strings.Split(shows, "\n")
	if !strings.HasPrefix(rows[8], "> ↑ 1 more lines") || !agyRule(rows[7]) || !agyRule(rows[19]) {
		t.Fatalf("fixture shape changed:\n%s", shows)
	}
	var visible []string
	for _, r := range rows[9:19] {
		visible = append(visible, strings.TrimSpace(r))
	}
	body = "the first line of the message, scrolled out of the box " + strings.Join(visible, " ")
	idleRows := append(append(append([]string{}, rows[:8]...), ">"), rows[19:]...)
	return shows, body, strings.Join(idleRows, "\n")
}

// The reader: a scrolled box is our draft when its visible rows end our
// text; not when they end some other text, nor when nothing is hidden.
func TestAgyScrolledBox_IsReadAsTheDraftItEnds(t *testing.T) {
	shows, body, _ := rwciScrolledScreens(t)
	f := agyReader.read(strings.Split(shows, "\n"))
	if !f.box || f.busy || f.dialog || f.draft == "" {
		t.Fatalf("frame %+v, want an idle box holding a draft", f)
	}
	if !f.matchesDraft(body) {
		t.Errorf("the scrolled box did not match the message it shows")
	}
	other := strings.Replace(body, "xxx xxxxx xxxxx xxx xxxx xx xxxxx xxxxx", "xxx xxxxx xxxxx xxx xxxx xx xxxxx yyyyy", 1)
	if f.matchesDraft(other) {
		t.Errorf("the scrolled box matched a message with another ending")
	}
	visibleOnly := strings.TrimPrefix(body, "the first line of the message, scrolled out of the box ")
	if f.matchesDraft(visibleOnly) {
		t.Errorf("the scrolled box matched a message with nothing hidden above it")
	}
}

// AC2, red first: Enter not taken on a scrolled box says not submitted (red
// at base: unconfirmed, and no Enter was pressed at all).
func TestAgySendIntoAScrolledBox_EnterNotTaken_SaysNotSubmitted(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		shows, body, idle := rwciScrolledScreens(t)
		app, p, child, _ := narrowRig(t, "generic", idle, 48)
		child.shows = shows
		child.takes = func(int) bool { return false }
		v := narrowSend(t, app, p, "", body)
		synctest.Wait()
		if v.Delivery != DeliveryNotDelivered || child.enters.Load() != 1 {
			t.Fatalf("reply %+v, enters %d; want not delivered after one Enter", v, child.enters.Load())
		}
	})
}

// AC3: Enter taken (the box empties, the message shows as a user turn) is
// delivered.
func TestAgySendIntoAScrolledBox_EnterTaken_IsDelivered(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		shows, body, idle := rwciScrolledScreens(t)
		app, p, child, _ := narrowRig(t, "generic", idle, 48)
		rows := strings.Split(idle, "\n")
		child.shows = shows
		child.after = strings.Join(rows[:7], "\n") + "\n> " + body + "\n\n" + strings.Join(rows[7:], "\n")
		v := narrowSend(t, app, p, "", body)
		synctest.Wait()
		if v.Delivery != DeliveryDelivered || child.enters.Load() != 1 {
			t.Fatalf("reply %+v, enters %d; want delivered after one Enter", v, child.enters.Load())
		}
	})
}
