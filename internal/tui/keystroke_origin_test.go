package tui

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func keystrokeSequence(p *Pane, keys []string, o sendOrigin) SendVerdict {
	source := keyPane
	if o.From == operatorSender {
		source = keyApp
	}
	return keystrokeVerified(p, keys, keyOrigin{sendOrigin: o, source: source}, nil)
}

// Exercise the same walk outcomes the socket receiver sees. No real process
// or rig key is needed. Only the fixture stamps differ between callers.
func keyWalk(end walkEnd, name string) func(net.Conn, IPCRequest) (string, error) {
	return func(_ net.Conn, req IPCRequest) (string, error) {
		return keystrokeCallerFrom(connIdentity{agent: name}, end, req.PaneKey, []string{"eng1"}, nil)
	}
}

func checkKeyBytes(t *testing.T, r IPCResponse, got, want string) {
	t.Helper()
	if got != want || (want != "" && (!r.OK || r.Delivery != DeliveryDelivered || r.Error != "")) ||
		(want == "" && (r.OK || r.Delivery != DeliveryNotDelivered || r.Error == "" || strings.ContainsAny(r.Error, "\r\n"))) {
		t.Fatalf("reply %+v, child got %q, want %q", r, got, want)
	}
}

// Terminal and script have the same stamp. The hidden agent has that stamp
// too, but the receiving window still sees the agent's process.
func TestKeystrokeCallerScreens(t *testing.T) {
	for _, caller := range []struct {
		name, stamp, key string
		end              walkEnd
		box, prompt      bool
	}{
		{"terminal", outsideSender, "", walkOrphan, true, true},
		{"script", outsideSender, "", walkOrphan, true, true},
		{"other", "eng1", "foreign-fixture", walkOtherInitech, true, false},
		{"own", "eng1", "", walkPane, false, false},
		{"hidden", outsideSender, "", walkPane, false, false},
		{"app", operatorSender, "", walkOrphan, true, true},
	} {
		for _, screen := range []struct {
			name, file string
			allow      bool
		}{
			{"empty", "local-agy-1512-w40-idle", caller.box},
			{"untaken", "local-agy-1512-w40-draft", true},
			{"edited", "local-agy-1512-w40-draft", caller.box},
			{"permission", "haiku310_write_prompt.txt", caller.prompt},
			{"account", "keystroke/claude-account-dialog-w62.txt", caller.prompt},
			{"trust", "haiku316_trust_w100.txt", false},
		} {
			t.Run(caller.name+"/"+screen.name, func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					var p *Pane
					var typed func() string
					if strings.HasSuffix(screen.file, ".txt") {
						p, typed = r0q14At(t, screen.file)
					} else {
						rows := l67zFixture(t, screen.file)
						if screen.name == "edited" {
							for i := range rows {
								rows[i] = strings.Replace(rows[i], "fix tests", "fix tests!", 1)
							}
						}
						p, typed = l67zAt(t, "agy", rows)
						if screen.name != "empty" {
							p.untakenText = "fix tests"
						}
						if screen.name == "edited" && p.readAgentFrame().draft != "fix tests!" {
							t.Fatal("fixture did not show the edit")
						}
					}
					p.name = "super"
					tu := newTestTUI(p)
					tu.keystrokeIdentify = keyWalk(caller.end, "eng1")
					r := keyCall(t, tu, IPCRequest{Target: p.name, From: caller.stamp, PaneKey: caller.key, Keys: []string{"enter"}})
					want := ""
					if screen.allow {
						want = "\r"
					}
					checkKeyBytes(t, r, typed(), want)
				})
			})
		}
	}
}

func TestKeystrokeOutsideKeys(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		for _, key := range KeystrokeKeyNames {
			p, typed := r0q14At(t, "haiku316_trust_w100.txt")
			tu := newTestTUI(p)
			tu.keystrokeIdentify = keyWalk(walkOrphan, "")
			r := keyCall(t, tu, IPCRequest{Target: p.name, From: outsideSender, Keys: []string{key}})
			if key == "y" || key == "n" {
				checkKeyBytes(t, r, typed(), key)
			} else {
				checkKeyBytes(t, r, typed(), "")
				if !strings.Contains(r.Error, "open the pane to answer it") {
					t.Errorf("trust %s: %s", key, r.Error)
				}
			}
		}
		p, typed := r0q14At(t, "haiku310_write_prompt.txt")
		tu := newTestTUI(p)
		tu.keystrokeIdentify = keyWalk(walkOrphan, "")
		var want string
		for _, keys := range [][]string{{"enter", "esc", "ctrl-c", "y", "n"}, {"up", "down", "left", "right", "space", "tab", "backspace", "0"}, {"1", "2", "3", "4", "5", "6", "7", "8"}, {"9"}} {
			for _, key := range keys {
				want += r0q9Bytes[key]
			}
			r := keyCall(t, tu, IPCRequest{Target: p.name, From: outsideSender, Keys: keys})
			checkKeyBytes(t, r, typed(), want)
		}
	})
}

func TestKeystrokeOriginFallback(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		for _, c := range []struct {
			end            walkEnd
			stamp, key     string
			lost, operator bool
		}{
			{walkOrphan, "eng1", "foreign-fixture", false, false},
			{walkLost, "eng1", "", true, false},
			{walkLost, outsideSender, "", true, true},
		} {
			p, typed := r0q14At(t, "haiku310_write_prompt.txt")
			tu := newTestTUI(p)
			tu.keystrokeIdentify = keyWalk(c.end, "")
			if c.lost && c.operator {
				tu.keystrokeIdentify = func(net.Conn, IPCRequest) (string, error) { return "", errors.New("process unavailable") }
			}
			logs := captureLogs(t)
			req := IPCRequest{Target: p.name, From: c.stamp, PaneKey: c.key, Keys: []string{"enter"}}
			r := keyCall(t, tu, req)
			want := ""
			if c.operator {
				want = "\r"
			}
			checkKeyBytes(t, r, typed(), want)
			if !c.operator && r.Error != keystrokeDialogReason {
				t.Errorf("wrong agent verdict: %s", r.Error)
			}
			r0q14Paint(t, p, []string{"plain shell"})
			r = keyCall(t, tu, req)
			checkKeyBytes(t, r, typed(), want+"\r")
			out := logs.String()
			if strings.Contains(out, "foreign-fixture") || strings.Contains(out, "process read failed") != c.lost {
				t.Errorf("wrong process fallback log: %q", out)
			}
		}
	})
}

func TestKeystrokeOtherRigUrgent(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, _, typed := r0q9Pane(t, "target")
		p.startDND()
		tu := newTestTUI(p)
		tu.keystrokeIdentify = keyWalk(walkOtherInitech, "")
		for _, tc := range []struct {
			from   string
			urgent bool
			want   string
		}{
			{"eng1", true, ""}, {"super", false, ""}, {"super", true, "\r"},
		} {
			r := keyCall(t, tu, IPCRequest{Target: p.name, From: tc.from, Urgent: tc.urgent, Keys: []string{"enter"}})
			checkKeyBytes(t, r, typed(), tc.want)
		}
	})
}

func TestKeystrokeOutsideHold(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, _, typed := r0q9Pane(t, "target")
		tu := newTestTUI(p)
		tu.keystrokeIdentify = keyWalk(walkOrphan, "")
		release := p.holdOperatorInput()
		done := make(chan IPCResponse, 1)
		go func() {
			done <- keyCall(t, tu, IPCRequest{Target: p.name, From: outsideSender, Keys: []string{"enter"}})
		}()
		synctest.Wait()
		held := p.heldOperatorInput()
		r0q14Paint(t, p, lvxwFixture(t, "haiku316_trust_w100.txt"))
		release()
		r := <-done
		checkKeyBytes(t, r, typed(), "")
		if held != 1 || r.Error != r0q14EnterOnNo {
			t.Errorf("held %d, release %+v", held, r)
		}
	})
}

// The five old single names cross a version boundary as Text. A list
// stays a list so an old window cannot type just its first key.
func TestKeystrokeOriginPeer(t *testing.T) {
	r := newCrossRig(t)
	p, _, typed := r0q9Pane(t, "eng1")
	d := &Daemon{panes: []*Pane{p}}
	r.reply = func(cmd ControlCmd) *ControlResp {
		v := d.keystrokeControl(cmd)
		return &v
	}
	r.tui.keystrokeIdentify = keyWalk(walkOrphan, "")
	r0q14Paint(t, p, lvxwFixture(t, "haiku310_write_prompt.txt"))
	req := IPCRequest{Action: "keystroke", Host: "workbench", Target: "eng1", From: outsideSender, Keys: []string{"enter"}}
	resp := r.call(t, keystrokeH, req)
	checkKeyBytes(t, resp, typed(), "\r")
	got := r.received()
	if len(got) != 1 || got[0].From != operatorSender || got[0].Text != "enter" || len(got[0].Keys) != 0 {
		t.Fatalf("old peer cannot read operator key: %+v", got)
	}
	req.Keys = []string{"down", "3"}
	resp = r.call(t, keystrokeH, req)
	checkKeyBytes(t, resp, typed(), "\r\x1b[B3")
	got = r.received()
	if len(got) != 2 || got[1].Text != "" || got[1].From != operatorSender || strings.Join(got[1].Keys, ",") != "down,3" {
		t.Fatal("list lost operator identity or would be partly typed")
	}
	r.tui.keystrokeIdentify = keyWalk(walkOtherInitech, "")
	req.From, req.Keys = "super", []string{"enter"}
	resp = r.call(t, keystrokeH, req)
	if resp.OK || resp.Error != keystrokeDialogReason || typed() != "\r\x1b[B3" {
		t.Fatalf("foreign dialog: %+v", resp)
	}
	r0q14Paint(t, p, lvxwFixture(t, "keystroke/claude-account-dialog-w62.txt"))
	for _, key := range KeystrokeKeyNames {
		req.Keys = []string{key}
		resp = r.call(t, keystrokeH, req)
		if resp.OK || resp.Error != keystrokeDialogReason || typed() != "\r\x1b[B3" {
			t.Fatalf("other super at the account dialog with %s: %+v", key, resp)
		}
	}
	r0q14Paint(t, p, []string{"shell"})
	req.Keys = []string{"enter"}
	p.startDND()
	req.Urgent = true
	resp = r.call(t, keystrokeH, req)
	checkKeyBytes(t, resp, typed(), "\r\x1b[B3\r")
	got = r.received()
	if c := got[len(got)-1]; c.From != "super" || c.Text != "enter" || !c.Urgent {
		t.Fatalf("old peer lost urgent: %+v", c)
	}
}

func TestKeystrokeOutsideRefusals(t *testing.T) {
	p, _, typed := r0q9Pane(t, "target")
	p.SetSuspended(true)
	tu := newTestTUI(p, testPane("stopped"))
	tu.keystrokeIdentify = keyWalk(walkOrphan, "")
	for _, from := range []string{operatorSender, "eng1"} {
		for _, c := range []struct{ target, why string }{
			{"missing", `pane "missing" not found`},
			{"target", "target is suspended; a key does not wake it"},
			{"stopped", "stopped is not running"},
		} {
			r := keyCall(t, tu, IPCRequest{Target: c.target, From: from, Text: "enter"})
			checkKeyBytes(t, r, typed(), "")
			if r.Error != c.why || !p.IsSuspended() {
				t.Fatalf("old key from %s: %+v", from, r)
			}
		}
	}
}

func TestKeystrokeOldPeerKey(t *testing.T) {
	p, _, typed := r0q9Pane(t, "target")
	d := &Daemon{panes: []*Pane{p}}
	r0q14Paint(t, p, lvxwFixture(t, "haiku310_write_prompt.txt"))
	for _, cmd := range []ControlCmd{
		{}, {Text: "down"}, {Text: "y", Keys: []string{"n"}}, {Text: "y\r"}, {Text: "y", Enter: true},
	} {
		cmd.Target, cmd.From = p.name, operatorSender
		if r := d.keystrokeControl(cmd); r.OK || r.Error == "" || typed() != "" {
			t.Fatalf("bad legacy request: %+v", r)
		}
	}
	cmd := ControlCmd{Target: p.name, From: operatorSender, Text: "enter"}
	if r := d.keystrokeControl(cmd); !r.OK || typed() != "\r" {
		t.Fatalf("old operator: %+v", r)
	}
	tu := newTestTUI(p)
	tu.keystrokeIdentify = keyWalk(walkOrphan, "")
	r := keyCall(t, tu, IPCRequest{Target: p.name, From: operatorSender, Text: "esc"})
	checkKeyBytes(t, r, typed(), "\r\x1b")
}

func TestKeystrokeOutsideTurn(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		withTypingHold(t, 4*time.Second, 15*time.Second)
		for _, who := range []string{outsideSender, "eng1"} {
			p, _, typed := r0q9Pane(t, "target")
			p.holdClk = newFakeHoldClock()
			tu := newTestTUI(p)
			tu.keystrokeIdentify = keyWalk(walkOrphan, "")
			req := IPCRequest{Target: p.name, From: who, Keys: []string{"enter"}}
			release := p.holdOperatorInput()
			done := make(chan IPCResponse, 1)
			go func() { done <- keyCall(t, tu, req) }()
			synctest.Wait()
			held := p.heldOperatorInput()
			release()
			checkKeyBytes(t, <-done, typed(), "\r")
			if held != 1 {
				t.Errorf("%s missed the send's hold", who)
			}
			// The following send must finish without a tick of the typing clock.
			sent := make(chan SendVerdict, 1)
			go func() { sent <- p.SendTextVerdictFrom("next", false, sendOrigin{From: "eng2"}) }()
			synctest.Wait()
			if p.HeldMessages() != 0 {
				t.Errorf("%s held the next message", who)
				p.holdClk.(*fakeHoldClock).Advance(15 * time.Second)
			}
			if v := <-sent; v.Outcome != DeliveryDelivered || !strings.Contains(typed(), "next") {
				t.Fatalf("following send: %+v %q", v, typed())
			}
			p.noteOperatorKey()
			p.keystrokeRateRefusal("eng1", keystrokeRateKeys, time.Now())
			p.outputPending.Store(true)
			if r := keyCall(t, tu, req); !r.OK || !strings.HasSuffix(typed(), "\r") {
				t.Fatalf("outside key got a local guard: %+v", r)
			}
		}
	})
}

func TestKeystrokeOwnIdentity(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		local := &rigPaneKey{secret: []byte("local-fixture")}
		p, typed := r0q14At(t, "haiku310_write_prompt.txt")
		tu := newTestTUI(p)
		for _, end := range []walkEnd{walkPane, walkOrphan, walkLost} {
			tu.keystrokeIdentify = func(_ net.Conn, r IPCRequest) (string, error) {
				return keystrokeCallerFrom(connIdentity{agent: "eng1"}, end, r.PaneKey, []string{"eng1"}, local)
			}
			keys := []string{local.paneKeyFor("eng1")}
			if end == walkPane {
				keys = append(keys, "", "wrong")
			}
			for _, key := range keys {
				for _, from := range []string{"", "super", operatorSender, outsideSender} {
					req := IPCRequest{Target: p.name, From: from, PaneKey: key, Keys: []string{"enter"}}
					r := keyCall(t, tu, req)
					checkKeyBytes(t, r, typed(), "")
					if r.Error != keystrokeDialogReason {
						t.Errorf("walk %d from %q: %s", end, from, r.Error)
					}
				}
			}
		}
	})
}

func TestKeystrokeOutsideReceipt(t *testing.T) {
	for _, from := range []string{outsideSender, "eng1"} {
		for _, key := range []string{"enter", "esc", "ctrl-c"} {
			t.Run(from+"/"+key, func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					const body = "one withheld message"
					p, f, events, id := withheldKeyRig(t, body)
					rule := strings.Repeat("─", 80)
					r0q14Paint(t, p, []string{"✻ Done.", rule, "❯ " + body, rule, "  ⏵⏵ bypass permissions on", ""})
					tu := newTestTUI(p)
					tu.keystrokeIdentify = keyWalk(walkOrphan, "")
					r := keyCall(t, tu, IPCRequest{Target: p.name, From: from, Keys: []string{key}})
					if !r.OK {
						t.Fatalf("outside key: %+v", r)
					}
					lookAtBox(p, 2)
					tu.keystrokeIdentify = keyCaller("eng2")
					again := keyCall(t, tu, IPCRequest{Target: p.name, Keys: []string{"enter"}})
					out := repaintReports(events)
					state := p.book().state(p.name, id)
					// Enter on exactly our text is an Enter for it, whoever pressed it,
					// and his to repeat. Any other key ends it.
					want, enters, reports, stands := ReceiptUnconfirmed, 0, 1, false
					if key == "enter" {
						want, enters, reports, stands = ReceiptHeld, 2, 0, true
					}
					if again.OK != stands || int(f.enters.Load()) != enters || (standing(p) != nil) != stands || len(out) != reports || state.State != want {
						t.Errorf("second Enter accepted %t, got %d Enters, %d reports, state %s", again.OK, f.enters.Load(), len(out), state.State)
					}
				})
			})
		}
	}
}

func TestKeystrokeOriginLog(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, typed := r0q14At(t, "haiku310_write_prompt.txt")
		tu := newTestTUI(p)
		logs := captureLogs(t)
		for _, from := range []string{"name\nBAD", "BAD\x1b", strings.Repeat("x", 10000), "foreign-fixture"} {
			tu.keystrokeIdentify = keyWalk(walkOtherInitech, "")
			r := keyCall(t, tu, IPCRequest{Target: p.name, From: from, PaneKey: "foreign-fixture", Keys: []string{"enter"}})
			checkKeyBytes(t, r, typed(), "")
			if strings.Contains(r.Error, from) {
				t.Fatal("invalid sender in reply")
			}
		}
		for _, c := range []struct {
			end   walkEnd
			stamp string
		}{
			{walkOrphan, outsideSender}, {walkOrphan, operatorSender}, {walkOtherInitech, "super"}, {walkPane, "eng1"},
		} {
			tu.keystrokeIdentify = keyWalk(c.end, "eng1")
			keyCall(t, tu, IPCRequest{Target: p.name, From: c.stamp, Keys: []string{"enter"}})
		}
		out := logs.String()
		for _, field := range []string{"source=terminal-or-script", "source=app", "source=other-rig", "source=pane"} {
			if !strings.Contains(out, field) {
				t.Errorf("log missing %s", field)
			}
		}
		if len(out) > 4096 || strings.Contains(out, "BAD") || strings.Contains(out, "foreign-fixture") {
			t.Fatal("unsafe log")
		}
	})
}

// A key still counts as an edit if the child repaints exactly the same
// draft. No Claude receipt exists on this path to veto a later local Enter.
func TestKeystrokeOutsideInvalidatesDraft(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		for _, from := range []string{outsideSender, "eng1"} {
			p, typed := l67zAt(t, "agy", l67zFixture(t, "local-agy-1512-w40-draft"))
			p.untakenText = "fix tests"
			tu := newTestTUI(p)
			tu.keystrokeIdentify = keyWalk(walkOrphan, "")
			req := IPCRequest{Target: p.name, From: from, Keys: []string{"left"}}
			checkKeyBytes(t, keyCall(t, tu, req), typed(), "\x1b[D")
			tu.keystrokeIdentify = keyCaller("eng1")
			req.Keys = []string{"enter"}
			if r := keyCall(t, tu, req); r.OK || !strings.Contains(r.Error, "no send left") || typed() != "\x1b[D" {
				t.Errorf("stale draft: %+v, child got %q", r, typed())
			}
		}
	})
}

func TestKeystrokeLegacyPayload(t *testing.T) {
	p, _, typed := r0q9Pane(t, "target")
	tu := newTestTUI(p)
	tu.keystrokeIdentify = keyWalk(walkOrphan, "")
	for _, extra := range []string{`,"keys":null`, `,"keys":[]`, `,"keys":["y"]`, `,"key_source":"terminal-or-script"`, `,"text":"y"`, `,"raw":true`, ``} {
		raw := []byte(`{"action":"keystroke","target":"target","from":"@operator","text":"enter"` + extra + `}`)
		var req IPCRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		r := dndCall(t, func(c net.Conn) { dispatchIPC(tu, c, req, raw) })
		want := ""
		if extra == "" {
			want = "\r"
		}
		checkKeyBytes(t, r, typed(), want)
	}
}

// The app and terminal use the same old single-key field. The app marker
// retains the typing pause and the app's narrower list of keys. A local
// pane still takes precedence over either stamp.
func TestKeystrokeAppSource(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		for _, tc := range []struct {
			name, fields, source, want string
			local, typing              bool
		}{
			{"terminal", `"text":"enter"`, "terminal-or-script", "\r", false, false},
			{"app", `"text":"enter","from_app":true`, "app", "\r", false, true},
			{"app list", `"keys":["y","n"],"from_app":true`, "app", "", false, false},
			{"app arrow", `"keys":["down"],"from_app":true`, "app", "", false, false},
			{"app empty", `"from_app":true`, "app", "", false, false},
			{"local", `"text":"enter","from_app":true`, "pane", "", true, false},
		} {
			p, typed := r0q14At(t, "haiku310_write_prompt.txt")
			tu := newTestTUI(p)
			tu.keystrokeIdentify = keyWalk(walkOrphan, "")
			if tc.local {
				tu.keystrokeIdentify = keyWalk(walkPane, "eng1")
			}
			logs := captureLogs(t)
			raw := []byte(`{"action":"keystroke","target":"a","from":"@operator",` + tc.fields + `}`)
			var req IPCRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				t.Fatal(err)
			}
			r := dndCall(t, func(c net.Conn) { dispatchIPC(tu, c, req, raw) })
			checkKeyBytes(t, r, typed(), tc.want)
			_, typing := p.sinceOperatorKey(p.holdClockOrReal().Now())
			if typing != tc.typing || !strings.Contains(logs.String(), "source="+tc.source) {
				t.Errorf("%s: typing %t, log %q", tc.name, typing, logs.String())
			}
		}
	})
}
