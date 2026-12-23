package tui

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Drive the receiving action, including the same audit and reply as a CLI call.
func keyCall(t *testing.T, tu *TUI, req IPCRequest) IPCResponse {
	t.Helper()
	req.Action = "keystroke"
	return dndCall(t, func(c net.Conn) { dispatchIPC(tu, c, req, nil) })
}

func keyCaller(name string) func(net.Conn, IPCRequest) (string, error) {
	return func(net.Conn, IPCRequest) (string, error) { return name, nil }
}

func TestKeystrokeRejectsRawAndMixedCalls(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		tu := newTestTUI(p)
		tu.keystrokeIdentify = keyCaller("super")
		for _, req := range []IPCRequest{
			{Target: p.name, Text: "down"},
			{Target: p.name, Keys: []string{"down"}, Text: "anything"},
			{Target: p.name, Keys: []string{"down"}, Enter: true},
			{Target: p.name, Keys: []string{"down"}, Items: []string{"ignored"}},
			{Target: p.name, Keys: []string{"down", "BAD-NAME"}},
			{Target: "BAD-NAME\nforged", Keys: []string{"down"}},
			{Target: p.name},
		} {
			logs := captureLogs(t)
			r := keyCall(t, tu, req)
			synctest.Wait()
			out := logs.String()
			if r.OK || r.Delivery != DeliveryNotDelivered || r.Error == "" || strings.ContainsAny(r.Error, "\r\n") || a.cursor != 0 {
				t.Errorf("invalid call got %+v, cursor %d", r, a.cursor)
			}
			for _, field := range []string{"from=", "to=", "keys=", "before=", "after=", "result="} {
				if !strings.Contains(out, field) || strings.Contains(out, "BAD-NAME") {
					t.Errorf("unsafe or missing %s: %q", field, out)
					break
				}
			}
		}
	})
}

func TestKeystrokeCompleteAccountFrame(t *testing.T) {
	rows := lvxwFixture(t, "keystroke/claude-account-dialog-w62.txt")
	for i := range rows {
		cut := append(append([]string{}, rows[:i]...), rows[i+1:]...)
		if readAccountDialog(cut) != nil {
			t.Errorf("missing row %d still authorizes navigation", i)
		}
	}
	for _, bad := range []string{"Approve a change", "Copy to wrong@example.invalid and continue", "❯ Exit Claude Code"} {
		copyRows := append([]string{}, rows...)
		copyRows[len(rows)-2] = "    " + bad
		if readAccountDialog(copyRows) != nil {
			t.Errorf("unexpected label accepted")
		}
	}
}

func TestKeystrokeStopsOnUnexpectedSelection(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		a.f.key = func(b string) {
			if b == "\x1b[B" {
				a.read(b)
			}
			a.read(b)
		}
		v := keystrokeSequence(p, []string{"down", "enter"}, lzbuSuper)
		synctest.Wait()
		if got, _ := a.answer(); v.Outcome != DeliveryNotDelivered || got != "" || !strings.Contains(v.Reason, "1 of 2") {
			t.Fatalf("cursor jumped two rows: %+v, chosen %q", v, got)
		}
	})
}

func TestKeystrokeRechecksLiveSender(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		tu := newTestTUI(p)
		tu.keystrokeIdentify = func(net.Conn, IPCRequest) (string, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.cursor == 0 {
				return "super", nil
			}
			return "eng1", nil
		}
		r := keyCall(t, tu, IPCRequest{Target: p.name, From: "super", Keys: []string{"down", "down", "enter"}})
		synctest.Wait()
		if r.OK || a.cursor != 1 || a.chosen != "" || !strings.Contains(r.Error, "1 of 3") {
			t.Fatalf("sender lost right: %+v, cursor %d", r, a.cursor)
		}
	})
}

func TestKeystrokeStopsOnTypingDuringSettle(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		time.AfterFunc(keystrokeSettle/2, p.noteOperatorKey)
		v := keystrokePane(p, "down", lzbuSuper)
		synctest.Wait()
		if v.Outcome != DeliveryNotDelivered || a.cursor != 0 {
			t.Fatalf("operator typed: %+v cursor %d", v, a.cursor)
		}
	})
}

func TestKeystrokeExactDraftOnce(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		for _, c := range []struct {
			text   string
			edited bool
			want   string
		}{
			{"fix  tests", false, ""}, {"fix tests", true, ""}, {"fix tests", false, "\r"},
		} {
			p, typed := l67zAt(t, "agy", l67zFixture(t, "local-agy-1512-w40-draft"))
			p.untakenText = c.text
			if c.edited {
				p.noteOperatorKey()
				time.Sleep(keystrokeOperatorQuiet()) // Advance the bubble clock past the typing hold.
			}
			v := keystrokePane(p, "enter", lzbuSuper)
			again := keystrokePane(p, "enter", lzbuSuper)
			synctest.Wait()
			if (v.Outcome == DeliveryDelivered) != (c.want != "") || again.Outcome == DeliveryDelivered || typed() != c.want {
				t.Errorf("text %q edited %t: %+v then %+v, typed %q", c.text, c.edited, v, again, typed())
			}
		}
	})
}

func TestKeystrokeNoOperatorProofFromRigFile(t *testing.T) {
	rig := &rigPaneKey{secret: make([]byte, paneKeyBytes)}
	p, typed := r0q14At(t, "haiku310_write_prompt.txt")
	tu := newTestTUI(p)
	tu.keystrokeIdentify = func(_ net.Conn, req IPCRequest) (string, error) {
		return keystrokeCallerFrom(connIdentity{}, walkOrphan, req.PaneKey, []string{"super"}, rig)
	}
	r := keyCall(t, tu, IPCRequest{Target: p.name, From: operatorSender, PaneKey: rig.paneKeyFor(operatorSender), Keys: []string{"enter"}})
	checkKeyBytes(t, r, typed(), "")
}

func TestKeystrokeAuditNeverIncludesAnOption(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		logs := captureLogs(t)
		p, _ := lzbuAccountRig(t, 62, []string{"PRIVATE-VALUE", "Change login", lzbuAccountLabels[2]})
		v := keystrokePane(p, "enter", lzbuSuper)
		if v.Outcome != DeliveryNotDelivered || strings.Contains(logs.String()+v.Reason, "PRIVATE-VALUE") || !strings.Contains(logs.String(), "refused") {
			t.Fatal("unexpected label disclosed or not refused")
		}
	})
}

// Every locally held shape faces both a false sender and a real agent with
// no outstanding send. Neither may turn a quoted prompt or a draft into input.
func TestKeystrokeCorpus(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		count := 0
		for _, pattern := range []string{"footer_corpus/*.txt", "agent_send/*.txt", "codex/*/*.txt", "haiku*.txt", "fable*.txt", "opus*.txt", "inject_unknown*.txt", "claude*/*.txt", "keystroke/*.txt"} {
			paths, err := filepath.Glob(filepath.Join("testdata", pattern))
			if err != nil || len(paths) == 0 {
				t.Fatalf("no captures for %s: %v", pattern, err)
			}
			for _, path := range paths {
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				rows := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
				var p *Pane
				var typed func() string
				switch {
				case strings.Contains(path, "codex"):
					p, typed = l67zAt(t, "codex", rows)
				case strings.Contains(path, "grok"):
					p, typed = l67zAt(t, "grok", rows)
				case strings.Contains(path, "agy"):
					p, typed = l67zAt(t, "agy", rows)
				default:
					p, _, typed = r0q9Pane(t, "a")
					r0q14Paint(t, p, rows)
				}
				tu := newTestTUI(p)
				tu.keystrokeIdentify = keyCaller("eng1")
				for _, k := range []string{"down", "enter", "backspace", "1", "space"} {
					r := keyCall(t, tu, IPCRequest{Target: p.name, From: "super", Keys: []string{k}})
					if r.OK || r.Delivery != DeliveryNotDelivered || r.Error == "" || strings.ContainsAny(r.Error, "\r\n") {
						t.Fatalf("%s %s: %+v", path, k, r)
					}
				}
				synctest.Wait()
				if typed() != "" {
					t.Fatalf("%s wrote %q", path, typed())
				}
				count++
			}
		}
		t.Logf("checked %d capture cases", count)
	})
}

// Verify a real socket's peer walk, including a live process that has been
// relabelled. No process has to be started to make this test the peer.
func TestKeystrokeCurrentPaneOverSocket(t *testing.T) {
	for _, launch := range []string{"eng1", "super"} {
		source := testPane("super")
		source.cfg.Name = launch
		source.pid = os.Getpid()
		target, _, typed := r0q9Pane(t, "other")
		rows := lvxwFixture(t, "keystroke/claude-account-dialog-w62.txt")
		r0q14Paint(t, target, rows)
		app := newTestTUI(source, target)
		r := refusalOverSocket(t, app, IPCRequest{Action: "keystroke", Target: "other", Keys: []string{"enter"}, From: "super"})
		if launch == "super" {
			if r.OK || !strings.Contains(r.Error, "Exit Claude Code") || typed() != "" {
				t.Fatalf("current super: %+v, bytes %q", r, typed())
			}
		} else if r.OK || strings.Contains(r.Error, "Exit Claude Code") || typed() != "" {
			t.Fatalf("renamed pane: %+v, bytes %q", r, typed())
		}
	}
}

func TestKeystrokeRequiresParsedOutput(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		p.outputPending.Store(true)
		v := keystrokePane(p, "down", lzbuSuper)
		synctest.Wait()
		if v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "kept changing") || a.cursor != 0 {
			t.Fatalf("unparsed output: %+v, cursor %d", v, a.cursor)
		}
	})
}

func TestKeystrokeDrainRejectsStaleFrame(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		for _, change := range []string{"output", "typing", "dialog", "dnd"} {
			p, _, typed := r0q9Pane(t, "a")
			r0q14Paint(t, p, lvxwFixture(t, "keystroke/claude-account-dialog-w62.txt"))
			// Hold the drain until after the read. A PTY write cannot be recalled
			// once it starts, so a queued key must be checked at the drain.
			p.input.draining = true
			done := make(chan SendVerdict, 1)
			go func() { done <- keystrokePane(p, "down", lzbuSuper) }()
			synctest.Wait()
			if len(p.input.q) != 1 {
				t.Fatal("the key did not reach the queue")
			}
			switch change {
			case "output":
				p.markFrameChanged()
			case "typing":
				p.noteOperatorKey()
			case "dialog":
				p.latchDialogOpen("Claude needs your permission")
			case "dnd":
				p.mu.Lock()
				p.dnd = true
				p.mu.Unlock()
			}
			p.drainInput()
			if v := <-done; v.Outcome != DeliveryNotDelivered || typed() != "" {
				t.Fatalf("%s overtook a key: %+v, typed %q", change, v, typed())
			}
		}
	})
}

func TestKeystrokeRealSendProof(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const msg = "One small message"
		for _, family := range []string{"codex", "generic"} {
			file, hint := "local-codex-0170-idle", codexHint
			if family == "generic" {
				file, hint = "local-agy-1511-idle", agyHint
			}
			idle := agentCapture(t, file)
			app, p, f := agentCaptureRig(t, family, idle)
			f.body, f.shows = msg, strings.Replace(idle, hint, msg, 1)
			f.takes = func(int) bool { return false }
			v := v69Send(t, app, p.Name(), msg, true)
			if v.Delivery != DeliveryHeld {
				t.Fatalf("%s: %+v", family, v)
			}
			synctest.Wait()
			n := f.enters.Load()
			app.keystrokeIdentify = keyCaller("eng1")
			r := keyCall(t, app, IPCRequest{Target: p.name, Keys: []string{"enter"}})
			synctest.Wait()
			if !r.OK || f.enters.Load() != n+1 {
				t.Fatalf("%s: %+v, got %d enters after %d", family, r, f.enters.Load(), n)
			}
		}
	})
}

// Keep the captured 32-column frames. Only the draft changes. The child
// ignores the send's Enter so a later IPC key has to prove the entire box.
func TestKeystrokeWrappedAgentDraft(t *testing.T) {
	for _, seat := range []struct {
		name, family, capture string
		width                 int
	}{
		{"agy", "generic", "local-agy-1512-w32", 28},
		{"codex", "codex", "local-codex-0170-w32", 30},
		{"grok", "generic", "local-grok-w32", 24},
	} {
		idle := agentCapture(t, seat.capture+"-idle")
		if seat.name != "grok" {
			t.Run(seat.name+"/placeholder", func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					p, typed := l67zAt(t, seat.name, rowsOf(idle))
					// Even a send whose text equals the visible hint cannot own it.
					p.untakenText = strings.Join(p.readAgentFrame().draftRows, "\n")
					v := keystrokePane(p, "enter", lzbuSuper)
					synctest.Wait()
					if p.untakenText == "" || v.Outcome != DeliveryNotDelivered || typed() != "" {
						t.Fatalf("placeholder got %+v, typed %q", v, typed())
					}
				})
			})
		}
		box := func(display string) string {
			if display == "" {
				return idle
			}
			if seat.name != "grok" {
				return strings.Replace(agentCapture(t, seat.capture+"-draft"), "fix tests", strings.ReplaceAll(display, "\n", "\n  "), 1)
			}
			rows := strings.Split(display, "\n")
			prompt := "❯"
			for i, row := range rows {
				rows[i] = fmt.Sprintf(" │ %s %-25s│", prompt, row)
				prompt = " "
			}
			return strings.Replace(idle, " │ ❯ "+strings.Repeat(" ", 25)+"│", strings.Join(rows, "\n"), 1)
		}
		const path = "src/internal/example/long/directory/reader.go"
		for _, tc := range []struct {
			name, body, display string
			allow               bool
		}{
			{"two lines", "first line\nsecond line", "first line\nsecond line", true},
			{"blank line", "first\n\nlast", "first\n\nlast", true},
			{"split path", path, path[:seat.width] + "\n" + path[seat.width:], true},
			{"soft wrap", "one two three", "one two\nthree", true},
			{"indented", "one\n  two", "one\n  two", true},
			{"changed", "one two", "one\ntoo", false},
			{"partial", "one two three", "one\ntwo", false},
			{"extended", "one two", "one\ntwo three", false},
			{"moved break", "one two\nthree", "one\ntwo three", false},
			{"missing blank", "one\n\ntwo", "one\ntwo", false},
			{"extra blank", "one  two", "one\n\ntwo", false},
			{"added indent", "one two", "one\n  two", false},
			{"empty", "one two", "", false},
		} {
			t.Run(seat.name+"/"+tc.name, func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					app, p, child, _ := narrowRig(t, seat.family, idle, 32)
					if seat.name == "grok" {
						p.cfg.Command = []string{"grok"}
					}
					child.takes = func(int) bool { return false }
					if tc.allow {
						child.shows = box(tc.display)
					} else {
						child.shows = box(tc.body)
					}
					v := v69Send(t, app, p.name, tc.body, true)
					synctest.Wait()
					before := child.enters.Load()
					if v.Delivery != DeliveryHeld || before == 0 || p.boxText == nil || p.boxText.msg.Text != tc.body {
						t.Fatalf("send did not leave its own draft: %+v, %d Enters", v, before)
					}
					if !tc.allow {
						child.paint(box(tc.display))
					}
					app.keystrokeIdentify = keyCaller("eng1")
					req := IPCRequest{Target: p.name, Keys: []string{"enter"}}
					first := keyCall(t, app, req)
					again := keyCall(t, app, req)
					synctest.Wait()
					got := child.enters.Load() - before
					if tc.allow {
						// The agent ignored the first key: the box still holds
						// exactly the sender's text, so it may press again.
						if !first.OK || first.Delivery != DeliveryDelivered || !again.OK || got != 2 {
							t.Fatalf("untouched draft: %+v then %+v, got %d manual Enters", first, again, got)
						}
						return
					} else if first.OK || first.Delivery != DeliveryNotDelivered || first.Error == "" ||
						strings.ContainsAny(first.Error, "\r\n") || got != 0 {
						t.Fatalf("changed draft: %+v, got %d manual Enters", first, got)
					}
					if again.OK || again.Delivery != DeliveryNotDelivered {
						t.Fatalf("second Enter: %+v", again)
					}
				})
			})
		}
	}
}

func withheldKeyRig(t *testing.T, body string) (*Pane, *pkinFake, <-chan AgentEvent, string) {
	t.Helper()
	p, f, events := delayedComposer(t, body)
	v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "eng5"})
	if v.Outcome != DeliveryHeld || v.Receipt == "" || p.book().state(p.name, v.Receipt).State != ReceiptHeld {
		t.Fatalf("expected a live withheld send: %+v", v)
	}
	repaintReports(events)
	return p, f, events, v.Receipt
}

func TestKeystrokeSettlesWithheldReceipt(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "one withheld message"
		p, child, events, id := withheldKeyRig(t, body)
		rule := strings.Repeat("─", 80)
		r0q14Paint(t, p, []string{"✻ Done.", rule, "❯ " + body, rule, "  ⏵⏵ bypass permissions on", ""})
		tu := newTestTUI(p)
		tu.keystrokeIdentify = keyCaller("eng1")
		v := keyCall(t, tu, IPCRequest{Target: p.name, Keys: []string{"enter"}})
		lookAtBox(p, 2)
		if got := p.book().state(p.name, id); !v.OK || child.enters.Load() != 1 || standing(p) == nil || got.State != ReceiptHeld {
			t.Fatalf("reply %+v, Enters %d, receipt %+v before the text is gone", v, child.enters.Load(), got)
		}
		r0q14Paint(t, p, []string{"✻ Done.", rule, "❯ ", rule, "  ⏵⏵ bypass permissions on", ""})
		lookAtBox(p, 2)
		out, state := repaintReports(events), p.book().state(p.name, id)
		if child.enters.Load() != 1 || standing(p) != nil || state.State != ReceiptTyped || len(out) != 0 {
			t.Fatalf("Enters %d, receipt %+v, reports %+v", child.enters.Load(), state, out)
		}
	})
}

// A key that did not reach the agent is no Enter: the text stays, unsubmitted,
// and its sender is told nothing yet.
func TestKeystrokeWithheldKeyThatFailsCountsForNothing(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "one withheld message"
		p, child, events, id := withheldKeyRig(t, body)
		rule := strings.Repeat("─", 80)
		r0q14Paint(t, p, []string{"✻ Done.", rule, "❯ " + body, rule, "  ⏵⏵ bypass permissions on", ""})
		p.input.draining = true
		done := make(chan SendVerdict, 1)
		go func() { done <- keystrokePane(p, "enter", lzbuSuper) }()
		synctest.Wait()
		if len(p.input.q) != 1 {
			t.Fatal("the key did not reach the queue")
		}
		p.ptmx.Close()
		p.drainInput()
		v := <-done
		b := standing(p)
		if v.Outcome != DeliveryNotDelivered || child.enters.Load() != 0 || b == nil || b.enters != 0 ||
			p.book().state(p.name, id).State != ReceiptHeld || len(repaintReports(events)) != 0 {
			t.Fatalf("%+v, Enters %d, record %+v", v, child.enters.Load(), b)
		}
	})
}

func TestKeystrokeClaudeWholeBody(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "complete original text with a final word"
		for _, draft := range []string{body, strings.TrimSuffix(body, " word"), body + " edited", ""} {
			p, f, _, _ := withheldKeyRig(t, body)
			// The shared frame reader requires the upper rule below row zero.
			// A clipped frame at row zero never proves a complete draft.
			f.paint("❯ " + draft)
			if v := keystrokePane(p, "enter", lzbuSuper); v.Outcome == DeliveryDelivered {
				t.Fatal("clipped box received Enter")
			}
			r0q14Paint(t, p, []string{"✻ Done.", strings.Repeat("─", 80), "❯ " + draft, strings.Repeat("─", 80), "  ⏵⏵ bypass permissions on", ""})
			v := keystrokePane(p, "enter", lzbuSuper)
			synctest.Wait()
			if draft == body {
				if v.Outcome != DeliveryDelivered || f.enters.Load() != 1 || standing(p) == nil || standing(p).enters != 1 {
					t.Fatalf("exact send: %+v", v)
				}
			} else if v.Outcome != DeliveryNotDelivered || f.enters.Load() != 0 {
				t.Fatalf("unproven draft: %+v", v)
			}
		}
	})
}

func TestKeystrokeWrappedClaudeDraft(t *testing.T) {
	first := strings.Repeat("a", 78)
	last := strings.Repeat("b", 42)
	words := strings.Repeat("alpha ", 12) + "bravo"
	for _, tc := range []struct {
		name, body string
		rows       []string
		allow      bool
	}{
		{"two rows", first + last, []string{first, last}, true},
		{"three rows", words + " " + first + last, []string{words, "  " + first, "  " + last}, true},
		{"hard break then wrap", words + "\n" + first + last, []string{words, first, last}, true},
		{"blank line", words + "\n\n" + last, []string{words, "", last}, true},
		{"changed letter", first + last, []string{first, "c" + last[1:]}, false},
		{"added word", first + last, []string{first, last + " extra"}, false},
		{"lost word", first + last + " extra", []string{first, last}, false},
		{"changed interior space", words + " " + last, []string{strings.Replace(words, " ", "  ", 1), last}, false},
		{"misplaced break", first + last[:10] + "\n" + last[10:], []string{first, last}, false},
		{"extra blank row", first + last, []string{first, "", last}, false},
		{"captured prompt", "Draft for review only.", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, child, _, _ := withheldKeyRig(t, tc.body)
				rows := tc.rows
				if rows == nil {
					rows = lvxwFixture(t, "claude346/short_w49.txt")
				} else {
					rule := strings.Repeat("─", 80)
					rows = append([]string{"✻ Done.", rule, "❯ " + rows[0]}, rows[1:]...)
					rows = append(rows, rule, "  ⏵⏵ bypass permissions on", "")
				}
				r0q14Paint(t, p, rows)
				v := keystrokePane(p, "enter", lzbuSuper)
				synctest.Wait()
				if tc.allow {
					if b := standing(p); v.Outcome != DeliveryDelivered || child.enters.Load() != 1 || b == nil || b.enters != 1 {
						t.Fatalf("untouched draft: %+v, Enter count %d", v, child.enters.Load())
					}
				} else if v.Outcome != DeliveryNotDelivered || child.enters.Load() != 0 || xl9Pending(p) == nil {
					t.Fatalf("changed draft: %+v, Enter count %d", v, child.enters.Load())
				}
			})
		})
	}
}

func TestKeystrokePeerJudgesItsOwnDialog(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		d := &Daemon{panes: []*Pane{p}}
		cmd := ControlCmd{Target: p.name, From: "super", Keys: []string{"down", "down", "enter"}}
		for _, change := range []func(*ControlCmd){
			func(c *ControlCmd) { c.From = "" },
			func(c *ControlCmd) { c.From = operatorSender },
			func(c *ControlCmd) { c.Text = "y" },
			func(c *ControlCmd) { c.Keys = []string{"enter"} },
		} {
			bad := cmd
			change(&bad)
			r := d.keystrokeControl(bad)
			synctest.Wait()
			if r.OK || r.Delivery != DeliveryNotDelivered || r.Error == "" || a.cursor != 0 || a.chosen != "" || (bad.From == "" && !strings.Contains(r.Error, "sending pane")) {
				t.Fatalf("bad request: %+v", r)
			}
		}
		r := d.keystrokeControl(cmd)
		synctest.Wait()
		if !r.OK || a.chosen != lzbuAccountLabels[2] {
			t.Fatalf("authorized peer: %+v, chose %q", r, a.chosen)
		}
	})
}

func TestKeystrokeRejectsRawWirePayload(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		app := newTestTUI(p)
		app.keystrokeIdentify = keyCaller("super")
		for _, suffix := range []string{`,"raw":"bad"`, `,"bytes":[13]`, `,"keys":["down"]`, ``} {
			raw := []byte(`{"action":"keystroke","target":"eng2","keys":["down"]` + suffix + "}")
			var req IPCRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				t.Fatal(err)
			}
			r := dndCall(t, func(c net.Conn) { dispatchIPC(app, c, req, raw) })
			synctest.Wait()
			if suffix != "" {
				if r.OK || a.cursor != 0 || r.Error == "" {
					t.Fatalf("unexpected payload accepted: %+v cursor %d", r, a.cursor)
				}
			} else if !r.OK || a.cursor != 1 {
				t.Fatalf("plain call: %+v cursor %d", r, a.cursor)
			}
		}
	})
}

func TestKeystrokeRateLimitByEffect(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		logs := captureLogs(t)
		for i := 0; i < 20; i++ {
			key := "down"
			if i%2 == 1 {
				key = "up"
			}
			if v := keystrokePane(p, key, lzbuSuper); v.Outcome != DeliveryDelivered {
				t.Fatalf("key %d: %+v", i+1, v)
			}
		}
		for range 2 {
			if v := keystrokePane(p, "down", lzbuSuper); v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "too many keys") {
				t.Fatalf("over limit: %+v", v)
			}
		}
		synctest.Wait()
		if a.cursor != 0 || strings.Count(logs.String(), "too many keys") != 1 {
			t.Fatal("cooldown typed or logged more than once")
		}
		time.Sleep(keystrokeCoolDown) // synctest clock
		if v := keystrokePane(p, "down", lzbuSuper); v.Outcome != DeliveryDelivered || a.cursor != 1 {
			t.Fatalf("after cooldown: %+v", v)
		}
	})
}

// A daemon must never fall back to a same-named local pane for another host.
func TestKeystrokeDaemonHonorsHost(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		d := newTestDaemon(t)
		d.project.PeerName = "local"
		d.panes = []*Pane{p}
		d.identifySender = fromPane("super")
		for _, host := range []string{"other", "local"} {
			r := dndCall(t, func(c net.Conn) {
				dispatchIPC(d, c, IPCRequest{Action: "keystroke", Host: host, Target: p.name, Keys: []string{"down"}}, nil)
			})
			synctest.Wait()
			if host == "other" && (r.OK || r.Error == "" || a.cursor != 0) {
				t.Fatalf("key to another host: %+v cursor %d", r, a.cursor)
			}
			if host == "local" && (!r.OK || a.cursor != 1) {
				t.Fatalf("key to own host: %+v cursor %d", r, a.cursor)
			}
		}
	})
}

func TestKeystrokeIncompleteFramesAtCorpusSizes(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		rows := lvxwFixture(t, "keystroke/claude-account-dialog-w62.txt")
		for _, size := range [][2]int{{34, 18}, {110, 10}, {32, 18}, {40, 18}} {
			p, _, typed := r0q9Pane(t, "a")
			p.emu.Resize(size[0], size[1])
			// A short pane loses the top of the dialog. Narrow panes wrap its rows.
			start := 0
			if size[1] == 10 {
				start = 2
			}
			lvxwPaint(p, rows[start:])
			kind := keystrokeClassify(p).kind
			if kind != kindDialog && kind != kindUnknown {
				t.Fatalf("%v: partial dialog read as %s", size, kind)
			}
			for _, key := range []string{"down", "enter"} {
				v := keystrokePane(p, key, lzbuSuper)
				if v.Outcome != DeliveryNotDelivered || v.Reason == "" || typed() != "" {
					t.Fatalf("%v %s: %+v, typed %q", size, key, v, typed())
				}
			}
		}
	})
}

func TestKeystrokeUntrustedFieldsCannotForgeLogs(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, _, typed := r0q9Pane(t, "a")
		tu := newTestTUI(p)
		tu.keystrokeIdentify = keyCaller("eng1")
		logs := captureLogs(t)
		const attack = "x\nFORGED-LINE\x1b[2J"
		for _, req := range []IPCRequest{
			{Target: "a", From: attack, Keys: []string{"down"}},
			{Target: attack, Keys: []string{"enter"}},
			{Target: "a", Keys: []string{attack}},
		} {
			if r := keyCall(t, tu, req); r.OK || r.Error == "" || strings.ContainsAny(r.Error, "\r\n\x1b") || typed() != "" {
				t.Fatalf("unsafe refusal: %+v", r)
			}
		}
		out := logs.String()
		if strings.Contains(out, "FORGED-LINE") || strings.Count(out, "[keystroke] keys") != 3 || strings.Count(out, "from=eng1") != 3 {
			t.Fatalf("expected three sanitized refusals: %q", out)
		}
	})
}

func TestKeystrokeForeignSuperHasNoGrant(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		foreign := &rigPaneKey{secret: []byte("foreign-fixture")}
		local := &rigPaneKey{secret: []byte("local-fixture")}
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		tu := newTestTUI(p)
		logs := captureLogs(t)
		for _, c := range []struct {
			end walkEnd
			rig *rigPaneKey
			ok  bool
		}{
			{walkOtherInitech, foreign, false},
			{walkOtherInitech, local, false},
			{walkOrphan, foreign, false},
			{walkOrphan, local, true},
		} {
			tu.keystrokeIdentify = func(_ net.Conn, r IPCRequest) (string, error) {
				return keystrokeCallerFrom(connIdentity{}, c.end, r.PaneKey, []string{"super"}, local)
			}
			r := keyCall(t, tu, IPCRequest{Target: p.name, From: "super", PaneKey: c.rig.paneKeyFor("super"), Keys: []string{"down", "down", "enter"}})
			synctest.Wait()
			if r.OK != c.ok || (!c.ok && (a.cursor != 0 || a.chosen != "" || r.Error == "")) || (c.ok && a.chosen != lzbuAccountLabels[2]) {
				t.Fatalf("walk %d: %+v cursor %d", c.end, r, a.cursor)
			}
		}
		if strings.Count(logs.String(), "from=super source=other-rig") != 3 || strings.Count(logs.String(), "from=super source=pane") != 1 {
			t.Fatal("the log must distinguish the three other-rig refusals from the local answer")
		}
	})
}

func TestKeystrokeScrolledCodexIsNotWhole(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		rows := l67zFixture(t, "codex-0177-scroll-5")
		p, typed := l67zAt(t, "codex", rows)
		f := p.readAgentFrame()
		if !f.codexScrolled || f.draft == "" || f.busy || f.dialog {
			t.Fatalf("fixture lost scrolled draft (scrolled %t, busy %t, dialog %t)", f.codexScrolled, f.busy, f.dialog)
		}
		p.untakenText = f.draft
		if v := keystrokePane(p, "enter", lzbuSuper); v.Outcome != DeliveryNotDelivered || typed() != "" {
			t.Fatalf("visible suffix submitted: %+v", v)
		}
	})
}

// The text moves to the new pane with its record, and the key on exactly it
// goes in there. Edited before the replacement, nothing of ours is left.
func TestKeystrokeReplacementCannotRestoreAnEditedDraft(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "one withheld message"
		for _, edited := range []bool{true, false} {
			old, _, _, _ := withheldKeyRig(t, body)
			if edited {
				old.noteOperatorKey()
			}
			next, _, typed := r0q9Pane(t, old.name)
			next.receipts = old.receipts
			newTestTUI(old).replacePane(0, next)
			synctest.Wait()
			if (standing(next) != nil) == edited {
				t.Fatalf("incorrect transfer on replacement, edited=%t", edited)
			}
			r0q14Paint(t, next, []string{"✻ Done.", strings.Repeat("─", 80), "❯ " + body, strings.Repeat("─", 80), "  ⏵⏵ bypass permissions on", ""})
			v := keystrokePane(next, "enter", lzbuSuper)
			synctest.Wait()
			if edited && (v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "no send left") || typed() != "") {
				t.Fatalf("an edited draft in the new pane: %+v, bytes %q", v, typed())
			}
			if !edited && (v.Outcome != DeliveryDelivered || typed() != "\r") {
				t.Fatalf("our text in the new pane: %+v, bytes %q", v, typed())
			}
		}
	})
}

func TestKeystrokeUnknownPromptBelowDraft(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "one withheld message"
		rule := strings.Repeat("─", 80)
		for _, last := range []string{"New choice [yes/no]", "❯ Activate", "  ⏵⏵ bypass permissions on"} {
			p, child, _, _ := withheldKeyRig(t, body)
			r0q14Paint(t, p, []string{"✻ Done.", rule, "❯ " + body, rule, last, ""})
			v := keystrokePane(p, "enter", lzbuSuper)
			synctest.Wait()
			if strings.HasPrefix(last, "  ⏵⏵") {
				if v.Outcome != DeliveryDelivered || child.enters.Load() != 1 {
					t.Errorf("intact composer: %+v, Enters %d", v, child.enters.Load())
				}
			} else if v.Outcome != DeliveryNotDelivered || child.enters.Load() != 0 {
				t.Errorf("unexpected prompt: %+v, Enters %d", v, child.enters.Load())
			}
		}
	})
}

func TestKeystrokeAuditTracksEachKeyWithoutLabels(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 62, lzbuAccountLabels)
		logs := captureLogs(t)
		v := keystrokeSequence(p, []string{"down", "enter"}, lzbuSuper)
		synctest.Wait()
		if v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "Change login") || a.chosen != "" {
			t.Fatalf("expected refusal on Change login, got %+v", v)
		}
		out := logs.String()
		if strings.Contains(out, "Change login") || strings.Contains(out, "Copy to") ||
			!strings.Contains(out, "before=account,account") || !strings.Contains(out, "after=account,account") ||
			!strings.Contains(out, "keys=down,enter") || !strings.Contains(out, "refused") {
			t.Errorf("expected kinds for both keys and no option text, got %q", out)
		}
	})
}
