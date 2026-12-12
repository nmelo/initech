package tui

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"unicode/utf8"

	"github.com/charmbracelet/x/vt"
)

// The prompt and frame shapes are from Antigravity 1.5.30 and Codex
// 0.177.3. Paint through the terminal, so a wide character owns two
// actual cells both in the draft and in the new turn.
func wideSend(t *testing.T, family string, cols int, body, echo, turn string, want string, enters int32) {
	t.Helper()
	sendBubble(t, func(t *testing.T) {
		glyph := "› "
		box := func(text string) string { return "\n› " + text + "\n\n  status" }
		if family == "generic" {
			glyph = "> "
			rule := strings.Repeat("─", cols)
			box = func(text string) string { return rule + "\n> " + text + "\n" + rule + "\n? for shortcuts" }
		}
		idle := box("")
		app, p, child, _ := narrowRig(t, family, idle, cols)
		child.shows = box(echo)
		child.after = glyph + turn + "\n\n" + idle
		v := v69Send(t, app, p.name, body, true)
		synctest.Wait()
		if v.Delivery != want || child.enters.Load() != enters {
			t.Fatalf("%s/%d %q: got %+v with %d Enters, want %s with %d", family, cols, body, v, child.enters.Load(), want, enters)
		}
		if want == DeliveryNotDelivered && (v.OK || v.Error != "not submitted: your text is in "+p.name+"'s box" || p.readAgentFrame().draft == "") {
			t.Fatalf("expected a single not-submitted error and a retained draft, got %+v", v)
		}
		if want == DeliveryDelivered && !p.readAgentFrame().free() {
			t.Fatal("delivery left the box occupied")
		}
		if family == "generic" && utf8.RuneCountInString(body) > 1000 {
			wire, _, _ := child.stream()
			if wire != string(bracketedBody(body[:1000]))+string(bracketedBody(body[1000:]))+"\r" {
				t.Fatal("expected two contiguous pastes and a single Enter")
			}
		}
	})
}

func TestAgentSendWideText(t *testing.T) {
	for _, family := range []string{"generic", "codex"} {
		for _, cols := range []int{26, 32, 33, 40, 48, 100} {
			for _, text := range []string{"smile 🙂 and more", "日本語中文한글", "a⚠️b❤️c✔️d✅e❌f🙂g", "one🙂  two"} {
				t.Run(fmt.Sprintf("%s/%d/%s", family, cols, text), func(t *testing.T) {
					wideSend(t, family, cols, text, text, text, DeliveryDelivered, 1)
				})
			}
		}
	}
}

// Both captured prompts use two columns on the left. The last column
// remains blank, even when the following character is narrow.
func TestAgentSendWideWrap(t *testing.T) {
	for _, family := range []string{"generic", "codex"} {
		for _, cols := range []int{32, 47, 80, 100} {
			for _, last := range []int{0, 1} {
				first, next := strings.Repeat("a", cols-5)+"町", "b"
				if last == 1 {
					first, next = strings.Repeat("a", cols-4), "町b"
				}
				t.Run(fmt.Sprintf("%s/%d/free-%d", family, cols, last), func(t *testing.T) {
					wrapped := first + "\n  " + next
					wideSend(t, family, cols, first+next, wrapped, wrapped, DeliveryDelivered, 1)
				})
			}
		}
	}
}

// Antigravity 1.5.30 at 100 columns: the 55-glyph rows occupy 96 or
// 97 cells. A typed space after a full row starts the next row.
func TestAgentSendWideMarginProbe(t *testing.T) {
	const intro = "Reply only OK. No tools."
	word := strings.Repeat("港町x🙂", 132) + "end"
	body := intro + " " + word
	rows := []string{intro}
	runes := []rune(word)
	for len(runes) > 55 {
		rows = append(rows, string(runes[:55]))
		runes = runes[55:]
	}
	rows = append(rows, string(runes))
	shown := strings.Join(rows, "\n  ")
	t.Run("unchanged", func(t *testing.T) {
		wideSend(t, "generic", 100, body, shown, shown, DeliveryDelivered, 1)
	})
	t.Run("visible space", func(t *testing.T) {
		rows[3] = " " + rows[3]
		wideSend(t, "generic", 100, body, strings.Join(rows, "\n  "), shown, DeliveryUnconfirmed, 0)
	})
}

func TestAgentSendWideSpaceCarriedForward(t *testing.T) {
	first := strings.Repeat("x", 27) + "町"
	body := first + " next"
	wideSend(t, "generic", 32, body, first+"\n   next", first+"\n   next", DeliveryDelivered, 1)
	wideSend(t, "codex", 32, body, first+"\n  next", first+"\n  next", DeliveryDelivered, 1)
}

func TestAgentSendWideMarginOverflow(t *testing.T) {
	for _, family := range []string{"generic", "codex"} {
		t.Run(family, func(t *testing.T) {
			body := strings.Repeat("x", 28) + "日"
			wideSend(t, family, 32, body, body, body, DeliveryNotDelivered, 0)
		})
	}
}

func TestAgentSendWideForeignSpace(t *testing.T) {
	for _, family := range []string{"generic", "codex"} {
		edge := strings.Repeat("a", 26) + "🙂"
		for _, tc := range []struct{ body, echo string }{
			{"a🙂b", "a🙂 b"},
			{"a⚠️ b", "a⚠️  b"},
			{"日本", "日 本"},
			{"a🙂\nb", "a🙂\n   b"},
			{edge + "b", edge + " \n  b"},
			{"a🙂b", "a🙂 \n  b"},
		} {
			t.Run(family+"/"+tc.body, func(t *testing.T) {
				wideSend(t, family, 32, tc.body, tc.echo, tc.body, DeliveryUnconfirmed, 0)
			})
		}
	}
}

func TestAgentSendWideTurn(t *testing.T) {
	for _, family := range []string{"generic", "codex"} {
		wideSend(t, family, 32, "a日本b", "a日本b", "a日本b", DeliveryDelivered, 1)
		wideSend(t, family, 32, "a日本b", "a日本b", "a日木b", DeliveryUnconfirmed, 1)
	}
}

func TestAgentSendWideScrollAndSplit(t *testing.T) {
	const tail = "abcdef日本🙂ghijkl"
	wideSend(t, "codex", 32, "hidden "+tail, tail+strings.Repeat(" ", 11)+"↑", "hidden "+tail, DeliveryDelivered, 1)
	start := strings.Repeat("x", 1000)
	wideSend(t, "generic", 100, start+tail, "↑ 11 more lines\n  "+tail,
		strings.Repeat(strings.Repeat("x", 96)+"\n  ", 10)+strings.Repeat("x", 40)+tail, DeliveryDelivered, 1)
}

func TestAgentSendWideJoined(t *testing.T) {
	for _, family := range []string{"generic", "codex"} {
		for _, glyph := range []string{"👨‍👩‍👧‍👦", "🇯🇵", "👍🏽"} {
			t.Run(family+"/"+glyph, func(t *testing.T) {
				body := "a" + glyph + "b"
				wideSend(t, family, 32, body, body, body, DeliveryDelivered, 1)
				wideSend(t, family, 32, body, "a�b", body, DeliveryNotDelivered, 0)
			})
		}
	}
}

func TestAgentSendWideMissingEvidence(t *testing.T) {
	for _, family := range []string{"generic", "codex"} {
		wideSend(t, family, 32, "a👍🏽b", "", "a👍🏽b", DeliveryUnconfirmed, 0)
		wideSend(t, family, 32, "a日本b", "a日", "a日本b", DeliveryUnconfirmed, 0)
	}
}

func TestAgentSendWideUntaken(t *testing.T) {
	for family, file := range map[string]string{"generic": "local-agy-1512-w32-draft", "codex": "local-codex-0170-w32-draft"} {
		t.Run(family, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				frame := agentCapture(t, file)
				const body = "ok日本🙂done"
				_, p, child, _ := narrowRig(t, family, strings.Replace(frame, "fix tests", body, 1), 32)
				p.untakenText = body
				if !keystrokeClassify(p).ownsUntakenText(p) {
					t.Fatal("the original wide draft no longer matches")
				}
				child.paint(strings.Replace(frame, "fix tests", "ok日 本🙂done", 1))
				if keystrokeClassify(p).ownsUntakenText(p) {
					t.Fatal("a real space authorized a manual Enter")
				}
			})
		})
	}
}

func TestAgentSendWideOldTurn(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "abc日本🙂xyz"
		const idle = "› " + body + "\n\n› Ask Codex to do anything\n\n  status"
		app, p, child, _ := narrowRig(t, "codex", idle, 32)
		child.shows = strings.Replace(idle, codexHint, body, 1)
		child.after = idle
		v := v69Send(t, app, p.name, body, true)
		if v.Delivery != DeliveryUnconfirmed || child.enters.Load() != 1 {
			t.Fatalf("old turn cannot confirm a new send: %+v, %d Enters", v, child.enters.Load())
		}
	})
}

// Isolated 100-column captures. Antigravity prints the space, while
// Codex moves the cursor past it. Both leave exactly the same cells.
func TestAgentSendWideCells(t *testing.T) {
	for _, paint := range []string{
		"\x1b[1;35H🙂 and",
		"\x1b[1;35H🙂\x1b[1;38Hand",
	} {
		e := vt.NewEmulator(100, 2)
		defer e.Close()
		if _, err := e.Write([]byte(paint)); err != nil {
			t.Fatal(err)
		}
		for i, want := range []struct {
			content string
			width   int
		}{{"🙂", 2}, {"", 0}, {" ", 1}, {"a", 1}} {
			c := e.CellAt(34+i, 0)
			if c == nil || c.Content != want.content || c.Width != want.width {
				t.Fatalf("col %d got %+v, want %+v", 35+i, c, want)
			}
		}
		if got := strings.TrimSpace(readScreenRows(e)[0]); got != "🙂  and" {
			t.Fatalf("the general screen reader lost a column: %q", got)
		}
	}
}
