package tui

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
)

// Grok's scroll thumb can end inside a row and is then drawn as a part of a
// block. MEASURED, Grok Build 1.0.116 at 80 columns. The text is made up.
func grokScrolledBox(edge string, thumbFrom, rows int) (screen, body string) {
	var lines []string
	for i := range 40 {
		lines = append(lines, fmt.Sprintf("Mend the fence behind shed number %d and paint", 100+i))
	}
	body = strings.Join(lines, " ")
	var b strings.Builder
	b.WriteString("  ╭" + strings.Repeat("─", 60) + "╮\n")
	for i, line := range lines[40-rows:] {
		thumb, prompt := " ", " "
		if i == thumbFrom {
			thumb = edge
		} else if i > thumbFrom {
			thumb = "█"
		}
		if i == 0 {
			prompt = "❯"
		}
		fmt.Fprintf(&b, "  │ %s %-55s%s │\n", prompt, line, thumb)
	}
	b.WriteString("  ╰" + strings.Repeat("─", 40) + " Model · auto-review ─╯\n\n  Shift+Tab:mode")
	return b.String(), body
}

func TestGrokScrollThumb_APartOfABlockIsNotText(t *testing.T) {
	for _, edge := range []string{"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█", "▀", "▔"} {
		for name, at := range map[string][2]int{"inside the box": {4, 12}, "alone on the last row": {1, 2}} {
			t.Run(edge+" "+name, func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					screen, body := grokScrolledBox(edge, at[0], at[1])
					idle := newBoxSeat(t, "grok").render()
					app, p, child := grokRig(t, idle)
					child.shows, child.after = screen, idle
					v := v69Send(t, app, p.name, body, true)
					synctest.Wait()
					if v.Delivery != DeliveryDelivered || child.enters.Load() != 1 {
						t.Fatalf("got %+v with %d Enters", v, child.enters.Load())
					}
				})
			})
		}
	}
}

// Only the thumb's own cell is taken away: the same glyph in the text stays,
// and a text that ends differently is not ours.
func TestGrokScrollThumb_ForeignTextGetsNoEnter(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		screen, body := grokScrolledBox("▁", 4, 12)
		idle := newBoxSeat(t, "grok").render()
		app, p, child := grokRig(t, idle)
		child.shows, child.after = strings.Replace(screen, "number 139 and paint", "number 139 and burn ", 1), idle
		v := v69Send(t, app, p.name, body, true)
		if v.Delivery != DeliveryHeld || child.enters.Load() != 0 {
			t.Fatalf("got %+v with %d Enters", v, child.enters.Load())
		}
	})
}
