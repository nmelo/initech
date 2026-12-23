package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const firstEnterBody = "Please review the following items. " +
	"Monday Tuesday Wednesday Thursday Friday Saturday Sunday. " +
	"Repeat the last line after reading the list."

func firstEnterScroll(width int) string {
	return "─── ↑ 3 more " + strings.Repeat("─", width-13) +
		"\r\nRepeat the last line\r\nafter reading the list."
}

func narrowFirstEnterScreen(box string) string {
	return "\x1b[2J\x1b[H\r\n" + strings.Repeat("─", 32) + "\r\n" + box + "\r\n" + strings.Repeat("─", 32)
}

// Count the actual keys at the child, including when the CLI cannot
// confirm what happened after the first Enter.
func checkFirstEnter(t *testing.T, p *Pane, f *pkinFake, want int) {
	t.Helper()
	v := pkinSend(p, f.body)
	synctest.Wait()
	all, _, _ := f.stream()
	if got := int(f.enters.Load()); got != want || strings.Count(all, f.body) != 1 {
		t.Fatalf("got %d Enters, want %d, writes %q, verdict %+v", got, want, all, v)
	}
	// With the Enter out it can be held only because its end was not seen.
	if b := standing(p); want == 1 && v.Receipt != "" && (b == nil || !b.seen || b.enters != 1) {
		t.Fatalf("ordinary send held before its Enter: %+v, record %+v", v, b)
	}
}

// The echo was whole before the paste delay. The border can repaint
// during that delay, but an edit inside the box must still stop Enter.
func TestWithheldBorderRepaint(t *testing.T) {
	for _, tc := range []struct {
		name, edit string
		want       int
	}{
		{"Outside", "", 1},
		{"Draft", "\x1b[38;1H❯ " + nma5Body + " DRAFT", 0},
		{"NewRow", "\x1b[39;1H\x1b[2K  DRAFT", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: nma5Body, after: "❯ ", takes: func(int) bool { return true }, screen: s1kdScreen}
				p, _ := pkinSendRig(t, f)
				s1kdStream(t, p, func(k int) {
					p.emu.Write([]byte(fmt.Sprintf("\x1b[39;1H\x1b[2K%s %d%s", s1kdRule, k, tc.edit)))
				})
				checkFirstEnter(t, p, f, tc.want)
			})
		})
	}
}

func TestWithheldHalfPoll(t *testing.T) {
	for _, tc := range []struct {
		name, after string
		want        int
	}{
		{"Open", "", 1},
		{"ChangingBorder", "\r\n" + s1kdRule + " 2\r\n  Working", 1},
		{"Draft", " DRAFT", 0},
		{"Continuation", "\r\n  DRAFT\r\n" + s1kdRule + " 2", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: nma5Body, after: "❯ ", takes: func(int) bool { return true }}
				p, _ := pkinSendRig(t, f)
				f.screen = func(box string) string {
					return "\x1b[2J\x1b[H" + s1kdRule + "\r\n" + box + tc.after
				}
				start := time.Now()
				checkFirstEnter(t, p, f, tc.want)
				_, _, enter := f.stream()
				if tc.want == 1 && enter.Sub(start) < composerEchoWindow {
					t.Fatal("accepted an incomplete frame before the echo window ended")
				}
			})
		})
	}
}

func TestWithheldFrameBeforePrompt(t *testing.T) {
	const quote = "The narrow capture of the box\r\n  shows ❯ Press up and then stops"
	for _, tc := range []struct {
		name, body, box, label, footer string
		width, want                    int
	}{
		{"Quote", "The narrow capture of the box shows ❯ Press up and then stops", quote, "", "", 49, 1},
		{"Draft", "The narrow capture of the box shows ❯ Press up and then stops", "DRAFT " + quote, "", "", 49, 0},
		{"Label", "Reply with just BLUE.", "Reply with just BLUE.", "────── my-long-session ─", "", 24, 1},
		{"Footer", "Reply with just BLUE.", "Reply with just BLUE.", "", "\r\n  ❯ main │ Haiku", 49, 1},
		{"FooterDivider", "Reply with just BLUE.", "Reply with just BLUE.", "", "\r\n" + strings.Repeat("─", 49), 49, 1},
		{"ShortDivider", "Reply with just BLUE.", "Reply with just BLUE.", "", "\r\n  ────────────────", 49, 1},
		{"LabelledDivider", "Reply with just BLUE.", "Reply with just BLUE.", "", "\r\n  ──────────── usage ─", 49, 1},
		{"Dashes", "Read the first part\n────────────\nand the second part", "Read the first part\r\n────────────\r\nand the second part", "", "", 49, 1},
	} {
		for _, late := range []bool{false, true} {
			if tc.name == "Dashes" && !late {
				// A divider inside the paste also affects confirmation
				// after Enter. This case covers the withheld Enter only.
				continue
			}
			t.Run(fmt.Sprintf("%s/late=%t", tc.name, late), func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					rule := strings.Repeat("─", tc.width)
					top := tc.label
					if top == "" {
						top = rule
					}
					f := &pkinFake{body: tc.body, shows: "❯ " + tc.box, after: "❯ ", takes: func(int) bool { return true }}
					f.screen = func(box string) string {
						return "\x1b[2J\x1b[H\r\n" + top + "\r\n" + box + "\r\n" + rule + tc.footer
					}
					p, _ := pkinSendRigSized(t, f, tc.width, 15)
					if !late {
						checkFirstEnter(t, p, f, tc.want)
						return
					}
					f.shows = "❯ "
					checkFirstEnter(t, p, f, 0)
					f.paint("❯ " + tc.box)
					lookAtBox(p, 2)
					synctest.Wait()
					if got := int(f.enters.Load()); got != tc.want {
						t.Fatalf("got %d late Enters, want %d", got, tc.want)
					}
				})
			})
		}
	}
}

func TestWithheldFirstEnter(t *testing.T) {
	const ordinary = "Reply with just RAVEN."
	const footer = "\r\n  Haiku 5.5 │ 4% │ shortcuts"
	for _, tc := range []struct {
		name, before, body, echo string
		footer                   string
	}{
		{"Empty", "", firstEnterBody, firstEnterScroll(49), ""},
		{"ShortOverHint", queuedMessagesHint, "OK", "❯ OK", ""},
		{"QueuedHint", queuedMessagesHint, firstEnterBody, firstEnterScroll(49), ""},
		{"Suggestion", `Try "write a test"`, firstEnterBody, firstEnterScroll(49), ""},
		{"NoFrame", "", ordinary, "❯ " + ordinary, footer},
		{"NoFrameWrapped", "", firstEnterBody, "❯ " + firstEnterBody, footer},
		{"NoFrameMultiRowFooter", "", firstEnterBody, "❯ " + firstEnterBody, footer + "\r\n  ⏵⏵ auto mode on\r\n  esc to interrupt"},
		{"NoFrameWrappedVisible", firstEnterBody[:47], firstEnterBody, "❯ " + firstEnterBody, footer},
		{"CombiningAccent", "", "Review the cafe\u0301 schedule.", "❯ Review the cafe schedule.", ""},
		{"ZeroWidthSpace", "", "Review the week\u200bly schedule.", "❯ Review the weekly schedule.", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: tc.body, shows: tc.echo, after: "❯ ", takes: func(int) bool { return true }}
				if tc.footer != "" {
					f.screen = func(box string) string {
						return "\x1b[2J\x1b[H" + box + tc.footer
					}
				}
				p, _ := pkinSendRigSized(t, f, 49, 15)
				f.paint("❯ " + tc.before)
				checkFirstEnter(t, p, f, 1)
			})
		})
	}
	for _, tc := range []struct{ name, hint string }{
		{"WrappedQueue", "Press up to edit queued\r\n  messages"},
		{"WrappedTry", "Try \"explain this\r\n  function in detail\""},
		{"ClippedTry", `Try "explain this function in…`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: firstEnterBody, shows: firstEnterScroll(32), screen: narrowFirstEnterScreen,
					after: "❯ ", takes: func(int) bool { return true }}
				p, _ := pkinSendRigSized(t, f, 32, 15)
				f.paint("❯ " + tc.hint)
				checkFirstEnter(t, p, f, 1)
			})
		})
	}
}

// The captured frame is the screen BEFORE the paste. The fake then
// repaints only the tail of the new message, as in a short busy tile.
func TestWithheldFirstEnterCorpus(t *testing.T) {
	for _, width := range []int{32, 40, 100} {
		name := fmt.Sprintf("haiku318_queued_midturn_w%d.txt", width)
		hint := queuedMessagesHint
		if width == 32 {
			name = "claude346/queued_w32.txt"
			hint = "Press up to edit queued messa…"
		}
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			rows := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: firstEnterBody, shows: firstEnterScroll(width), after: "❯ ", takes: func(int) bool { return true }}
				if width == 32 {
					f.screen = narrowFirstEnterScreen
				}
				p, _ := pkinSendRigSized(t, f, width, len(rows))
				paintRows(t, p, rows)
				if tail, ok := composerTail(p); !ok || tail != hint {
					t.Fatalf("expected the captured hint before typing, got %q", tail)
				}
				checkFirstEnter(t, p, f, 1)
			})
		})
	}
}
