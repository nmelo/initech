package tui

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
)

// These tests read the bytes that reach the pane's PTY.
var r0q9Bytes = map[string]string{"enter": "\r", "esc": "\x1b", "ctrl-c": "\x03", "y": "y", "n": "n",
	// Navigation keys, stated here apart from the product's table.
	"up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D", "tab": "\t", "space": " ", "backspace": "\x7f",
	"0": "0", "1": "1", "2": "2", "3": "3", "4": "4", "5": "5", "6": "6", "7": "7", "8": "8", "9": "9"}

// Exercise a single key with the same sequence judge as an incoming peer.
func keystrokePane(p *Pane, key string, o sendOrigin) SendVerdict {
	return keystrokeSequence(p, []string{key}, o)
}

// r0q9Pane records bytes inside the PTY's Write, before writeInputWait
// reports delivery. A zero-byte item behind the key also waits for any
// extra queued writes, even after a refusal. It writes no bytes itself.
func r0q9Pane(t *testing.T, name string) (*Pane, chan AgentEvent, func() string) {
	t.Helper()
	p := testPane(name)
	rec := &capturePty{spawnPty: newSpawnPty(t)}
	p.ptmx = rec
	events := make(chan AgentEvent, 256)
	p.eventCh = events
	p.startupSettled = true
	emu := p.emu
	go io.Copy(io.Discard, emu)
	t.Cleanup(func() { emu.Close() })
	return p, events, func() string {
		t.Helper()
		if p.ptmx != nil {
			if wrote, err := p.writeInputWait(nil); err != nil || wrote != childWritten {
				t.Fatalf("waiting for queued writes: outcome %v, error %v", wrote, err)
			}
		}
		return rec.written()
	}
}

// AC1: each key writes its own bytes and nothing else: no paste brackets, no
// stash, no Enter after it.
func TestKeystroke_EachKeyWritesItsBytesAndNothingElse(t *testing.T) {
	for key, want := range r0q9Bytes {
		t.Run(key, func(t *testing.T) {
			p, _, typed := r0q9Pane(t, "a")
			v := keystrokePane(p, key, sendOrigin{From: operatorSender})
			if v.Outcome != DeliveryDelivered {
				t.Fatalf("verdict %q (%s), want delivered", v.Outcome, v.Reason)
			}
			if got := typed(); got != want {
				t.Errorf("the PTY got %q, want exactly %q", got, want)
			}
		})
	}
}

func TestKeystroke_RecordsASecondWriteAfterTheKey(t *testing.T) {
	p, _, typed := r0q9Pane(t, "a")
	if v := keystrokePane(p, "y", sendOrigin{From: operatorSender}); v.Outcome != DeliveryDelivered {
		t.Fatalf("key: %+v", v)
	}
	if !p.writeInput([]byte("!")) {
		t.Fatal("could not queue the extra byte")
	}
	if got := typed(); got != "y!" {
		t.Errorf("the PTY got %q, want the key and the extra byte", got)
	}
}

// Every name has exactly one fixed encoding.
func TestKeystroke_TheKeysHaveExactEncodings(t *testing.T) {
	if len(keystrokeKeys) != len(r0q9Bytes) || len(KeystrokeKeyNames) != len(r0q9Bytes) {
		t.Fatalf("table %v names %v, want exactly %v", keystrokeKeys, KeystrokeKeyNames, r0q9Bytes)
	}
	for _, k := range KeystrokeKeyNames {
		if keystrokeKeys[k] != r0q9Bytes[k] {
			t.Errorf("%s is %q, want %q", k, keystrokeKeys[k], r0q9Bytes[k])
		}
	}
}

// AC4, AC5: any other key name, and an empty one, is refused with nothing
// typed.
func TestKeystroke_AnyOtherKeyIsRefused(t *testing.T) {
	for _, key := range []string{"", "Enter", "ENTER", "SPACE", "ctrl-d", "yes", "y\r", "\r", "escape", "ctrl+c", "f1", "10", "shift-tab"} {
		p, _, typed := r0q9Pane(t, "a")
		v := keystrokePane(p, key, sendOrigin{From: operatorSender})
		if v.Outcome != DeliveryNotDelivered || v.Reason != KeystrokeUnknownReason(key) {
			t.Errorf("key %q: %q (%s), want not delivered with the unknown-key line", key, v.Outcome, v.Reason)
		}
		if got := typed(); got != "" {
			t.Errorf("key %q typed %q", key, got)
		}
	}
}

// AC5: a suspended pane is not woken by a key: not delivered, nothing typed,
// nothing queued, and it stays parked.
func TestKeystroke_ASuspendedPaneStaysParked(t *testing.T) {
	p, _, typed := r0q9Pane(t, "a")
	p.SetSuspended(true)
	v := keystrokePane(p, "enter", sendOrigin{From: operatorSender})
	if v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "suspended") {
		t.Errorf("verdict %q (%s), want not delivered: suspended", v.Outcome, v.Reason)
	}
	if got := typed(); got != "" {
		t.Errorf("typed %q into a suspended pane", got)
	}
	if !p.IsSuspended() || len(dndQueue(p)) != 0 {
		t.Errorf("suspended %v, queue %v: the key woke it or was queued", p.IsSuspended(), dndQueue(p))
	}
}

// A pane whose process is not running: not delivered.
func TestKeystroke_APaneNotRunningIsNotDelivered(t *testing.T) {
	p := testPane("a")
	p.ptmx = nil
	if v := keystrokePane(p, "esc", sendOrigin{From: operatorSender}); v.Outcome != DeliveryNotDelivered || v.Reason != "a is not running" {
		t.Errorf("verdict %q (%s)", v.Outcome, v.Reason)
	}
}

// AC3 (the safe side): an agent's key to a pane in do-not-disturb is not
// delivered, nothing typed and nothing queued.
func TestKeystroke_DoNotDisturbNeverQueuesAKey(t *testing.T) {
	p, _, typed := r0q9Pane(t, "a")
	p.startDND()
	v := keystrokePane(p, "y", sendOrigin{From: "eng1"})
	if v.Outcome != DeliveryNotDelivered || !strings.HasPrefix(v.Reason, "a is in do-not-disturb (") || !strings.HasSuffix(v.Reason, "); a key is never queued") {
		t.Errorf("verdict %q (%s)", v.Outcome, v.Reason)
	}
	if got := typed(); got != "" {
		t.Errorf("typed %q into a do-not-disturb pane", got)
	}
	if q := dndQueue(p); len(q) != 0 {
		t.Errorf("the key was queued: %v", q)
	}
}

// The IPC action, from the CLI through the shared dispatch: the TUI's pane
// takes the key; an unknown agent and an unknown key are not delivered.
func TestKeystroke_TheIPCAction(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, _, typed := r0q9Pane(t, "a")
		tu := newTestTUI(p)
		tu.keystrokeIdentify = keyCaller(operatorSender)
		call := func(req IPCRequest) IPCResponse {
			return dndCall(t, func(c net.Conn) { dispatchIPC(tu, c, req, nil) })
		}
		if r := call(IPCRequest{Action: "keystroke", Target: "a", Keys: []string{"ctrl-c"}, From: operatorSender}); !r.OK || r.Delivery != DeliveryDelivered {
			t.Fatalf("reply %+v, want delivered", r)
		}
		if got := typed(); got != "\x03" {
			t.Errorf("the PTY got %q, want ctrl-c alone", got)
		}
		for _, c := range []struct {
			req  IPCRequest
			want string
		}{
			{IPCRequest{Action: "keystroke", Target: "zz", Keys: []string{"y"}}, `pane "zz" not found`},
			{IPCRequest{Action: "keystroke", Target: "a", Keys: []string{"f1"}}, KeystrokeUnknownReason("f1")},
			{IPCRequest{Action: "keystroke", Keys: []string{"y"}}, "target is required"},
		} {
			if r := call(c.req); r.OK || r.Error != c.want || r.Delivery != DeliveryNotDelivered {
				t.Errorf("%+v: reply %+v, want not delivered %q", c.req, r, c.want)
			}
		}
		if got := typed(); got != "\x03" {
			t.Errorf("the refusals typed something: the PTY has %q", got)
		}
	})
}

// The daemon takes a key from another machine with the same verdicts.
func TestKeystroke_TheDaemonTakesAKeyFromAPeer(t *testing.T) {
	p, _, typed := r0q9Pane(t, "a")
	d := newTestDaemon(t)
	d.panes = []*Pane{p}
	if r := d.keystrokeControl(ControlCmd{Action: "keystroke", Target: "a", Keys: []string{"n"}, From: operatorSender}); !r.OK || r.Delivery != DeliveryDelivered {
		t.Fatalf("reply %+v", r)
	}
	if got := typed(); got != "n" {
		t.Errorf("the PTY got %q, want n", got)
	}
	if r := d.keystrokeControl(ControlCmd{Action: "keystroke", Target: "zz", Keys: []string{"n"}, From: "eng1"}); r.OK || r.Error != `pane "zz" not found` {
		t.Errorf("unknown agent: %+v", r)
	}
	p.SetSuspended(true)
	if r := d.keystrokeControl(ControlCmd{Action: "keystroke", Target: "a", Keys: []string{"n"}, From: "eng1"}); r.OK || !strings.Contains(r.Error, "suspended") {
		t.Errorf("suspended: %+v", r)
	}
}

// A key from another machine arrives on the daemon's control stream as the
// keystroke action and is answered with its verdict.
func TestKeystroke_TheDaemonControlStreamTakesTheAction(t *testing.T) {
	p, _, typed := r0q9Pane(t, "eng1")
	d := &Daemon{
		serve:        true,
		reportQ:      make(chan AgentEvent, reportQueueDepth),
		panes:        []*Pane{p},
		clients:      map[string]net.Conn{},
		clientCtrlMu: map[string]*sync.Mutex{},
	}
	client, server := ei8lConnect(t, d, "hub")
	go d.handleControlStream(server, bufio.NewScanner(server), "hub")
	lines := NewIPCScanner(client)
	ask := func(id, key string) ControlResp {
		if err := writeJSON(client, ControlCmd{ID: id, Action: "keystroke", Target: "eng1", Keys: []string{key}, From: operatorSender}); err != nil {
			t.Fatal(err)
		}
		for lines.Scan() {
			var r ControlResp
			if err := json.Unmarshal(lines.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			if r.ID == id {
				return r
			}
		}
		t.Fatalf("stream ended before answer to %s: %v", id, lines.Err())
		return ControlResp{}
	}
	if r := ask("k1", "esc"); !r.OK || r.Delivery != DeliveryDelivered {
		t.Fatalf("answer %+v", r)
	}
	if got := typed(); got != "\x1b" {
		t.Errorf("the PTY got %q, want esc alone", got)
	}
	if r := ask("k2", "f1"); r.OK || r.Error != KeystrokeUnknownReason("f1") {
		t.Errorf("unknown key answer %+v", r)
	}
}

func keystrokeH(t *TUI, c *fakeConn, r IPCRequest) { handleIPCKeystroke(t, c, r) }

// host:agent reaches the peer as a keystroke, never a send, with the key and
// the sender; the peer's refusal is the answer; an older peer says so.
func TestKeystroke_AHostAgentKeyIsForwardedAsAKeystroke(t *testing.T) {
	r := newCrossRig(t)
	r.tui.keystrokeIdentify = keyCaller("super")
	r.reply = func(ControlCmd) *ControlResp { return &ControlResp{OK: true, Delivery: DeliveryDelivered} }
	resp := r.call(t, keystrokeH, IPCRequest{Action: "keystroke", Host: "workbench", Target: "eng1", Keys: []string{"y"}, From: "super", Urgent: true})
	if !resp.OK || resp.Delivery != DeliveryDelivered {
		t.Fatalf("reply %+v", resp)
	}
	got := r.received()
	// The key travels as a list, never as Text an older peer would type.
	if len(got) != 1 || got[0].Action != "keystroke" || got[0].Target != "eng1" || got[0].Text != "" || strings.Join(got[0].Keys, ",") != "y" || got[0].From != "super" || !got[0].Urgent {
		t.Fatalf("the peer received %+v, want one keystroke y for eng1 from super, urgent", got)
	}
	r.reply = func(ControlCmd) *ControlResp {
		return &ControlResp{Error: "eng1 is suspended; a key does not wake it", Delivery: DeliveryNotDelivered}
	}
	if resp := r.call(t, keystrokeH, IPCRequest{Action: "keystroke", Host: "workbench", Target: "eng1", Keys: []string{"y"}}); resp.OK || resp.Error != "eng1 is suspended; a key does not wake it" {
		t.Errorf("the peer's refusal: %+v", resp)
	}
	r.reply = func(ControlCmd) *ControlResp { return &ControlResp{Error: `unknown action "keystroke"`} }
	if resp := r.call(t, keystrokeH, IPCRequest{Action: "keystroke", Host: "workbench", Target: "eng1", Keys: []string{"y"}}); resp.OK || resp.Error != "its initech is older; restart it for keystroke" {
		t.Errorf("an older peer: %+v", resp)
	}
	r.reply = func(ControlCmd) *ControlResp { return &ControlResp{Error: "unknown key \"\": old peer"} }
	if resp := r.call(t, keystrokeH, IPCRequest{Action: "keystroke", Host: "workbench", Target: "eng1", Keys: []string{"down", "down", "enter"}}); resp.OK || resp.Error != "its initech is older; restart it for these keys" {
		t.Fatalf("legacy peer: %+v", resp)
	}
	r.reply = func(ControlCmd) *ControlResp { return &ControlResp{OK: true} }
	if resp := r.call(t, keystrokeH, IPCRequest{Action: "keystroke", Host: "workbench", Target: "eng1", Keys: []string{"down"}}); resp.OK || resp.Delivery != DeliveryNotDelivered {
		t.Fatalf("no receipt: %+v", resp)
	}
	for _, c := range r.received() {
		if c.Action == "send" {
			t.Fatal("a key was forwarded as a send")
		}
	}
	// A key name outside the table never reaches the peer.
	before := len(r.received())
	if resp := r.call(t, keystrokeH, IPCRequest{Action: "keystroke", Host: "workbench", Target: "eng1", Keys: []string{"f1"}}); resp.OK || resp.Error != KeystrokeUnknownReason("f1") {
		t.Errorf("unknown key to a peer: %+v", resp)
	}
	if n := len(r.received()); n != before {
		t.Errorf("an unknown key was forwarded to the peer")
	}
	// The local peer name is this machine: the local pane takes it.
	if resp := r.call(t, keystrokeH, IPCRequest{Action: "keystroke", Host: "local-peer", Target: "eng1", Keys: []string{"y"}}); resp.OK || resp.Error != "eng1 is not running" {
		t.Errorf("host = local peer name: %+v, want the local pane's own answer", resp)
	}
}

// AC3: into an open dialog only the operator's key goes; an agent's key,
// super --urgent included, is not delivered, nothing typed, nothing queued.
// Both terms of the send guard count: a dialog the latch declares, and one
// only the screen shows (the rm safety prompt, captured on Haiku).
func TestKeystroke_ADialogTakesOnlyTheOperatorsKey(t *testing.T) {
	open := map[string]func(*Pane){
		"latched": func(p *Pane) { p.latchDialogOpen("Claude needs your permission") },
		"on screen": func(p *Pane) {
			rows := lvxwFixture(t, "haiku312_rm_guard_prompt_w80.txt")
			p.emu.Resize(80, len(rows)+2)
			lvxwPaint(p, rows)
			if !paneShowsModalOnScreen(p) || p.dialogLatched() {
				t.Fatal("precondition: the prompt is on screen and nothing is latched")
			}
		},
	}
	for how, openIt := range open {
		t.Run(how, func(t *testing.T) {
			for _, o := range []sendOrigin{{From: "eng1"}, {From: "super", Urgent: true}, {From: ""}} {
				p, _, typed := r0q9Pane(t, "a")
				openIt(p)
				v := keystrokePane(p, "y", o)
				if v.Outcome != DeliveryNotDelivered || v.Reason != keystrokeDialogReason {
					t.Errorf("%+v: %q (%s), want not delivered: %s", o, v.Outcome, v.Reason, keystrokeDialogReason)
				}
				if got := typed(); got != "" || len(dndQueue(p)) != 0 {
					t.Errorf("%+v: typed %q, queued %v", o, got, dndQueue(p))
				}
			}
			p, _, typed := r0q9Pane(t, "a")
			openIt(p)
			if v := keystrokePane(p, "y", sendOrigin{From: operatorSender}); v.Outcome != DeliveryDelivered {
				t.Fatalf("the operator's key: %q (%s), want delivered into the dialog", v.Outcome, v.Reason)
			}
			if got := typed(); got != "y" {
				t.Errorf("the operator's key: the PTY got %q, want y", got)
			}
		})
	}
	// The twin: no dialog read on a screen nothing has drawn. Now
	// (L3) an agent's key goes in only on a screen read positively, so it is
	// refused unread; the operator's key still goes in.
	p, _, typed := r0q9Pane(t, "a")
	if v := keystrokePane(p, "esc", sendOrigin{From: "eng1"}); v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "could not be read") || typed() != "" {
		t.Errorf("an agent's key on an unread screen: %q (%s), typed %q", v.Outcome, v.Reason, typed())
	}
	p, _, typed = r0q9Pane(t, "a")
	if v := keystrokePane(p, "esc", sendOrigin{From: operatorSender}); v.Outcome != DeliveryDelivered || typed() != "\x1b" {
		t.Errorf("the operator's key with no dialog: %q (%s), typed %q", v.Outcome, v.Reason, typed())
	}
}

// AC3: do-not-disturb by send's own rule: the operator's key and super's with
// --urgent go through now (the break logged as for a send); --urgent from
// anyone else is refused as a send is; any other agent's key is not
// delivered. Nothing is ever queued, and the pane stays in do-not-disturb.
func TestKeystroke_DoNotDisturbLetsTheOperatorAndSuperUrgentThrough(t *testing.T) {
	for _, c := range []struct {
		o      sendOrigin
		want   string // "" delivered, else the reason's start
		broken bool
	}{
		{sendOrigin{From: operatorSender}, "", false},
		// super --urgent breaks do-not-disturb; its key is then judged on the
		// screen, here one nothing has drawn: refused unread.
		{sendOrigin{From: "super", Urgent: true}, "a's screen could not be read", true},
		{sendOrigin{From: "eng1", Urgent: true}, dndOnlySuperReason, false},
		{sendOrigin{From: "super"}, "a is in do-not-disturb (", false},
		{sendOrigin{From: "eng1"}, "a is in do-not-disturb (", false},
		{sendOrigin{From: ""}, "a is in do-not-disturb (", false},
	} {
		p, events, typed := r0q9Pane(t, "a")
		p.startDND()
		v := keystrokePane(p, "ctrl-c", c.o)
		switch {
		case c.want == "":
			if v.Outcome != DeliveryDelivered || typed() != "\x03" {
				t.Errorf("%+v: %q (%s), typed %q; want delivered", c.o, v.Outcome, v.Reason, typed())
			}
		default:
			if v.Outcome != DeliveryNotDelivered || !strings.HasPrefix(v.Reason, c.want) || typed() != "" {
				t.Errorf("%+v: %q (%s), typed %q; want not delivered: %s", c.o, v.Outcome, v.Reason, typed(), c.want)
			}
		}
		if len(dndQueue(p)) != 0 || !p.InDND() {
			t.Errorf("%+v: queue %v, in dnd %v", c.o, dndQueue(p), p.InDND())
		}
		broke := false
		for len(events) > 0 {
			if e := <-events; e.Detail == "urgent from super broke do-not-disturb on a" {
				broke = true
			}
		}
		if broke != c.broken {
			t.Errorf("%+v: break logged %v, want %v", c.o, broke, c.broken)
		}
	}
	// The send twin: the same rule still holds an agent's send.
	p, _, _ := r0q9Pane(t, "a")
	p.startDND()
	var broke bool
	if v, held := p.dndGate("[from eng1] hi", true, sendOrigin{From: "eng1"}, &broke); !held || v.Outcome != DeliveryHeld || len(dndQueue(p)) != 1 {
		t.Errorf("an agent's send: held %v, %q, queue %d; want held and queued", held, v.Outcome, len(dndQueue(p)))
	}
}
