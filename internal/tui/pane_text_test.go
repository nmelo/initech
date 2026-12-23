package tui

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// ini-py2b: whose strip or unsent text changed since the last answer.

func askTexts(t *testing.T, tu *TUI, mark string) (map[string]PaneText, string) {
	t.Helper()
	conn := &dispatchConn{}
	dispatchIPC(tu, conn, IPCRequest{Action: PaneTextAction, Mark: mark}, nil)
	resp := decodeDispatchResponse(t, conn)
	var a PaneTextAnswer
	if !resp.OK || json.Unmarshal([]byte(resp.Data), &a) != nil {
		t.Fatalf("answer %+v", resp)
	}
	got := map[string]PaneText{}
	for _, p := range a.Panes {
		got[p.Name] = p
	}
	return got, a.Mark
}

func names(m map[string]PaneText) string {
	var out []string
	for _, n := range []string{"eng1", "eng2", "eng3", "away"} {
		if _, ok := m[n]; ok {
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}

// The first question gets every pane, the next only those that changed: a
// strip set, changed and cleared on a pane that drew nothing, and a text typed
// into a box and gone from it.
func TestPaneTexts_OnlyWhatChangedSinceTheMark(t *testing.T) {
	typing, quiet := textPane(t, "eng1", EngineCodex, "codex-0177-standard-120-idle"), testPane("eng2")
	tu := newTestTUI(typing, quiet)
	first, mark := askTexts(t, tu, "")
	if names(first) != "eng1 eng2" || first["eng1"].Draft == nil || first["eng1"].Strip == nil {
		t.Fatalf("first answer %+v, want both panes, with the text in eng1's box", first)
	}
	step := func(what, want string) map[string]PaneText {
		t.Helper()
		got, next := askTexts(t, tu, mark)
		if names(got) != want {
			t.Errorf("%s: %q changed, want %q", what, names(got), want)
		}
		mark = next
		return got
	}
	step("nothing", "")
	quiet.setStrip([]string{"one"})
	if got := step("a strip set", "eng2"); !reflect.DeepEqual(got["eng2"].Strip, &[]string{"one"}) {
		t.Errorf("strip %v", got["eng2"].Strip)
	}
	quiet.setStrip([]string{"one", "two"})
	step("a strip changed", "eng2")
	quiet.setStrip(nil)
	if got := step("a strip cleared", "eng2"); got["eng2"].Strip == nil || len(*got["eng2"].Strip) != 0 {
		t.Errorf("a cleared strip reads %v, want an empty list", got["eng2"].Strip)
	}
	repaint(t, typing, "codex-0177-standard-120-idle-draft")
	if got := step("a text typed", "eng1"); got["eng1"].Draft == nil || *got["eng1"].Draft == "" {
		t.Errorf("the text reads %v", got["eng1"].Draft)
	}
	repaint(t, typing, "codex-0177-standard-120-idle")
	if got := step("the text gone", "eng1"); got["eng1"].Draft == nil || *got["eng1"].Draft != "" {
		t.Errorf("an emptied box reads %v, want an empty text", got["eng1"].Draft)
	}
	step("nothing again", "")
}

// A pane that drew and reads the same is not a change, and neither is a value
// that went and came back between two questions.
func TestPaneTexts_TheSameValueIsNoChange(t *testing.T) {
	p, q := draftPane(t, "eng1"), testPane("eng2")
	tu := newTestTUI(p, q)
	_, mark := askTexts(t, tu, "")
	p.markFrameChanged()
	q.setStrip([]string{"x"})
	q.setStrip(nil)
	if got, _ := askTexts(t, tu, mark); len(got) != 0 {
		t.Errorf("%+v, want nothing", got)
	}
}

// Two that ask, each with its own mark, both hear of a change; a mark of
// another TUI, a restarted one's or a broken one gets every pane.
func TestPaneTexts_AMarkIsItsHoldersOwn(t *testing.T) {
	p := testPane("eng1")
	tu := newTestTUI(p, testPane("eng2"))
	_, a := askTexts(t, tu, "")
	_, b := askTexts(t, tu, "")
	p.setStrip([]string{"x"})
	for who, mark := range map[string]string{"a": a, "b": b} {
		if got, _ := askTexts(t, tu, mark); names(got) != "eng1" {
			t.Errorf("%s hears of %q, want eng1", who, names(got))
		}
	}
	// Another TUI that counted further than this one.
	far := testPane("eng1")
	tuFar := newTestTUI(far)
	other := ""
	for i := range 9 {
		far.setStrip([]string{fmt.Sprint(i)})
		_, other = askTexts(t, tuFar, other)
	}
	id, _, _ := strings.Cut(a, ":")
	for _, mark := range []string{other, "", ":", id + ":", id + ":x", id} {
		if got, _ := askTexts(t, tu, mark); names(got) != "eng1 eng2" {
			t.Errorf("mark %q gets %q, want every pane", mark, names(got))
		}
	}
}

// A box is read again only when its pane drew something, or when what the
// text is read by changed without drawing.
func TestPaneTexts_AQuietPaneIsNotReadAgain(t *testing.T) {
	p := textPane(t, "eng1", EngineCodex, "codex-0177-standard-120-idle")
	tu := newTestTUI(p)
	got, mark := askTexts(t, tu, "")
	was := *got["eng1"].Draft
	drawn := p.writes.Load()
	repaint(t, p, "codex-0177-standard-120-idle-draft")
	p.writes.Store(drawn)
	if got, _ := askTexts(t, tu, mark); len(got) != 0 {
		t.Errorf("read a pane that did not say it drew: %+v", got)
	}
	for name, change := range map[string]func(){
		"drew":         p.markFrameChanged,
		"a dialog":     func() { p.mu.Lock(); p.dialogOpen = !p.dialogOpen; p.mu.Unlock() },
		"its version":  func() { p.noteSessionUsage([]JournalEntry{{Version: "2.1.326"}}) },
		"it stopped":   func() { p.mu.Lock(); p.alive = !p.alive; p.mu.Unlock() },
		"it suspended": func() { p.SetSuspended(true) },
	} {
		known := tu.paneTexts.known["eng1"]
		known.Draft = &was
		tu.paneTexts.known["eng1"] = known
		change()
		askTexts(t, tu, mark)
		if now := tu.paneTexts.known["eng1"]; now.Draft == &was {
			t.Errorf("%s: the box was not read again", name)
		}
	}
}

// textPane is a pane of engine showing a capture of its screen.
func textPane(t *testing.T, name, engine, capture string) *Pane {
	t.Helper()
	rows := strings.Split(agentCapture(t, capture), "\n")
	width := 0
	for _, r := range rows {
		width = max(width, len([]rune(r)))
	}
	p := newEmuPane(name, width, len(rows))
	t.Cleanup(func() { p.emu.Close() })
	p.agentType, p.cfg.Command = config.AgentTypeGeneric, []string{engine}
	if engine == EngineCodex {
		p.agentType = config.AgentTypeCodex
	}
	lvxwPaint(p, rows)
	return p
}

// repaint draws another capture on p's screen, as its program would.
func repaint(t *testing.T, p *Pane, capture string) {
	t.Helper()
	p.emu.Write([]byte("\x1b[2J\x1b[H"))
	lvxwPaint(p, strings.Split(agentCapture(t, capture), "\n"))
	p.markFrameChanged()
}

// What the question answers is what the pane list with detail says, for each
// engine, with a text, an empty box, a dialog, a stopped pane and one of
// another machine.
func TestPaneTexts_SaysWhatTheListSays(t *testing.T) {
	stopped := draftPane(t, "stopped")
	stopped.alive = false
	dialog := draftPane(t, "dialog")
	dialog.dialogOpen = true
	remote := NewRemotePane("away", "peer", nil, nil, 48, 18)
	panes := []PaneView{draftPane(t, "claude"), stopped, dialog, remote, testPane("plain")}
	for _, c := range []struct{ name, engine, capture string }{
		{"codex-draft", "codex", "codex-0177-standard-120-idle-draft.txt"}, {"codex-idle", "codex", "codex-0177-standard-120-idle.txt"},
		{"codex-asks", "codex", "local-codex-0170-approval.txt"}, {"agy-draft", "agy", "local-agy-1511-draft.txt"}, {"grok-asks", "grok", "local-grok-w100h24-approve.txt"},
		{"grok-draft", "grok", "local-grok-w100h24-five.txt"},
	} {
		p := textPane(t, c.name, c.engine, strings.TrimSuffix(c.capture, ".txt"))
		p.setStrip([]string{"for " + c.name})
		panes = append(panes, p)
	}
	tu := newTestTUI()
	tu.panes = panes
	list := draftList(t, tu, true)
	got, _ := askTexts(t, tu, "")
	drafts := 0
	for name, entry := range list {
		text, ok := got[name]
		if !ok {
			t.Errorf("%s is not in the answer", name)
			continue
		}
		strip, _ := json.Marshal(text.Strip)
		draft, _ := json.Marshal(text.Draft)
		want := string(entry["draft"])
		if want == "" {
			want = "null"
		} else {
			drafts++
		}
		if string(strip) != string(entry["strip"]) || string(draft) != want {
			t.Errorf("%s: strip %s draft %s; the list says %s and %s", name, strip, draft, entry["strip"], want)
		}
	}
	if len(got) != len(panes) || drafts < 3 {
		t.Errorf("%d panes, %d with a readable box; the test needs %d and at least 3", len(got), drafts, len(panes))
	}
}

// Of two panes by one name the list's first is meant, here and there.
func TestPaneTexts_OnePaneAName(t *testing.T) {
	p := testPane("eng1")
	p.setStrip([]string{"here"})
	tu := newTestTUI()
	tu.panes = []PaneView{p, NewRemotePane("eng1", "peer", nil, nil, 48, 18)}
	_, mark := askTexts(t, tu, "")
	if got, _ := askTexts(t, tu, mark); len(got) != 0 {
		t.Errorf("two panes by one name take turns: %+v", got)
	}
	if got, _ := askTexts(t, tu, ""); !reflect.DeepEqual(got["eng1"].Strip, &[]string{"here"}) {
		t.Errorf("strip %v, want the first pane's", got["eng1"].Strip)
	}
}

// What a question costs on a rig at rest.
func BenchmarkPaneTexts_FortyQuietPanes(b *testing.B) {
	tu := newTestTUI()
	for i := range 40 {
		tu.panes = append(tu.panes, testPane(fmt.Sprint("eng", i)))
	}
	a, _ := tu.paneTextsSince("")
	for b.Loop() {
		tu.paneTextsSince(a.Mark)
	}
}

// lead2: an agent that stopped reading its input can hold its pane's screen
// for minutes. The question answers for the others all the same, tells the
// stuck pane's strip, keeps the text last read of it, and reads its box once
// it can.
func TestPaneTexts_AStuckPaneSilencesNoOther(t *testing.T) {
	stuck, other := textPane(t, "eng1", EngineCodex, "codex-0177-standard-120-idle"), testPane("eng2")
	tu := newTestTUI(stuck, other)
	_, mark := askTexts(t, tu, "")
	repaint(t, stuck, "codex-0177-standard-120-idle-draft")
	stuck.setStrip([]string{"set while stuck"})
	other.setStrip([]string{"x"})

	stuck.emu.Lock()
	type reply struct {
		got  map[string]PaneText
		mark string
	}
	answered := make(chan reply, 1)
	go func() {
		got, next := askTexts(t, tu, mark)
		answered <- reply{got, next}
	}()
	var r reply
	select {
	case r = <-answered:
	case <-time.After(5 * time.Second): // only a question that waits for the pane comes here
		stuck.emu.Unlock()
		t.Fatal("no answer while one pane is stuck")
	}
	stuck.emu.Unlock()
	if names(r.got) != "eng1 eng2" || !reflect.DeepEqual(r.got["eng1"].Strip, &[]string{"set while stuck"}) || r.got["eng1"].Draft == nil || *r.got["eng1"].Draft != "" {
		t.Errorf("while stuck: %+v, want both strips and the text last read", r.got)
	}
	got, _ := askTexts(t, tu, r.mark)
	if d := got["eng1"].Draft; d == nil || *d == "" {
		t.Errorf("free again, with nothing drawn since: %+v, want the text now in its box", got)
	}
}
