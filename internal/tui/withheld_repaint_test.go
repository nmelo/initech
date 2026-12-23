package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/watch"
)

// The child accepts the paste but doesn't paint it until the test chooses
// the frame. sendBubble owns the echo window, the reader and the deadline.
func delayedComposer(t *testing.T, body string) (*Pane, *pkinFake, <-chan AgentEvent) {
	t.Helper()
	f := &pkinFake{body: body, shows: "❯ ", after: "❯ ", takes: func(int) bool { return true }}
	p, events := pkinSendRig(t, f)
	p.receipts = newReceiptBook()
	return p, f, events
}

// Receipt-change events share the channel with the operator report.
func nextSubmitReport(events <-chan AgentEvent) AgentEvent {
	for {
		if ev := <-events; ev.Receipt == nil {
			return ev
		}
	}
}

func repaintReports(events <-chan AgentEvent) []AgentEvent {
	synctest.Wait()
	var out []AgentEvent
	for len(events) != 0 {
		if ev := <-events; ev.Receipt == nil {
			out = append(out, ev)
		}
	}
	return out
}

func TestWithheldRepaintOnceAndLocalLine(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "Reply with just RAVEN."
		p, f, events := delayedComposer(t, body)
		v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "eng5"})
		id := v.Receipt
		if checkHeld(t, p, v, notSeenYet); p.book().state(p.name, id).State != ReceiptHeld {
			t.Errorf("withheld send lacks a live receipt: %+v", v)
		}
		repaintReports(events)
		f.paint("❯ " + body)
		lookAtBox(p, 4)
		synctest.Wait()
		f.paint("❯ ")
		lookAtBox(p, 2)
		all, _, _ := f.stream()
		if f.enters.Load() != 1 || strings.Count(all, body) != 1 || standing(p) != nil {
			t.Fatalf("writes %q", all)
		}
		if got := p.book().state(p.name, id); got.State != ReceiptTyped || got.From != "eng5" {
			t.Errorf("late delivery receipt %+v", got)
		}
		// A good end is silent: the receipt has it.
		if got := repaintReports(events); len(got) != 0 {
			t.Fatalf("reports %+v", got)
		}
	})
}

// Anything beside our text and nothing is pressed: not at a look, not at the
// next send, and the sender hears at the end of the wait that he has to look.
func TestWithheldMixedDraft(t *testing.T) {
	const body = "Reply with just SIENNA."
	for _, extra := range []string{body + " DRAFT", "DRAFT " + body, body + "\r\nDRAFT"} {
		t.Run(fmt.Sprintf("%q", extra), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, f, events := delayedComposer(t, body)
				v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "eng5"})
				repaintReports(events)
				f.paint("❯ " + extra)
				lookAtBox(p, 3)
				next := p.SendTextVerdictFrom("another message, for later", true, sendOrigin{From: "eng6"})
				if next.Outcome != DeliveryHeld || standing(p) == nil || len(repaintReports(events)) != 0 {
					t.Fatalf("a mixed draft was decided early; the next send %+v", next)
				}
				ageBox(p, emptyBoxHoldBound)
				lookAtBox(p, 1)
				ev := toldFailed(t, events, "holds text initech cannot prove is yours; peek before you send it again")
				if f.enters.Load() != 0 || ev.From != "eng5" || !strings.Contains(ev.ToSender, v.Receipt) ||
					p.book().state(p.name, v.Receipt).State != ReceiptDropped {
					t.Fatalf("mixed draft: %d Enters, report %+v, verdict %+v", f.enters.Load(), ev, v)
				}
			})
		})
	}
}

func TestWithheldScrolledAndPlaceholder(t *testing.T) {
	var labels []string
	for i := 0; i < 78; i++ {
		labels = append(labels, fmt.Sprintf("ROW%03d", i))
	}
	body := "Reply just SIENNA, ignoring labels: " + strings.Join(labels, " ") + " end"
	tail := "ROW061 ROW062 ROW063 ROW064 ROW065 ROW066\r\nROW067 ROW068 ROW069 ROW070 ROW071 ROW072\r\nROW073 ROW074 ROW075 ROW076 ROW077 end"
	scroll := "─── ↑ 11 more " + strings.Repeat("─", 35) + "\r\n"
	multi := "Reply with just MAGENTA.\n" + strings.Repeat("label\n", 19)
	const marker = "❯ [Pasted text #1 +20 lines]"
	for _, tc := range []struct {
		name, text, box  string
		key, draft, want bool
	}{
		{"Scrolled", body, scroll + tail, false, false, true},
		{"ForeignRune", body, scroll + strings.Replace(tail, "ROW069", "ROWX69", 1), false, false, false},
		{"TrailingText", body, scroll + tail + " x", false, false, false},
		{"InteriorRun", body, scroll + strings.TrimSuffix(tail, " end"), false, false, false},
		{"BelowFloor", body, scroll + "7 ROW077 end", false, false, false},
		{"OperatorKey", body, scroll + tail, true, false, false},
		{"EarlierDraft", body, scroll + tail, false, true, false},
		{"Placeholder", multi, marker, false, false, true},
		{"PlaceholderSuffix", multi, marker + " DRAFT", false, false, false},
		{"PlaceholderWrongCount", multi, "❯ [Pasted text #2 +21 lines]", false, false, false},
		{"PlaceholderKey", multi, marker, true, false, false},
	} {
		for _, first := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/first=%t", tc.name, first), func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					f := &pkinFake{body: tc.text, shows: "❯ ", after: "❯ ", takes: func(int) bool { return true }}
					p, _ := pkinSendRigSized(t, f, 49, 15)
					p.receipts = newReceiptBook()
					if tc.draft {
						f.paint("❯ a prior draft")
					}
					if first {
						f.shows = tc.box
						if tc.key {
							// Only the paste and stash precede Enter. Record typing as the paste is drawn.
							f.screen = func(box string) string {
								if box == tc.box {
									p.noteOperatorKey()
								}
								return "\x1b[2J\x1b[H" + box + "\r\n" + strings.Repeat("─", 49)
							}
						}
					}
					v := pkinSend(p, tc.text)
					if !first {
						if xl9Pending(p) == nil {
							t.Fatalf("no delayed repaint armed: %+v", v)
						}
						if tc.key {
							p.noteOperatorKey()
						}
						f.paint(tc.box)
						lookAtBox(p, 2)
					}
					synctest.Wait()
					if n := f.enters.Load(); n > 1 || (n == 1) != tc.want {
						t.Fatalf("got %d Enters, want submit=%v (verdict %+v)", n, tc.want, v)
					}
				})
			})
		}
	}
}

func TestShortWithheldRefusesWithoutAWatch(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f, _ := delayedComposer(t, "say LILAC")
		resp := v69Send(t, newTestTUI(p), p.name, f.body, true)
		if resp.OK || !strings.HasPrefix(resp.Error, "not submitted: too short to prove it is ours") ||
			!strings.Contains(resp.Error, "peek eng2") || standing(p) != nil || f.enters.Load() != 0 {
			t.Fatalf("short withheld: %+v, pending=%v, Enters=%d", resp, standing(p) != nil, f.enters.Load())
		}
	})
}

func TestWithheldVisibleProofFloor(t *testing.T) {
	for _, invisible := range []string{"\u0301", "\u200b"} {
		t.Run(fmt.Sprintf("%U", []rune(invisible)[0]), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, f, _ := delayedComposer(t, "abcdefghijk"+invisible)
				v := pkinSend(p, f.body)
				if v.Outcome != DeliveryNotDelivered || v.Receipt != "" || !strings.Contains(v.Reason, "too short") ||
					xl9Pending(p) != nil || f.enters.Load() != 0 {
					t.Fatalf("11 visible letters started a watch: %+v", v)
				}
			})
		})
	}
}

func TestWithheldHintAndFrameGuards(t *testing.T) {
	for _, draft := range []string{queuedMessagesHint + " draft", `Try "write a test" first`, "Try this", "Press up to edit…", `Try "a note…`} {
		t.Run(draft, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: firstEnterBody, shows: firstEnterScroll(49), takes: func(int) bool { return true }}
				p, _ := pkinSendRigSized(t, f, 49, 15)
				f.paint("❯ " + draft)
				checkFirstEnter(t, p, f, 0)
				lookAtBox(p, 2)
				synctest.Wait()
				if f.enters.Load() != 0 {
					t.Fatalf("submitted over an earlier draft %q", draft)
				}
			})
		})
	}
	sendBubble(t, func(t *testing.T) {
		p, f, _ := delayedComposer(t, "Reply with just RAVEN.")
		v := pkinSend(p, f.body)
		if v.Receipt == "" {
			t.Fatal("missing withheld receipt")
		}
		p.emu.Write([]byte("\x1b[2J\x1b[H❯ " + f.body + "\r\n  other text"))
		lookAtBox(p, 2)
		synctest.Wait()
		if f.enters.Load() != 0 {
			t.Fatal("unframed prompt authorized a late Enter over other text")
		}
	})
}

func TestWithheldUnframedFirstEnterVeto(t *testing.T) {
	p, _, _ := proofPane(t)
	ps := newPendingSubmit(firstEnterBody, "bracketed", "")
	rows := []string{"❯ " + firstEnterBody[:47], "  Haiku 5.5 │ 4%"}
	if !ps.provesSubmit(p, rows, true) {
		t.Fatal("the initial echo changed a borderless prompt")
	}
	if ps.provesSubmit(p, rows, false) {
		t.Fatal("a changed prompt alone authorized retry")
	}
	ps.tailAtWithhold = strings.TrimSpace(firstEnterBody[:47])
	if ps.provesSubmit(p, rows, true) {
		t.Fatal("unchanged partial prompt authorized Enter")
	}
	ps.tailAtWithhold = ""
	p.mu.Lock()
	p.dialogOpen = true
	p.mu.Unlock()
	if ps.provesSubmit(p, rows, true) {
		t.Fatal("changed prompt authorized Enter into a dialog")
	}
	p.mu.Lock()
	p.dialogOpen = false
	p.mu.Unlock()
	p.noteOperatorKey()
	if ps.provesSubmit(p, rows, true) {
		t.Fatal("changed prompt authorized Enter after an operator key")
	}
}

func TestWithheldQuietDeadlineOutsideReceiptAndFailedSuper(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		logs := captureLogs(t)
		p, f, events := delayedComposer(t, "Reply with just RAVEN.")
		p.name = "super"
		v := p.SendTextVerdictFrom(f.body, true, sendOrigin{From: "other-rig"})
		resp := verdictIPCResponse(p.name, v, "")
		_, id := SplitReceipt(resp.Data)
		if !resp.OK || resp.Delivery != DeliveryHeld || id == "" {
			t.Errorf("outside send lost its receipt: %+v", resp)
		}
		repaintReports(events)
		u := newTestTUI(p)
		tick := func() {
			u.modalMaintenance(time.Now())
			time.Sleep(2 * boxTendGap)
		}
		time.Sleep(emptyBoxHoldBound - time.Second)
		tick()
		if got := repaintReports(events); len(got) != 0 || standing(p) == nil {
			t.Fatal("resolved before the bound")
		}
		time.Sleep(time.Second)
		tick()
		time.Sleep(time.Second)
		tick()
		got := repaintReports(events)
		if len(got) != 1 || standing(p) != nil || f.enters.Load() != 0 {
			t.Fatalf("deadline: %+v, Enters=%d", got, f.enters.Load())
		}
		r := u.receiptState(p.name, id)
		last := recordContaining(t, logs.String(), "text in the box ended")
		if r.State != ReceiptDropped || !strings.Contains(r.Why, "never showed") || !strings.Contains(last, "receipt="+id) || !strings.Contains(last, "never showed") {
			t.Errorf("missing reason or receipt in log: %+v, %s", r, logs.String())
		}
		check := sendCheck{kind: watch.KindSendDelivered}
		result := check.Judge(watch.Watch{Params: map[string]string{"pane": p.name, "receipt": id}}, u.watchWorld(time.Now()))
		if result.True || !result.Never || !strings.Contains(result.Detail, r.Why) {
			t.Fatalf("watch misreported missing Enter: %+v", result)
		}
		if _, err := p.withdrawReceipt(id, "other-rig"); err == nil || !strings.Contains(err.Error(), r.Why) {
			t.Fatalf("withdrawal misreported a typed message: %v", err)
		}
		lines := recordInitechLines(t)
		u.handleAgentEvent(got[0])
		synctest.Wait()
		if len(lines.all()) != 0 {
			t.Fatal("the notice looped into the failed pane")
		}
		// No pane is left to tell: the operator's notice says it.
		if len(u.notifications) != 1 || u.notifications[0].event.Detail != got[0].ToSender || len(u.eventLog) != 1 {
			t.Fatalf("log %+v, notices %+v", u.eventLog, u.notifications)
		}
		if got[0].End != endFailed || !strings.Contains(got[0].ToSender, id) || !strings.Contains(got[0].ToSender, "not submitted") {
			t.Fatalf("missing not-submitted outcome for %q: %+v", id, got[0])
		}
	})
}

// After the model picker closes, the transcript and the top border
// can arrive in a different read from the live prompt.
func TestWithheldDialogRepaint(t *testing.T) {
	const body = "Reply with just the word VIOLET."
	label := s1kdRule + " Project ─"
	for _, tc := range []struct{ name, history, rule string }{
		{"Picker", "❯ /model\r\n  ⎿ Kept model as Haiku\r\n", s1kdRule},
		{"PreviousMessage", "❯ " + body, s1kdRule},
		{"NamedSession", "❯ " + body, label},
		{"NamedPicker", "❯ /model\r\n  ⎿ Kept model as Haiku\r\n", "──────────── my-session ─"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, f, events := delayedComposer(t, body)
				p.setSendFrom("eng5")
				refusal, id := p.enqueueHeldReceipt(body, true, sendAgainWhenDialog)
				p.setSendFrom("")
				if refusal != "" || id == "" {
					t.Fatalf("dialog hold: %q, %q", refusal, id)
				}
				p.drainModalQueue()
				repaintReports(events)
				top := tc.history + "\r\n" + tc.rule
				p.emu.Write([]byte("\x1b[2J\x1b[H" + top))
				if shape, _ := submitFrameRows(emuRowsBlocking(p.emu)); shape != partialBox {
					t.Fatalf("prompt above a lone border read as frame %d", shape)
				}
				lookAtBox(p, 2)
				got := repaintReports(events)
				if f.enters.Load() != 0 || len(got) != 0 || p.book().state(p.name, id).State != ReceiptHeld {
					t.Fatalf("transcript decided the send: %d Enters, reports %+v", f.enters.Load(), got)
				}
				p.emu.Write([]byte("\r\n❯ " + body + "\r\n" + s1kdRule))
				lookAtBox(p, 2)
				synctest.Wait()
				p.emu.Write([]byte("\x1b[2J\x1b[H" + top + "\r\n❯ \r\n" + s1kdRule))
				lookAtBox(p, 2)
				got = repaintReports(events)
				all, _, _ := f.stream()
				if f.enters.Load() != 1 || strings.Count(all, body) != 1 || len(got) != 0 ||
					p.book().state(p.name, id).State != ReceiptTyped {
					t.Fatalf("writes %q, reports %+v", all, got)
				}
			})
		})
	}
}

// A labelled rule can open the next box. It cannot close the
// previous one and authorize Enter on the transcript.
func TestWithheldLabelledRuleCannotCompleteTheBox(t *testing.T) {
	const body = "Reply with just VIOLET."
	rows := []string{s1kdRule, "❯ " + body, s1kdRule + " Project ─"}
	if shape, input := submitFrameRows(rows); shape != partialBox || len(input) != 0 {
		t.Fatalf("labelled rule supplied evidence: shape %d, input %q", shape, input)
	}
	rows[2] = s1kdRule
	if shape, input := submitFrameRows(rows); shape != wholeBox || len(input) != 1 || input[0] != rows[1] {
		t.Fatalf("missing complete frame: shape %d, input %q", shape, input)
	}
}

func TestWithheldIncompleteFrames(t *testing.T) {
	const body = "Reply with just VIOLET."
	for _, tc := range []struct{ name, message, screen string }{
		{"Bare", body, "❯ " + body},
		{"BarePlaceholder", longBody(60), "❯ [Pasted text #1 +59 lines]"},
		{"BareDraft", body, "❯ a different draft"},
		{"OpenBottom", body, s1kdRule + "\r\n❯ " + body},
		{"NoRow", body, "❯ /model\r\n" + s1kdRule + "\r\n" + s1kdRule},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, f, events := delayedComposer(t, tc.message)
				v := pkinSend(p, f.body)
				repaintReports(events)
				nma5Paint(p, tc.screen)
				lookAtBox(p, 3)
				if got := repaintReports(events); standing(p) == nil || len(got) != 0 || f.enters.Load() != 0 {
					t.Fatalf("incomplete frame decided the record: %d Enters, reports %+v", f.enters.Load(), got)
				}
				ageBox(p, emptyBoxHoldBound)
				lookAtBox(p, 1)
				if got := p.book().state(p.name, v.Receipt); got.State != ReceiptDropped || f.enters.Load() != 0 {
					t.Fatalf("deadline receipt %+v", got)
				}
			})
		})
	}
}

func TestWithheldHintWhileWaiting(t *testing.T) {
	for _, hint := range []string{queuedMessagesHint, "Press up to edit queued messa…", `Try "review changes"`} {
		t.Run(hint, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: "Reply with just VIOLET.", shows: "❯ ", screen: narrowFirstEnterScreen,
					after: "❯ ", takes: func(int) bool { return true }}
				p, events := pkinSendRigSized(t, f, 32, 15)
				pkinSend(p, f.body)
				repaintReports(events)
				for _, text := range []string{"draft", hint, hint, "draft", "another draft"} {
					f.paint("❯ " + text)
					lookAtBox(p, 2)
					if xl9Pending(p) == nil {
						t.Fatalf("watch ended on %q", text)
					}
				}
				f.paint("❯ " + f.body)
				lookAtBox(p, 2)
				if got := repaintReports(events); len(got) != 0 || f.enters.Load() != 1 {
					t.Fatalf("after hint: %d Enters, reports %+v", f.enters.Load(), got)
				}
			})
		})
	}
}

// A dialog over our text has its own ten minutes. Then the sender is told
// where the text is, and it stays his to submit.
func TestWithheldDialogDeadline(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f, events := delayedComposer(t, "Reply with just VIOLET.")
		v := pkinSend(p, f.body)
		repaintReports(events)
		renderAskUserQuestionModal(p.emu)
		lookAtBox(p, 1)
		ageBox(p, heldMessageDeadline-time.Second)
		lookAtBox(p, 1)
		if standing(p) == nil {
			t.Fatal("dialog ended the watch early")
		}
		ageBox(p, time.Second)
		lookAtBox(p, 1)
		toldFailed(t, events, "eng2 is at a dialog over your text; peek before you send it again")
		if f.enters.Load() != 0 || p.boxText == nil || !p.boxText.left || p.book().state(p.name, v.Receipt).State != ReceiptUnconfirmed {
			t.Fatalf("dialog deadline: %d Enters, record %+v", f.enters.Load(), p.boxText)
		}
	})
}

func TestWithheldDrainKeepsSenderAndReceipt(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		logs := captureLogs(t)
		p, f, events := delayedComposer(t, "Reply with just RAVEN.")
		p.setSendFrom("eng5")
		refusal, id := p.enqueueHeldReceipt(f.body, true, sendAgainWhenDialog)
		p.setSendFrom("")
		if refusal != "" || id == "" {
			t.Fatalf("fixture hold: %q, %q", refusal, id)
		}
		p.drainModalQueue()
		got := p.book().state(p.name, id)
		if got.State != ReceiptHeld || xl9Pending(p) == nil || strings.Contains(logs.String(), "held message delivered") {
			t.Fatalf("drain ended receipt before Enter: %+v", got)
		}
		check := sendCheck{kind: watch.KindSendDelivered}
		world := newTestTUI(p).watchWorld(time.Now())
		args := map[string]string{"pane": p.name, "receipt": id}
		if err := check.Validate(args, "eng5", world); err != nil {
			t.Fatalf("sender cannot watch the original receipt: %v", err)
		}
		if verdict := check.Judge(watch.Watch{Params: args}, world); verdict.True || verdict.Never || verdict.Unknown {
			t.Fatalf("watch did not wait for Enter: %+v", verdict)
		}
		repaintReports(events)
		f.paint("❯ " + f.body)
		lookAtBox(p, 2)
		synctest.Wait()
		f.paint("❯ ")
		lookAtBox(p, 2)
		if r := p.book().state(p.name, id); r.State != ReceiptTyped || r.From != "eng5" || len(repaintReports(events)) != 0 {
			t.Fatalf("sender or receipt lost: %+v", r)
		}
		if verdict := check.Judge(watch.Watch{Params: args}, world); !verdict.True {
			t.Fatalf("watch missed the late Enter: %+v", verdict)
		}
	})
}

// The same Claude Code install serves the running rigs. The captures replace
// the private header and status fields while preserving the measured box.
func TestWithheldRepaintCorpus(t *testing.T) {
	var labels []string
	for i := 0; i < 86; i++ {
		labels = append(labels, fmt.Sprintf("ROW%03d", i))
	}
	long := "Reply with a numbered list of sixty cloud names, ignoring the labels: " + strings.Join(labels, " ") + " end"
	for _, width := range []int{49, 85} {
		for _, tc := range []struct {
			kind, body string
			match      bool
		}{
			{"idle", "Reply with just MAPLE.", false},
			{"short", "Draft for review only.", true},
			{"long", long, true},
			{"working", long, false},
		} {
			path := filepath.Join("testdata", "claude346", fmt.Sprintf("%s_w%d.txt", tc.kind, width))
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			rows := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
			p, _, _ := proofPaneSized(t, width, len(rows))
			paintRows(t, p, rows)
			ps := newPendingSubmit(tc.body, "bracketed", "")
			for _, first := range []bool{false, true} {
				if got := ps.provesSubmit(p, emuRowsBlocking(p.emu), first); got != tc.match {
					t.Errorf("%s first=%t: submit=%t, want %t", path, first, got, tc.match)
				}
			}
		}
	}
	for _, name := range gavCorpusNames(t) {
		rows, w := corpusFooter(t, name)
		p, _, _ := proofPaneSized(t, w, len(rows))
		paintRows(t, p, rows)
		ps := newPendingSubmit("this sentence never appeared in the captured composer", "bracketed", "")
		if ps.provesSubmit(p, emuRowsBlocking(p.emu), false) {
			t.Errorf("%s: would press Enter on unrelated content", name)
		}
	}
}

func TestWithheldQuietRepaintWhileSendLocked(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f, _ := delayedComposer(t, "Reply with just RAVEN.")
		pkinSend(p, f.body)
		p.sendMu.Lock()
		f.paint("❯ " + f.body)
		p.tendBoxText()
		p.sendMu.Unlock()
		if f.enters.Load() != 0 || standing(p) == nil {
			t.Fatal("the look did not give way to a send")
		}
		// No further output. The next maintenance passes see the final frame.
		var last time.Time
		for range 2 {
			maintainModal([]PaneView{p}, time.Now(), &last)
			time.Sleep(time.Second)
		}
		if f.enters.Load() != 1 {
			t.Fatalf("missed the quiet repaint: %d Enters", f.enters.Load())
		}
	})
}

// A fresh pane's key counter starts at zero. Losing the old pane's input
// history must never authorize an Enter on a restored draft.
func TestWithheldReplacementRetainsOperatorVeto(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "Reply with just RAVEN."
		p, _, events := delayedComposer(t, body)
		v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "eng5"})
		repaintReports(events)
		p.noteOperatorKey()
		next, f, _ := delayedComposer(t, body)
		next.receipts = p.receipts
		f.paint("❯ " + body)
		newTestTUI(p).replacePane(0, next)
		synctest.Wait()
		lookAtBox(next, 2)
		ev := toldFailed(t, events, "may or may not have arrived")
		if r := next.book().state(next.name, v.Receipt); f.enters.Load() != 0 || r.State != ReceiptUnconfirmed || ev.From != "eng5" {
			t.Fatalf("replaced after input: %d Enters, receipt %+v, report %+v", f.enters.Load(), r, ev)
		}
	})
}

func TestWithheldRemovingPaneEndsReceipt(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f, events := delayedComposer(t, "Reply with just RAVEN.")
		v := p.SendTextVerdictFrom(f.body, true, sendOrigin{From: "eng5"})
		repaintReports(events)
		u := newTestTUI(p, testPane("eng5"))
		u.removePaneAt(0)
		synctest.Wait()
		f.paint("❯ " + f.body)
		lookAtBox(p, 2)
		ev := toldFailed(t, events, "was removed: it may or may not have arrived")
		if r := p.book().state(p.name, v.Receipt); r.State != ReceiptUnconfirmed || ev.From != "eng5" || f.enters.Load() != 0 {
			t.Fatalf("removed pane: receipt %+v, report %+v, Enters %d", r, ev, f.enters.Load())
		}
	})
}

func TestWithheldReplacementKeyBaseline(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(fmt.Sprintf("edit=%t", edit), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				const body = "Reply with just RAVEN."
				old, _, _ := delayedComposer(t, body)
				old.noteOperatorKey() // Before the paste, so this key is harmless.
				v := old.SendTextVerdictFrom(body, true, sendOrigin{From: "eng5"})
				next, f, _ := delayedComposer(t, body)
				next.receipts = old.receipts
				newTestTUI(old).replacePane(0, next)
				synctest.Wait()
				if edit {
					next.noteOperatorKey() // Same count as old, different pane.
				}
				f.paint("❯ " + body)
				lookAtBox(next, 2)
				synctest.Wait()
				r := next.book().state(next.name, v.Receipt)
				if edit {
					if f.enters.Load() != 0 || r.State != ReceiptUnconfirmed || !strings.Contains(r.Why, "someone typed") {
						t.Fatalf("input in replacement pane: %d Enters, %+v", f.enters.Load(), r)
					}
				} else if f.enters.Load() != 1 || r.State != ReceiptHeld {
					t.Fatalf("clean replacement pane: %d Enters, %+v", f.enters.Load(), r)
				}
			})
		})
	}
}

func TestWithheldSenderLineSurvivesFullQueue(t *testing.T) {
	for _, scenario := range []string{"deadline", "shutdown"} {
		t.Run(scenario, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				logs := captureLogs(t)
				p, f, events := delayedComposer(t, "Reply with just RAVEN.")
				u := newTestTUI(p, testPane("eng5"))
				defer u.requestQuit()
				u.wireSuspendResume(p)
				v := p.SendTextVerdictFrom(f.body, true, sendOrigin{From: "eng5"})
				checkHeld(t, p, v, notSeenYet)
				repaintReports(events)
				for range cap(events) {
					p.eventCh <- AgentEvent{Detail: "earlier event"}
				}
				// Ordinary events keep their nonblocking, best-effort path.
				p.reportEvent(AgentEvent{From: "eng5", ToSender: "unrelated report"})
				ageBox(p, emptyBoxHoldBound)
				lookAtBox(p, 2) // the first empty look can be a repaint
				synctest.Wait()
				if scenario == "shutdown" {
					u.requestQuit()
					synctest.Wait()
					r := p.book().state(p.name, v.Receipt)
					last := recordContaining(t, logs.String(), "text in the box ended")
					if r.State != ReceiptDropped || r.Why == "" || !strings.Contains(last, "receipt="+v.Receipt) {
						t.Fatalf("shutdown lost the final verdict: %+v, %s", r, last)
					}
				}
				for range cap(events) {
					if ev := <-events; ev.Detail != "earlier event" {
						t.Fatalf("overwrote a queued event: %+v", ev)
					}
				}
				got := repaintReports(events)
				if scenario == "shutdown" {
					if len(got) != 0 {
						t.Fatalf("sender event outlived its window: %+v", got)
					}
					return
				}
				if len(got) != 1 || got[0].From != "eng5" || !strings.Contains(got[0].ToSender, v.Receipt) ||
					!strings.Contains(got[0].ToSender, "not submitted") {
					t.Fatalf("lost or duplicated sender outcome for %s: %+v", v.Receipt, got)
				}
			})
		})
	}
}
