package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// In the mode in which agy asks before it acts, its footer names no mode. A
// message goes in there as in the others, also when agy ignores the first Enter.
func TestAgyAsking_AMessageGoesIn(t *testing.T) {
	for _, ignores := range []int{0, 1} {
		sendBubble(t, func(t *testing.T) {
			s := newBoxSeat(t, "agy")
			s.set(func() { s.asking, s.ignores = true, ignores })
			v := s.send(boxNote)
			if ignores == 0 && v.Outcome != DeliveryDelivered {
				t.Errorf("answered %+v", v)
			}
			s.ticks(30 * time.Second)
			if s.got(boxNote) != 1 || s.p.boxText != nil || len(s.told()) != 0 {
				t.Fatalf("%d Enters ignored: in %d times", ignores, s.got(boxNote))
			}
		})
	}
}

// Every draft and every idle box we have captured, with the mode taken out of
// the footer, reads as the same box. Another last row does not.
func TestAgyAsking_TheFooterNamesNoMode(t *testing.T) {
	n := 0
	for _, name := range []string{"local-agy-1511-draft", "local-agy-1512-w32-draft", "local-agy-1512-w33-draft", "local-agy-1512-w40-draft", "local-agy-1530-w48-long", "local-agy-1530-w100-long", "local-agy-1511-idle", "local-agy-1512-w100-idle"} {
		shot := agentCapture(t, name)
		asking := strings.Replace(shot, "auto · ", "       ", 1)
		if asking == shot {
			t.Fatalf("%s has no mode to take out", name)
		}
		was, is := agyReader.read(rowsOf(shot)), agyReader.read(rowsOf(asking))
		if !was.box || !is.box || is.draft != was.draft || is.busy != was.busy || is.dialog {
			t.Errorf("%s: box %v draft %q, want %v %q", name, is.box, is.draft, was.box, was.draft)
		}
		n++
		for _, last := range []string{"Model · high", "  Yes, allow it · no", "   1. Allow · 2. Deny · esc", "   Gemini Carb…", "   y/n", "   Press a key · or wait for the next one"} {
			rows := rowsOf(strings.TrimRight(shot, "\n"))
			rows[len(rows)-1] = last
			if f := agyReader.read(rows); f.box {
				t.Errorf("%s: %q is taken for a footer", name, last)
			}
		}
		// Nor do other words that end where the box ends.
		for _, last := range []string{"1. Allow · 2. Deny · esc", "Gemini Carb…", "y/n", "Press a key", "enter to choose"} {
			rows := rowsOf(strings.TrimRight(shot, "\n"))
			rule := strings.TrimRight(rows[len(rows)-2], " ")
			if !agyRule(rule) {
				t.Fatalf("%s: no rule above the footer: %q", name, rule)
			}
			rows[len(rows)-1] = fmt.Sprintf("%*s", utf8.RuneCountInString(rule), last)
			if f := agyReader.read(rows); f.box {
				t.Errorf("%s: %q at the right edge is taken for a footer", name, last)
			}
		}
	}
	if n != 8 {
		t.Fatal(n)
	}
}

// The captured screen: our text stood there unsent, because the box under this
// footer was not known.
func TestAgyAsking_TheCapturedBox(t *testing.T) {
	f := agyReader.read(rowsOf(strings.TrimRight(agentCapture(t, "local-agy-163-asking-draft"), "\n")))
	if !f.box || f.busy || f.dialog || f.draft != "Reply ok only. idle-2" {
		t.Fatalf("%+v", f)
	}
}
