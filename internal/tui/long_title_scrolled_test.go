package tui

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
)

// scrolledTitledBox is Claude's input box with a long session title and a text
// taller than the box, as measured on Claude Code 2.1.357 at 34 and 80 columns:
// the rows above are counted in the top line, beside the cut title, and no row
// has the prompt sign. shown is the end of the text, one entry a row.
func scrolledTitledBox(cols, above int, shown []string) string {
	head := fmt.Sprintf("─── ↑ %d more  ", above)
	top := head + string([]rune(longTitle)[:cols-len([]rune(head))-3]) + "… ─"
	rows := []string{top}
	for _, r := range shown {
		rows = append(rows, "  "+r)
	}
	footer := "  ⏵⏵ auto mode on (shift+tab to cycle)"
	return strings.Join(append(rows, strings.Repeat("─", cols), "  Model │ 5% │ 40%", string([]rune(footer)[:min(cols, len([]rune(footer)))])), "\n")
}

// wrapped is text as Claude wraps it in a box cols wide: at spaces.
func wrapped(text string, cols int) []string {
	var rows []string
	row := ""
	for _, w := range strings.Fields(text) {
		if row != "" && len(row)+1+len(w) > cols-4 {
			rows, row = append(rows, row), ""
		}
		if row != "" {
			row += " "
		}
		row += w
	}
	return append(rows, row)
}

func sixHundred() string {
	var b strings.Builder
	b.WriteString("Paint the gate green and oil its hinges.")
	for i := 1; b.Len() < 600; i++ {
		fmt.Fprintf(&b, " Count the boards of row %d and write them down.", i)
	}
	return b.String()
}

// lastRows is the scrolled box over the end of text.
func lastRows(cols int, text string) string {
	rows := wrapped(text, cols)
	return scrolledTitledBox(cols, len(rows)-5, rows[len(rows)-5:])
}

func TestLongTitleScrolled_TheBoxIsFound(t *testing.T) {
	for _, cols := range []int{34, 80} {
		screen := strings.Split("⏺ Done.\n\n"+lastRows(cols, sixHundred()), "\n")
		if top, bottom, ok := composerFrame(screen, cols); !ok || top != 2 || bottom != 8 {
			t.Errorf("%d columns: top %d bottom %d found %v", cols, top, bottom, ok)
		}
		if text, scrolled := submitBox(screen); !scrolled || !strings.HasSuffix(stripSpace(sixHundred()), stripSpace(text)) {
			t.Errorf("%d columns: scrolled %v, text %q", cols, scrolled, text)
		}
		// In a tall pane the box is below its full height, and only its mark says
		// that text is hidden.
		for _, above := range []int{0, 40} {
			tall := append(make([]string, above), screen...)
			if d := claudeDraft(textFrame(tall, cols)); d != nil {
				t.Errorf("%d columns, %d rows: a scrolled box gave the draft %q, want not known", cols, len(tall), *d)
			}
		}
	}
}

// A message long enough to scroll the box goes in, once.
func TestLongTitleScrolled_AMessageGoesIn(t *testing.T) {
	for _, cols := range []int{34, 80} {
		t.Run(fmt.Sprint(cols), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{takes: func(int) bool { return true }}
				f.shows = "scrolled"
				f.screen = func(box string) string {
					draw := titledBox(cols, longTitle, box)
					if box == "scrolled" {
						draw = lastRows(cols, sixHundred())
					}
					return "\x1b[2J\x1b[H" + strings.ReplaceAll("⏺ Done.\n\n"+draw, "\n", "\r\n")
				}
				p, _ := pkinSendRigSized(t, f, cols, 24)
				f.paint("")
				v := pkinSend(p, sixHundred())
				synctest.Wait()
				if v.Outcome != DeliveryDelivered || f.enters.Load() != 1 {
					t.Fatalf("answer %+v, %d Enters", v, f.enters.Load())
				}
			})
		})
	}
}

// Somebody else's long text in the same box never gets our Enter.
func TestLongTitleScrolled_APersonsTextGetsNoEnter(t *testing.T) {
	theirs := strings.ReplaceAll(sixHundred(), "boards", "stones")
	for _, cols := range []int{34, 80} {
		t.Run(fmt.Sprint(cols), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{takes: func(int) bool { return true }, shows: "theirs"}
				f.screen = func(string) string {
					return "\x1b[2J\x1b[H" + strings.ReplaceAll("⏺ Done.\n\n"+lastRows(cols, theirs), "\n", "\r\n")
				}
				p, _ := pkinSendRigSized(t, f, cols, 24)
				f.paint("theirs")
				v := pkinSend(p, sixHundred())
				synctest.Wait()
				if v.Outcome == DeliveryDelivered || f.enters.Load() != 0 {
					t.Fatalf("answer %+v, %d Enters", v, f.enters.Load())
				}
			})
		})
	}
}

// Nothing less than the whole box counts, and no quoted one.
func TestLongTitleScrolled_WhatIsNoBox(t *testing.T) {
	box := strings.Split(lastRows(80, sixHundred()), "\n")
	change := func(f func(rows []string) []string) []string { return f(append([]string(nil), box...)) }
	for name, rows := range map[string][]string{
		"quoted in a reply": change(func(r []string) []string {
			for i := range r {
				r[i] = "  " + r[i]
			}
			return append(r, "  and nothing else.")
		}),
		"no lower rule":         change(func(r []string) []string { return append(r[:6], r[7:]...) }),
		"a shorter lower rule":  change(func(r []string) []string { r[6] = strings.Repeat("─", 60); return r }),
		"nothing below the box": change(func(r []string) []string { return r[:7] }),
		"no text in it":         change(func(r []string) []string { return append(r[:1], r[6:]...) }),
		"no number":             change(func(r []string) []string { r[0] = strings.Replace(r[0], "↑ ", "↑ x", 1); return r }),
	} {
		if isScrolledTop(rows, 0) {
			t.Errorf("%s: taken for the top of a scrolled box", name)
		}
	}
	if !isScrolledTop(box, 0) {
		t.Error("the whole box itself is not found")
	}
}
