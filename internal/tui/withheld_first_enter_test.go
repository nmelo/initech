package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

const firstEnterBody = "Please review the following items. " +
	"Monday Tuesday Wednesday Thursday Friday Saturday Sunday. " +
	"Repeat the last line after reading the list."

func firstEnterScroll(width int) string {
	return "─── ↑ 3 more " + strings.Repeat("─", width-13) +
		"\r\nRepeat the last line\r\nafter reading the list."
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
	if want == 1 && v.Receipt != "" {
		t.Fatalf("ordinary send unexpectedly held: %+v", v)
	}
}

func TestWithheldFirstEnter(t *testing.T) {
	const ordinary = "Reply with just RAVEN."
	for _, tc := range []struct {
		name, before, body, echo string
		noFrame                  bool
	}{
		{"Empty", "", firstEnterBody, firstEnterScroll(49), false},
		{"ShortOverHint", queuedMessagesHint, "OK", "❯ OK", false},
		{"QueuedHint", queuedMessagesHint, firstEnterBody, firstEnterScroll(49), false},
		{"Suggestion", `Try "write a test"`, firstEnterBody, firstEnterScroll(49), false},
		{"NoFrame", "", ordinary, "❯ " + ordinary, true},
		{"CombiningAccent", "", "Review the cafe\u0301 schedule.", "❯ Review the cafe schedule.", false},
		{"ZeroWidthSpace", "", "Review the week\u200bly schedule.", "❯ Review the weekly schedule.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: tc.body, shows: tc.echo, after: "❯ ", takes: func(int) bool { return true }}
				if tc.noFrame {
					f.screen = func(box string) string {
						return "\x1b[2J\x1b[H" + box + "\r\n  Haiku 5.5 │ 4% │ shortcuts"
					}
				}
				p, _ := pkinSendRigSized(t, f, 49, 15)
				f.paint("❯ " + tc.before)
				checkFirstEnter(t, p, f, 1)
			})
		})
	}
}

// The captured frame is the screen BEFORE the paste. The fake then
// repaints only the tail of the new message, as in a short busy tile.
func TestWithheldFirstEnterCorpus(t *testing.T) {
	for _, width := range []int{40, 100} {
		name := fmt.Sprintf("haiku318_queued_midturn_w%d.txt", width)
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			rows := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: firstEnterBody, shows: firstEnterScroll(width), after: "❯ ", takes: func(int) bool { return true }}
				p, _ := pkinSendRigSized(t, f, width, len(rows))
				paintRows(t, p, rows)
				if tail, ok := composerTail(p); !ok || tail != queuedMessagesHint {
					t.Fatalf("expected the captured hint before typing, got %q", tail)
				}
				checkFirstEnter(t, p, f, 1)
			})
		})
	}
}
