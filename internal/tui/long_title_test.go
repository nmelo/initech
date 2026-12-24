package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/mattn/go-runewidth"
)

// titledBox is Claude's input box with a long session title, in the shapes
// measured on Claude Code 2.1.357. The title is made up.
func titledBox(cols int, title, input string) string {
	cut := func(row string) string { // the footer too ends at the pane's edge
		r := []rune(row)
		return string(r[:min(cols, len(r))])
	}
	var top string
	if n := len([]rune(title)); n+3 < cols {
		top = strings.Repeat("─", cols-n-3) + " " + title + " ─"
	} else { // cut, so that the line is as wide as the lower border
		top = " " + string([]rune(title)[:cols-4]) + "… ─"
	}
	return strings.Join([]string{top, "❯\u00a0" + input, strings.Repeat("─", cols), "  Model │ 5% │ 40%", cut("  ⏵⏵ auto mode on (shift+tab to cycle)")}, "\n")
}

const longTitle = "Mend the fence behind the shed and write down which boards are gone, then tell the foreman which of the three rows you would mend first, and why you think that it is so"

func TestLongTitle_TheBoxIsFoundAtEveryWidth(t *testing.T) {
	for _, cols := range []int{34, 51, 80, 200} {
		for _, input := range []string{"", "Paint it green"} {
			screen := strings.Split("⏺ Done.\n\n"+titledBox(cols, longTitle, input), "\n")
			top, bottom, ok := composerFrame(screen, cols)
			if !ok || top != 2 || bottom != 4 {
				t.Errorf("%d columns, input %q: top %d bottom %d found %v", cols, input, top, bottom, ok)
			}
			// At its prompt, whatever stands in the box: no dialog is up.
			if !screenShowsIdleComposer(screen) {
				t.Errorf("%d columns, input %q: not at its prompt", cols, input)
			}
		}
	}
}

// The message goes in, once, and is answered so.
func TestLongTitle_AMessageGoesIn(t *testing.T) {
	const body = "Paint the gate green and oil its hinges"
	for _, cols := range []int{34, 51, 80, 200} {
		for name, shown := range map[string]string{"shown": body, "folded": "[Pasted text #1 +39 lines]"} {
			if cols == 34 && name == "shown" {
				shown = "Paint the gate green and oil its\n  hinges" // Claude wraps it
			}
			t.Run(fmt.Sprintf("%d %s", cols, name), func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					text := body
					if name == "folded" {
						text = strings.TrimSuffix(strings.Repeat("Mend the fence behind the shed\n", 40), "\n")
					}
					f := &pkinFake{takes: func(int) bool { return true }, screen: func(box string) string {
						return "\x1b[2J\x1b[H" + strings.ReplaceAll("⏺ Done.\n\n"+titledBox(cols, longTitle, box), "\n", "\r\n")
					}}
					f.shows = shown
					p, _ := pkinSendRigSized(t, f, cols, 24)
					f.paint("")
					v := pkinSend(p, text)
					synctest.Wait()
					if v.Outcome != DeliveryDelivered || f.enters.Load() != 1 {
						t.Fatalf("answer %+v, %d Enters", v, f.enters.Load())
					}
				})
			})
		}
	}
}

// Nothing less than the whole box counts.
func TestLongTitle_WhatIsNoBox(t *testing.T) {
	box := strings.Split(titledBox(80, longTitle, ""), "\n")
	indent := func(rows []string) []string {
		var out []string
		for _, r := range rows {
			out = append(out, "  "+r)
		}
		return out
	}
	for name, rows := range map[string][]string{
		"quoted in a reply":            append([]string{"⏺ It looked like this:"}, append(indent(box), "", "  and nothing else.")...),
		"quoted after the reply's dot": append([]string{"⏺" + box[0]}, indent(box[1:])...),
		"no prompt under the title":    {box[0], "  some text", box[2], box[3]},
		"no footer":                    {"⏺ Done.", box[0], box[1], box[2]},
		"a narrower lower border":      {"⏺ Done.", box[0], box[1], box[2][:len(box[2])-3*8], box[3]},
		"a sentence that is cut":       {"⏺ Done.", " Mend the fence…", box[1], box[2], box[3]},
	} {
		if top, bottom, ok := composerFrame(rows, 80); ok {
			t.Errorf("%s: taken for a box, rows %d to %d", name, top, bottom)
		}
	}
	// A quoted box above the live one: the live one is found.
	live := append(append([]string{"⏺ It looked like this:"}, indent(box)...), box...)
	if top, _, ok := composerFrame(live, 80); !ok || top != len(live)-len(box) {
		t.Errorf("under a quotation: top %d, found %v", top, ok)
	}
}

// A wide character takes two columns. Its second one is a space in the rows of
// the status read and left out in the rows of a message; Claude cuts the title
// by columns. The machine's language changes nothing.
func TestLongTitle_WithWideCharactersInEveryLocale(t *testing.T) {
	old := runewidth.DefaultCondition.EastAsianWidth
	t.Cleanup(func() { runewidth.DefaultCondition.EastAsianWidth = old })
	for name, title := range map[string]string{
		"English":  longTitle,
		"Japanese": strings.Repeat("日本の庭 fence ", 20),
		"an emoji": "🙂 " + longTitle,
		"a sign":   "⚠️ ❤️ " + longTitle, // two columns each, by a variation sign
	} {
		for _, cols := range []int{34, 51, 80} {
			runewidth.DefaultCondition.EastAsianWidth = false
			cut := title
			for ansi.StringWidth(cut) > cols-4 {
				r := []rune(cut)
				cut = string(r[:len(r)-1])
			}
			if ansi.StringWidth(cut) < cols-4 { // a wide one did not fit
				cut += "x"
			}
			screen := strings.Split(titledBox(cols, longTitle, "Paint it green"), "\n")
			screen[0] = " " + cut + "… ─"
			emu := vt.NewEmulator(cols, 12)
			emu.Write([]byte("⏺ Done.\r\n\r\n" + strings.Join(screen, "\r\n")))
			for _, eastAsian := range []bool{false, true} {
				runewidth.DefaultCondition.EastAsianWidth = eastAsian
				for _, message := range []bool{false, true} {
					rows := copyScreenRows(emu, message)
					if top, bottom, ok := composerFrame(rows, cols); !ok || top != 2 || bottom != 4 {
						t.Errorf("%s at %d, message rows %v, East Asian locale %v: top %d bottom %d found %v in %q",
							name, cols, message, eastAsian, top, bottom, ok, rows[2])
					}
				}
			}
		}
	}
}

// A newer box that is not whole yet makes the one above it history, also when a
// long title stands in its top line. A plain line above a prompt mark does not.
func TestLongTitle_ANewerUnfinishedBoxMakesTheOlderHistory(t *testing.T) {
	for _, cols := range []int{34, 80} {
		older := append(make([]string, 20), strings.Split(titledBox(cols, longTitle, "Paint it green"), "\n")...)
		newer := strings.Split(titledBox(cols, longTitle, "Oil the hinges"), "\n")[:2]
		if d := claudeDraft(textFrame(append(slices.Clone(older), newer...), cols)); d != nil {
			t.Errorf("%d columns: the older box is still read as %q", cols, *d)
		}
		plain := append(slices.Clone(older), "  the title of a list …", newer[1])
		if d := claudeDraft(textFrame(plain, cols)); d == nil || *d != "Paint it green" {
			t.Errorf("%d columns: a plain line hides the box: %v", cols, d)
		}
	}
}
