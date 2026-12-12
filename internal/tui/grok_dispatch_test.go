package tui

import (
	"strings"
	"testing"
	"testing/synctest"
)

// These are the 395 characters pasted in the Grok Build 1.0.92 captures.
const grokFive = "Reply only VIOLET. Use no tools. This is a sample message for a composer check.\n" +
	"Part 2. Check the visible text across the whole line and keep the reply short.\n" +
	"Part 3. Check the visible text across the whole line and keep the reply short.\n" +
	"Part 4. Check the visible text across the whole line and keep the reply short.\n" +
	"Part 5. Check the visible text across the whole line and keep the reply short."

func TestGrokDispatch(t *testing.T) {
	t.Run("twelve characters at scroll boundary", func(t *testing.T) {
		sendBubble(t, func(t *testing.T) {
			idle := agentCapture(t, "local-grok-w40-landed")
			app, p, child := grokRig(t, idle)
			child.shows = strings.Replace(agentCapture(t, "local-grok-w40h9-long"), "the reply short.", "reply short.    ", 1)
			child.after = idle
			v := v69Send(t, app, p.name, strings.ReplaceAll(grokFive, "\n", " "), true)
			if v.Delivery != DeliveryDelivered || child.enters.Load() != 1 {
				t.Fatalf("twelve-character tail: %+v, %d Enter", v, child.enters.Load())
			}
		})
	})
	t.Run("two complete wide glyphs", func(t *testing.T) {
		sendBubble(t, func(t *testing.T) {
			idle := agentCapture(t, "local-grok-w40-landed")
			app, p, child := grokRig(t, idle)
			child.shows, child.after = agentCapture(t, "local-grok-w40h9-short"), idle
			v := v69Send(t, app, p.name, "日本", true)
			if v.Delivery != DeliveryDelivered || child.enters.Load() != 1 {
				t.Fatalf("wide draft: %+v, %d Enter", v, child.enters.Load())
			}
		})
	})
	for _, size := range []string{"w100h24", "w40h24", "w100h9", "w40h9"} {
		for state, msg := range map[string]string{
			"long": strings.ReplaceAll(grokFive, "\n", " "), "five": grokFive,
			"emoji": "Reply only 🙂 now. Use no tools.", "cjk": "Reply only 日本 now. Use no tools.", "symbols": "Reply only a⚠️b❤️c✔️d✅e❌f🙂g now. Use no tools.",
		} {
			t.Run(size+"-"+state, func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					idle := agentCapture(t, "local-grok-w40-landed")
					app, p, child := grokRig(t, idle)
					child.shows = agentCapture(t, "local-grok-"+size+"-"+state)
					child.after = agentCapture(t, "local-grok-"+size+"-working")
					v := v69Send(t, app, p.name, msg, true)
					synctest.Wait()
					writes, _, _ := child.stream()
					// In the 40x9 CJK capture the sole visible suffix is "tools.".
					if size == "w40h9" && state == "cjk" {
						if v.OK || v.Delivery != DeliveryNotDelivered || writes != string(bracketedBody(msg)) {
							t.Fatalf("short tail: %+v, %q", v, writes)
						}
						return
					}
					if !v.OK || v.Delivery != DeliveryDelivered || writes != string(bracketedBody(msg))+"\r" {
						t.Fatalf("got %+v, %d Enter, want one paste, one Enter and delivered", v, child.enters.Load())
					}
					if next := v69Send(t, app, p.name, "next", true); next.Delivery != DeliveryHeld || !strings.Contains(next.Data, "running task") {
						t.Errorf("second send during turn: %+v", next)
					}
				})
			})
		}
	}
}

// Files and heredocs keep the final newline in the paste. Grok Build
// 1.0.92 displays it as an empty row in a literal draft, but does not
// count it as an additional line in a folded draft.
func TestGrokTrailingNewline(t *testing.T) {
	for _, tc := range []struct {
		name, body, capture string
	}{
		{"five lines", grokFive + "\n", "w40h16-five-lf"},
		{"one line", grokMessage + "\n", "w40h16-one-lf"},
		{"wide literal", "Reply only 日本. No tools.\n", "w100h24-wide-lf"},
		{"blank last line", grokFive + "\n\n", "w100h24-five-lf2"},
		{"blank first line", "\n" + grokFive + "\n", "w100h24-five-leading"},
		{"spaces on last line", grokFive + "\n  ", "w100h24-five-space"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				idle := agentCapture(t, "local-grok-w100-landed")
				app, p, child := grokRig(t, idle)
				child.shows = agentCapture(t, "local-grok-"+tc.capture)
				child.after = idle
				v := v69Send(t, app, p.name, tc.body, true)
				synctest.Wait()
				writes, _, _ := child.stream()
				if !v.OK || v.Delivery != DeliveryDelivered || writes != string(bracketedBody(tc.body))+"\r" {
					t.Fatalf("got %+v, %d Enter, want the unchanged paste and one Enter", v, child.enters.Load())
				}
			})
		})
	}
}

func TestGrokDispatchProof(t *testing.T) {
	long := strings.ReplaceAll(grokFive, "\n", " ")
	five := agentCapture(t, "local-grok-w40h9-five")
	scroll := agentCapture(t, "local-grok-w40h9-long")
	for _, tc := range []struct {
		name, msg, echo string
		key             bool
	}{
		{"second label", grokFive, strings.Replace(five, "[Pasted: 5 lines]                ", "[Pasted: 5 lines] [Pasted: 1 line]", 1), false},
		{"changed line count", grokFive, strings.Replace(five, "5 lines", "4 lines", 1), false},
		{"final newline is not a sixth line", grokFive + "\n", agentCapture(t, "local-grok-w100h24-five-lf2"), false},
		{"extra text", grokFive, strings.Replace(five, "[Pasted:", "x[Pasted:", 1), false},
		{"added space", "Reply only 日本 now. Use no tools.", strings.Replace(agentCapture(t, "local-grok-w100h24-cjk"), "日本", "日 本", 1), false},
		{"missing marker", long, strings.Replace(scroll, "█", " ", 1), false},
		{"wrong tail", long, strings.Replace(scroll, "short.", "extra.", 1), false},
		{"eleven visible", long, strings.Replace(scroll, "the reply short.", "     eply short.", 1), false},
		{"key during fold", grokFive, five, true},
		{"key during scroll", long, scroll, true},
		{"menu", "hello", strings.ReplaceAll(agentCapture(t, "local-grok-w40h9-slash"), "/help", "hello"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				idle := agentCapture(t, "local-grok-w40-landed")
				app, p, child := grokRig(t, idle)
				child.shows, child.after = tc.echo, idle
				if tc.key {
					child.pasted = func() { p.operatorKeys.Add(1) }
				}
				v := v69Send(t, app, p.name, tc.msg, true)
				synctest.Wait()
				writes, _, _ := child.stream()
				if v.OK || v.Delivery != DeliveryNotDelivered || v.Error != "not submitted: your text is in "+p.name+"'s box" || writes != string(bracketedBody(tc.msg)) {
					t.Fatalf("got %+v, %d Enter, want one paste and a withheld Enter", v, child.enters.Load())
				}
			})
		})
	}
}

func TestGrokRejectsCommands(t *testing.T) {
	const refusal = "not delivered: the message starts with /, which Grok reads as a command; put a word before it"
	sendBubble(t, func(t *testing.T) {
		app, p, child := grokRig(t, agentCapture(t, "local-grok-w40-landed"))
		child.shows = agentCapture(t, "local-grok-w40h9-slash")
		child.after = agentCapture(t, "local-grok-w40-landed")
		for _, msg := range []string{"/help", "  /clear", "\x1b[0m/help"} {
			if v := v69Send(t, app, p.name, msg, true); v.OK || v.Delivery != DeliveryNotDelivered || v.Error != refusal {
				t.Errorf("%q: %+v", msg, v)
			}
		}
		if v := p.SendTextVerdict("/clear", true); v.Outcome != DeliveryNotDelivered || v.Reason != refusal {
			t.Errorf("direct: %+v", v)
		}
		// A suspended IPC send would start a real process if the guard
		// regressed. Exercise the primitive with no wake callback.
		_, parked, _ := grokRig(t, "")
		parked.suspended = true
		if v := parked.SendTextVerdict("/help", true); v.Reason != refusal || parked.QueueLen() != 0 {
			t.Errorf("suspended: %+v", v)
		}
		events := make(chan AgentEvent, 8)
		p.eventCh = events
		p.holdAgentMessage(QueuedMessage{Text: "/help", Enter: true, From: "sender", HeldForAgent: true}, agentFrame{}, "test")
		p.drainAgentQueue()
		synctest.Wait()
		var reports []string
		for len(events) > 0 {
			if ev := <-events; ev.ToSender != "" {
				reports = append(reports, ev.ToSender)
			}
		}
		if len(reports) != 1 || reports[0] != refusal {
			t.Errorf("release reports %q, want one refusal", reports)
		}
		if writes, _, _ := child.stream(); writes != "" || p.QueueLen() != 0 {
			t.Fatalf("wrote %q, queue %d", writes, p.QueueLen())
		}
	})
}

// A release needs the same empty-box evidence as a new send. Supply a
// stale frame at the writer itself to exercise the final check.
func TestGrokDispatchRequiresEmptyBox(t *testing.T) {
	for _, before := range []agentFrame{{}, {box: true, draft: "other"}} {
		sendBubble(t, func(t *testing.T) {
			_, p, child := grokRig(t, agentCapture(t, "local-grok-w40-landed"))
			child.shows = agentCapture(t, "local-grok-w40h9-five")
			child.after = agentCapture(t, "local-grok-w40-landed")
			v := p.typeAgentMessage(QueuedMessage{Text: grokFive, Enter: true}, before, nil)
			synctest.Wait()
			if writes, _, _ := child.stream(); writes != "" || v.Outcome != DeliveryNotDelivered {
				t.Errorf("before %+v: got %+v, wrote %d bytes", before, v, len(writes))
			}
		})
	}
}

func TestGrokMenus(t *testing.T) {
	for _, size := range []string{"w100h24", "w40h24", "w100h9", "w40h9"} {
		t.Run(size, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				menu := agentCapture(t, "local-grok-"+size+"-slash")
				app, p, child := grokRig(t, menu)
				if v := v69Send(t, app, p.name, "hello", true); v.Delivery != DeliveryHeld || !strings.Contains(v.Data, "dialog") {
					t.Errorf("menu: %+v", v)
				}
				if v := keystrokePane(p, "enter", sendOrigin{From: "other"}); v.Outcome != DeliveryNotDelivered || v.Reason != keystrokeDialogReason {
					t.Errorf("menu key: %+v", v)
				}
				p.drainAgentQueue()
				synctest.Wait()
				if writes, _, _ := child.stream(); writes != "" || p.QueueLen() != 1 {
					t.Errorf("wrote %q queue %d", writes, p.QueueLen())
				}
				for name, glyph := range map[string]string{"at": "@", "hash": "#", "bang": "!"} {
					child.paint(agentCapture(t, "local-grok-"+size+"-"+name))
					if f := p.readAgentFrame(); f.dialog || !f.matchesDraft(glyph+"sample") {
						t.Errorf("%s: %+v", name, f)
					}
				}
			})
		})
	}
}

func TestGrokDispatchClearProof(t *testing.T) {
	working := agentCapture(t, "local-grok-w40h9-working")
	for _, tc := range []struct {
		name, after string
		single      bool
		want        string
	}{
		{"different footer", strings.Replace(working, "Ctrl+x:shortcuts", "custom", 1), false, DeliveryDelivered},
		{"no progress", strings.Replace(working, "[stop]", "", 1), false, DeliveryUnconfirmed},
		{"typed while working", agentCapture(t, "local-grok-w40h9-typing"), false, DeliveryUnconfirmed},
		{"letter", strings.Replace(working, "│─❯ ─", "│─❯ X", 1), false, DeliveryUnconfirmed},
		{"digit", strings.Replace(working, "│─❯ ─", "│─❯ 1", 1), false, DeliveryUnconfirmed},
		{"incomplete", strings.Replace(working, "│─❯ ", " ─❯ ", 1), false, DeliveryUnconfirmed},
		{"one sample", working, true, DeliveryUnconfirmed},
	} {
		t.Run("clear "+tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				if tc.single {
					// The child paints after the first poll. Only the next
					// sample fits in this synctest window.
					old := submitConfirmWindow
					submitConfirmWindow = composerEchoPoll
					defer func() { submitConfirmWindow = old }()
				}
				app, p, child := grokRig(t, agentCapture(t, "local-grok-w40-landed"))
				child.shows = agentCapture(t, "local-grok-w40-draft")
				child.after = tc.after
				v := v69Send(t, app, p.name, grokMessage, true)
				if v.Delivery != tc.want || child.enters.Load() != 1 {
					t.Fatalf("got %+v, %d Enter, want %s after one Enter", v, child.enters.Load(), tc.want)
				}
			})
		})
	}
}

func TestGrokPermission(t *testing.T) {
	for _, size := range []string{"w100h24", "w40h19", "w100h9", "w40h9", "w39h6"} {
		t.Run(size, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				prompt := agentCapture(t, "local-grok-"+size+"-approve")
				full := size == "w100h24" || size == "w40h19"
				app, p, child := grokRig(t, prompt)
				maintainPaneFrame(p)
				info := PaneInfo{Alive: true}
				fillPaneDetail(&info, p)
				f := p.readAgentFrame()
				if full {
					if !f.dialog || f.free() || info.Banner != bannerPermission || p.Activity() != StateWaitingInput {
						t.Errorf("approval: %+v, banner %q activity %v", f, info.Banner, p.Activity())
					}
				} else if f.box || f.dialog || f.busy {
					t.Errorf("unreadable approval: %+v", f)
				}
				if v := v69Send(t, app, p.name, "hello", true); v.Delivery != DeliveryHeld {
					t.Errorf("send: %+v", v)
				}
				p.drainAgentQueue()
				synctest.Wait()
				if writes, _, _ := child.stream(); writes != "" || p.QueueLen() != 1 {
					t.Errorf("approval wrote %q, queue %d", writes, p.QueueLen())
				}
				for _, key := range KeystrokeKeyNames {
					_, kp, kc := grokRig(t, prompt)
					v := keystrokePane(kp, key, sendOrigin{From: "super", Urgent: true})
					synctest.Wait()
					writes, _, _ := kc.stream()
					if v.Outcome != DeliveryNotDelivered || writes != "" || (full && v.Reason != keystrokeDialogReason) {
						t.Fatalf("%s: %+v, wrote %q", key, v, writes)
					}
				}
			})
		})
	}
}

// Grok Build 1.0.92, 24 rows. Measured text cells before the fixed
// blank at the right wall. One fewer cell fits before a two-cell glyph.
func TestGrokWideMargin(t *testing.T) {
	cases := map[string]string{
		"w100h24-smile":     "Reply only OK4. No tools. smile 🙂 and more words",
		"w100h24-japan":     "Reply only OK7. No tools. 日本 and more words",
		"w100h24-variation": "Reply only OK6. No tools. a⚠️b❤️c✔️d✅e❌f🙂g",
	}
	for width, cells := range map[string]int{"32": 22, "47": 37, "80": 70, "100": 90} {
		word := func(n int) string { return strings.Repeat("x", n%2) + strings.Repeat("町", n/2) }
		cases["w"+width+"h24-wall"] = word(cells) + "xend"
		cases["w"+width+"h24-gap"] = word(cells-1) + "町end"
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				idle := agentCapture(t, "local-grok-w100-landed")
				app, p, child := grokRig(t, idle)
				child.shows = agentCapture(t, "local-grok-"+name)
				child.after = idle
				v := v69Send(t, app, p.name, body, true)
				if v.Delivery != DeliveryDelivered || child.enters.Load() != 1 || !p.readAgentFrame().free() {
					t.Fatalf("%+v, %d Enter, want delivered once and empty", v, child.enters.Load())
				}
			})
		})
	}
}
