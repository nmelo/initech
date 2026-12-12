package tui

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/config"
)

func openCodeCapture(t *testing.T, width int, name string) string {
	t.Helper()
	return agentCapture(t, fmt.Sprintf("local-opencode-w%d-%s", width, name))
}

// Exercise the actual IPC send, including readiness, the PTY stream and the
// verdict. The raw child repaints when the body arrives. pkinFake already
// handles bracketed multi-line bodies and a delayed repaint after Enter.
func TestOpenCodeSend(t *testing.T) {
	const short = "[from agent] a short test line, typed and not sent"
	const phrase = "lorem ipsum dolor sit amet consectetur adipiscing elit sed do eiusmod tempor incididunt ut labore et dolore magna aliqua "
	long := "[from agent] " + strings.Repeat(phrase, 2) + "end of the long line"
	huge := "[from agent] " + strings.Repeat(phrase, 12) + "end of the very long line"
	idle := openCodeCapture(t, 47, "idle")
	draft := openCodeCapture(t, 47, "short")
	clear := openCodeCapture(t, 47, "working")
	tail := openCodeCapture(t, 47, "tail")
	box := func(s string) string {
		return strings.Replace(draft, "[from agent] a short test line, typed\n  ┃  and not sent", s, 1)
	}
	const fold = "[Pasted ~1 lines]"
	const trust = "Do you trust the contents of this directory?\n> 1. Yes, continue\n2. No, quit\nPress enter to continue"
	for _, tc := range []struct {
		name, before, body, echo, after, outcome string
		typeBody, enter                          bool
	}{
		{"clear", idle, short, draft, clear, DeliveryDelivered, true, true},
		{"retained", idle, short, draft, draft, DeliveryNotDelivered, true, true},
		{"wrapped", idle, long, openCodeCapture(t, 47, "long"), openCodeCapture(t, 47, "answered"), DeliveryDelivered, true, true},
		{"scrolled", idle, huge, tail, tail, DeliveryNotDelivered, true, true},
		{"wrong-tail", idle, huge, strings.Replace(tail, "tempor", "other", 1), clear, DeliveryUnconfirmed, true, false},
		{"tiny-tail", idle, huge, box("long line"), clear, DeliveryUnconfirmed, true, false},
		{"unrelated", idle, short, box("a different draft"), clear, DeliveryUnconfirmed, true, false},
		{"prior-draft", draft, short, draft, clear, DeliveryNotDelivered, false, false},
		{"prior-fold", box(fold), short, box(fold), clear, DeliveryNotDelivered, false, false},
		{"trust", trust, short, draft, clear, DeliveryNotDelivered, false, false},
		{"empty", idle, "", draft, clear, DeliveryNotDelivered, false, false},
		{"folded", idle, short, box(fold), clear, DeliveryDelivered, true, true},
		{"retained-fold", idle, short, box(fold), box(fold), DeliveryNotDelivered, true, true},
		{"edited-fold", idle, short, box(fold), clear, DeliveryNotDelivered, true, false},
		{"mixed-fold", idle, short, box(fold + " extra"), clear, DeliveryNotDelivered, true, false},
		{"count", idle, short, box("[Pasted ~2 lines]"), clear, DeliveryNotDelivered, true, false},
		{"folded-multiline", idle, "first\nsecond", box("[Pasted ~2 lines]"), clear, DeliveryDelivered, true, true},
		{"multiline", idle, "first\nsecond", box("first\n  ┃  second"), clear, DeliveryDelivered, true, true},
		{"no-echo", idle, short, idle, clear, DeliveryUnconfirmed, true, false},
		{"lost", idle, short, draft, "redrawing", DeliveryUnconfirmed, true, true},
		{"changed", idle, short, draft, box("other draft"), DeliveryUnconfirmed, true, true},
		{"dialog-after-body", idle, short, trust, clear, DeliveryUnconfirmed, true, false},
		{"unreadable", "starting", short, "starting", clear, DeliveryUnconfirmed, true, true},
		{"blind-fold", "starting", short, box(fold), clear, DeliveryNotDelivered, true, false},
		{"flash", idle, short, draft, clear, DeliveryNotDelivered, true, true},
		{"edited-after", idle, short, draft, clear, DeliveryUnconfirmed, true, true},
		{"no-enter", idle, short, draft, clear, DeliveryDelivered, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				app, p, f, _ := narrowRig(t, config.AgentTypeOpenCode, tc.before, 47)
				f.body, f.shows, f.after = tc.body, tc.echo, tc.after
				f.key = func(b string) {
					if b == tc.body {
						f.paint(tc.echo)
						if tc.name == "edited-fold" {
							p.operatorKeys.Add(1)
						}
					}
					if b == "\r" {
						switch tc.name {
						case "edited-after":
							p.operatorKeys.Add(1)
						case "flash":
							// One sample sees the clear before the draft returns.
							time.AfterFunc(composerEchoPoll+composerEchoPoll/2, func() { f.paint(draft) })
						}
					}
				}
				v := v69Send(t, app, p.name, tc.body, tc.name != "no-enter")
				synctest.Wait()
				got, _, _ := f.stream()
				var want string
				if tc.typeBody {
					want = tc.body
					if strings.Contains(want, "\n") {
						want = string(bracketedBody(want))
					}
				}
				if tc.enter {
					want += "\r"
				}
				if got != want || v.Delivery != tc.outcome || v.OK != (tc.outcome != DeliveryNotDelivered) {
					t.Fatalf("PTY %q, verdict %+v, want %q / %s", got, v, want, tc.outcome)
				}
				if !v.OK && (v.Error == "" || strings.Contains(v.Error, "\n")) {
					t.Errorf("expected one error line, got %q", v.Error)
				}
				if !v.OK && tc.typeBody && v.Error != "not submitted: your text is in "+p.name+"'s box" {
					t.Errorf("wrong retained draft line %q", v.Error)
				}
				if tc.name == "empty" && !strings.Contains(v.Error, "message is empty") {
					t.Errorf("empty message: %q", v.Error)
				}
			})
		})
	}
}

func TestOpenCodeReadiness(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		_, p, f := agentCaptureRig(t, config.AgentTypeOpenCode, "starting")
		if p.isCodexReadyForSend() {
			t.Fatal("starting screen read as ready")
		}
		for _, width := range []int{32, 47, 80} {
			f.paint(openCodeCapture(t, width, "idle"))
			p.lastOutputTime = time.Now()
			if !p.isCodexReadyForSend() {
				t.Errorf("idle OpenCode box at %d columns failed readiness", width)
			}
		}
	})
}

func TestOpenCodeEmptyBeforeHold(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		app, p, child := agentCaptureRig(t, config.AgentTypeOpenCode, openCodeCapture(t, 47, "idle"))
		p.dnd = true
		for _, v := range []SendVerdict{p.SendTextVerdict("", true), p.SendTextVerdict(" \n ", true)} {
			if v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "message is empty") {
				t.Errorf("empty DND send: %+v", v)
			}
		}
		app.paneSpawner = func(PaneConfig, int, int) (*Pane, error) {
			return nil, fmt.Errorf("empty send attempted to wake a suspended pane")
		}
		p.suspended = true
		if v := v69Send(t, app, p.name, "", true); v.OK || !strings.Contains(v.Error, "message is empty") {
			t.Errorf("empty suspended send: %+v", v)
		}
		if got, _, _ := child.stream(); got != "" || p.QueueLen() != 0 {
			t.Fatalf("empty sends wrote %q, queued %d", got, p.QueueLen())
		}
	})
}

func TestOpenCodeFrameBoundaries(t *testing.T) {
	idle := openCodeCapture(t, 47, "idle")
	working := openCodeCapture(t, 47, "working")
	draft := openCodeCapture(t, 47, "short")
	for _, screen := range []string{
		"", "  ┃\n  ┃\n  ┃\n  ┃  Model", working + "\n  ┃\n  ┃  reply",
		strings.Replace(working, "╹", " ", 1),
		strings.Replace(working, "▀▀▀", "▀ ▀", 1),
		strings.Replace(working, "╹▀▀▀▀▀▀", "╹▀▀▀▀ ▀", 1),
		strings.Replace(idle, "  ┃\n", "", 1),
		strings.Replace(idle, "  ┃  Build · Gemini 4 Neon", "  ┃", 1),
		strings.Replace(draft, "  ┃  and", " ┃  and", 1),
		strings.Replace(draft, "  ┃  and", "  ┃and", 1),
	} {
		if readOpenCodeFrame(rowsOf(screen)).box {
			t.Errorf("accepted a damaged or historical box: %q", screen)
		}
	}
	quoted := "     Search commands    esc\n\n     Suggested\n" + working
	if !readOpenCodeFrame(rowsOf(quoted)).free() {
		t.Fatal("a command menu quoted above a complete box blocked the send")
	}
	renamed := strings.Replace(working, "Build · Gemini 4 Neon", "Review", 1)
	if !readOpenCodeFrame(rowsOf(renamed)).free() {
		t.Fatal("mode name changed the empty box")
	}
}

func TestOpenCodeEchoWidths(t *testing.T) {
	const short = "Reply with OK only."
	const wrap = short + " This sample should wrap onto multiple lines."
	const lines = "First text\nSecond line\nThird line\nFourth line\nFifth line\nSixth line\nSeventh line"
	tail := strings.Repeat("blue orange apple pear walnut plum ", 48) + "end"
	for _, width := range []int{32, 80} {
		for name, text := range map[string]string{"draft": map[int]string{32: wrap, 80: short}[width], "fold": lines, "tail": tail} {
			f := readOpenCodeFrame(rowsOf(openCodeCapture(t, width, name)))
			if !openCodeEcho(f, text) || openCodeEcho(f, text+"\nother") {
				t.Errorf("width %d, %s: wrong echo for %q", width, name, f.draft)
			}
		}
	}
	for _, width := range []int{32, 47, 80} {
		for name, body := range map[string]string{
			"one": strings.Repeat("p", 1500), "fold": lines, "before": short, "short": "A short draft.",
			"wrap": "Compare the first draft with another sample. Read the second sentence before writing the final answer.",
			"tail": tail,
		} {
			f := readOpenCodeFrame(rowsOf(agentCapture(t, fmt.Sprintf("auto-opencode-w%d-%s", width, name))))
			clipped := width == 47 && (name == "tail" || name == "wrap")
			if openCodeEcho(f, body) == clipped {
				t.Errorf("width %d %s clipped=%v draft %q", width, name, clipped, f.draft)
			}
		}
	}
	shortTail := agentFrame{box: true}
	shortTail.setDraft([]string{"12345", "678901"})
	if openCodeEcho(shortTail, "hidden 12345678901") {
		t.Error("11 characters proved a scrolled draft")
	}
	shortTail.setDraft([]string{"12345", "6789012"})
	if !openCodeEcho(shortTail, "hidden 123456789012") {
		t.Error("12 contiguous characters failed to prove a scrolled draft")
	}
}

// The commands palette can expose the mode and lower rule beneath it.
// The incomplete box must never send a blind Enter into the selected action.
func TestOpenCodeCommands(t *testing.T) {
	for _, width := range []int{32, 47, 80} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				screen := agentCapture(t, fmt.Sprintf("auto-opencode-w%d-dialog", width))
				app, p, f, _ := narrowRig(t, config.AgentTypeOpenCode, screen, width)
				v := v69Send(t, app, p.name, "hello", true)
				synctest.Wait()
				got, _, _ := f.stream()
				if v.Delivery != DeliveryNotDelivered || got != "" {
					t.Fatalf("dialog received %q, verdict %+v", got, v)
				}
			})
		})
	}
}

// The read loop can hold renderMu longer than the 2 ms snapshot budget.
// Drive the real lock on the bubble clock. No test waits on a real repaint.
func TestOpenCodeMissedRead(t *testing.T) {
	const body = "[from agent] a short test line, typed and not sent"
	for _, tc := range []struct {
		name, want, stream string
	}{
		{"twin", DeliveryDelivered, body + "\r"},
		{"before-paste", DeliveryDelivered, body + "\r"},
		{"after-paste", DeliveryDelivered, body + "\r"},
		{"after-enter", DeliveryDelivered, body + "\r"},
		{"draft-under-lock", DeliveryNotDelivered, ""},
		{"menu-under-lock", DeliveryUnconfirmed, body},
		{"locked-from-readiness", DeliveryUnconfirmed, body + "\r"},
		{"locked-throughout", DeliveryUnconfirmed, body + "\r"},
		{"locked-after-paste", DeliveryUnconfirmed, body + "\r"},
		{"locked-after-enter", DeliveryUnconfirmed, body + "\r"},
		{"foreign-then-locked", DeliveryUnconfirmed, body},
		{"latched-under-lock", DeliveryUnconfirmed, body},
		{"interrupted-clear", DeliveryNotDelivered, body + "\r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				idle := openCodeCapture(t, 47, "idle")
				draft := openCodeCapture(t, 47, "short")
				clear := openCodeCapture(t, 47, "working")
				menu := agentCapture(t, "auto-opencode-w47-dialog")
				if tc.name == "draft-under-lock" {
					idle = draft
				}
				app, p, f, _ := narrowRig(t, config.AgentTypeOpenCode, idle, 47)
				f.body, f.shows, f.after = body, draft, clear
				hold := func(d time.Duration) {
					p.renderMu.Lock()
					if d > 0 {
						time.AfterFunc(d, p.renderMu.Unlock)
					} else {
						t.Cleanup(p.renderMu.Unlock)
					}
				}
				switch tc.name {
				case "before-paste", "draft-under-lock":
					hold(5 * time.Millisecond)
				case "locked-throughout", "locked-from-readiness":
					hold(0)
				}
				f.key = func(b string) {
					switch b {
					case body:
						f.paint(draft)
						switch tc.name {
						case "after-paste", "menu-under-lock":
							if tc.name == "menu-under-lock" {
								f.paint(menu)
							}
							time.AfterFunc(rawSubmitDelay.Get()-time.Millisecond, func() { hold(5 * time.Millisecond) })
						case "locked-after-paste":
							hold(0)
						case "foreign-then-locked":
							f.paint(strings.Replace(draft, "short", "other", 1))
							time.AfterFunc(rawSubmitDelay.Get()+composerEchoPoll/2, func() { hold(0) })
						case "latched-under-lock":
							hold(0)
							p.mu.Lock()
							p.dialogOpen = true
							p.mu.Unlock()
						}
					case "\r":
						switch tc.name {
						case "after-enter":
							time.AfterFunc(composerEchoPoll-time.Millisecond, func() { hold(5 * time.Millisecond) })
						case "locked-after-enter":
							time.AfterFunc(composerEchoPoll-time.Millisecond, func() { hold(0) })
						case "interrupted-clear":
							// The first clear is followed by a miss, then one
							// clear, then the original draft. No consecutive pair.
							time.AfterFunc(2*composerEchoPoll-time.Millisecond, func() { hold(5 * time.Millisecond) })
							time.AfterFunc(3*composerEchoPoll+composerEchoPoll/2, func() { f.paint(draft) })
						}
					}
				}
				start := time.Now()
				var outcome string
				switch tc.name {
				case "before-paste", "draft-under-lock", "locked-throughout":
					// Start under sendMu, past the startup readiness poll.
					outcome = pkinSend(p, body).Outcome
				default:
					outcome = v69Send(t, app, p.name, body, true).Delivery
				}
				synctest.Wait()
				got, _, enterAt := f.stream()
				if got != tc.stream || outcome != tc.want {
					t.Fatalf("PTY %q, verdict %q, want %q / %s", got, outcome, tc.stream, tc.want)
				}
				if tc.name == "locked-after-paste" && enterAt.Sub(start) < submitConfirmWindow {
					t.Fatalf("Enter arrived before the read window elapsed: %v", enterAt.Sub(start))
				}
			})
		})
	}
}
