package tui

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/machine"
	"github.com/nmelo/initech/internal/watch"
)

// watchTUI is a window 1 with a real watch store, a fixed clock, and the
// connection's identity taken from the request's From (the stand-in for
// identifyConnection, which needs a real pane process behind the socket).
func watchTUI(t *testing.T, panes ...*Pane) *TUI {
	t.Helper()
	tui := newTestTUI(panes...)
	s, _ := watch.Open(filepath.Join(t.TempDir(), "watches.yaml"), opsT0)
	tui.watches = s
	origID, origNow, origVal := watchIdentify, watchHandlerNow, watchValidatorFor
	watchHandlerNow = func() time.Time { return opsT0 }
	watchValidatorFor = func(*TUI) watchValidator { return (&validateLog{}).ok }
	t.Cleanup(func() { watchIdentify, watchHandlerNow, watchValidatorFor = origID, origNow, origVal })
	return tui
}

func watchIPC(t *testing.T, tui *TUI, req IPCRequest) IPCResponse {
	t.Helper()
	watchIdentify = func(*TUI, net.Conn, string) (string, error) { return req.From, nil }
	conn := &fakeConn{}
	tui.handleIPCWatch(conn, req)
	var resp IPCResponse
	if err := json.Unmarshal(conn.written[:conn.findNewline()], &resp); err != nil {
		t.Fatalf("unparseable reply %q: %v", conn.written, err)
	}
	return resp
}

func setIPC(from string, r WatchSetRequest) IPCRequest {
	body, _ := json.Marshal(r)
	return IPCRequest{Action: "watch_set", From: from, Text: string(body)}
}

// Exercise the normal machine refresh and the real watch_set handler. Only
// the machine readings, the connection identity and the clock are faked.
func watchMachine(t *testing.T) (*TUI, func(string)) {
	t.Helper()
	stubAfter(t)
	tu := watchTUI(t)
	watchValidatorFor = func(t *TUI) watchValidator { return t.watchValidate }
	fm := ceilingAt(t, 5)
	tu.ceiling.reads = fm.reads()
	return tu, func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(fm.dir, machine.FileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		tu.stepCeiling(nil, opsT0)
	}
}

func setDeadline(t *testing.T, tu *TUI, owner string, n int) IPCResponse {
	t.Helper()
	return watchIPC(t, tu, setIPC(owner, WatchSetRequest{
		Kind: watch.KindDeadline, Why: "check back", Deadline: opsT0.Add(time.Duration(n) * time.Hour),
	}))
}

func TestWatchIPC_MachineLimit(t *testing.T) {
	const first = "ceiling: {sessions: 17}\n"
	const both = first + "---\nwatches:\n  max_waiting_per_owner: "
	for _, tc := range []struct {
		name, body string
		limit      int
	}{
		{"forty", both + "40", 40},
		{"no_setting", first, 20},
		{"bad_first_load", both + "0", 20},
		{"one", both + "1", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tu, read := watchMachine(t)
			read(tc.body)
			for n := 1; n <= tc.limit; n++ {
				if r := setDeadline(t, tu, "super", n); !r.OK {
					t.Fatalf("watch %d refused: %s", n, r.Error)
				}
			}
			r := setDeadline(t, tu, "super", tc.limit+1)
			want := fmt.Sprintf("an agent holds at most %d waiting watches (machine.yaml, watches.max_waiting_per_owner)", tc.limit)
			if r.OK || r.Error != want || tu.watches.WaitingFor("super") != tc.limit {
				t.Fatalf("watch %d: %+v, waiting %d, want refusal %q", tc.limit+1, r, tu.watches.WaitingFor("super"), want)
			}
			if r := setDeadline(t, tu, "eng6", 1); !r.OK {
				t.Fatalf("second owner refused: %s", r.Error)
			}
		})
	}
}

func TestWatchIPC_MachineLimitReload(t *testing.T) {
	tu, read := watchMachine(t)
	logs := captureLogs(t)
	read("ceiling: {sessions: 17}\n---\nwatches: {max_waiting_per_owner: 2}")
	const broken = "ceiling: {sessions: 99}\n---\nwatches:\n  max_waiting_per_owner: ["
	read(broken)
	read(broken)
	if _, c, _, _ := tu.ceiling.gate.Snapshot(); c.Sessions != 17 {
		t.Errorf("bad second document changed the ceiling to %+v", c)
	}
	log := logs.String()
	if strings.Count(log, "watches.max_waiting_per_owner") != 1 ||
		!strings.Contains(log, "machine.yaml") || !strings.Contains(log, "line 4") ||
		!strings.Contains(log, "keeping the last good settings") {
		t.Errorf("want one machine.yaml warning with key and line, got %q", log)
	}
	if !setDeadline(t, tu, "super", 1).OK || !setDeadline(t, tu, "super", 2).OK || setDeadline(t, tu, "super", 3).OK {
		t.Fatal("failed read lost the last good limit of two")
	}
	read("ceiling: {}\n---\nwatches: {max_waiting_per_owner: 1}")
	if r := setDeadline(t, tu, "super", 3); r.OK || !strings.Contains(r.Error, "at most 1 ") || tu.watches.WaitingFor("super") != 2 {
		t.Fatalf("lowering must preserve both existing watches and refuse additions: %+v", r)
	}
	read("ceiling: {}")
	if r := setDeadline(t, tu, "super", 3); !r.OK {
		t.Fatalf("removing the setting did not restore the default: %s", r.Error)
	}
}

// Through the real handler: the owner is the connection's, set stores it,
// list shows it, cancel ends it.
func TestWatchIPC_SetListCancel_OwnerFromTheConnection(t *testing.T) {
	tui := watchTUI(t)
	resp := watchIPC(t, tui, setIPC("eng6", beadReq("ini-a", "read it")))
	if !resp.OK || resp.Data != "w1" {
		t.Fatalf("set = %+v", resp)
	}
	if ws := tui.watches.Snapshot(opsT0); len(ws) != 1 || ws[0].Owner != "eng6" {
		t.Fatalf("stored = %+v", ws)
	}
	resp = watchIPC(t, tui, IPCRequest{Action: "watch_list", From: "eng6", Text: `{}`})
	var rows []WatchListing
	json.Unmarshal([]byte(resp.Data), &rows)
	if !resp.OK || len(rows) != 1 || rows[0].ID != "w1" {
		t.Fatalf("list = %+v", resp)
	}
	if resp = watchIPC(t, tui, IPCRequest{Action: "watch_cancel", From: "eng4", Target: "w1"}); resp.OK {
		t.Errorf("eng4 cancelled eng6's watch: %+v", resp)
	}
	if resp = watchIPC(t, tui, IPCRequest{Action: "watch_cancel", From: "eng6", Target: "w1"}); !resp.OK || resp.Data != "cancelled w1" {
		t.Errorf("own cancel = %+v", resp)
	}
}

func TestWatchIPC_DirectLeadListsOneAgentReadOnly(t *testing.T) {
	stubAfter(t)
	ui := watchTUI(t)
	ui.project = &config.Project{Leads: map[string]string{
		"eng1": "coach", "eng2": "other", "coach": "chief",
	}}
	for _, owner := range []string{"eng1", "eng2", "coach"} {
		if r := setDeadline(t, ui, owner, 1); !r.OK {
			t.Fatalf("set for %s: %s", owner, r.Error)
		}
	}
	list := func(caller, target string) IPCResponse {
		return watchIPC(t, ui, IPCRequest{Action: "watch_list", From: caller, Target: target, Text: `{"all":true}`})
	}
	for _, caller := range []string{"coach", "super", ""} {
		r := list(caller, "eng1")
		var rows []WatchListing
		if !r.OK || json.Unmarshal([]byte(r.Data), &rows) != nil || len(rows) != 1 ||
			rows[0].Owner != "eng1" || rows[0].ID != "w1" || rows[0].State != watch.Waiting {
			t.Errorf("list eng1 as %q, want only its waiting w1, got %+v", caller, r)
		}
	}
	refused := func(r IPCResponse) bool {
		return !r.OK && r.Data == "" && r.Error != "" && !strings.ContainsAny(r.Error, "\r\n")
	}
	for _, tc := range []struct{ caller, target string }{
		{"coach", "eng2"}, {"chief", "eng1"}, {"eng2", "eng1"}, {"coach", ""}, {"super", "remote:eng1"},
	} {
		if r := list(tc.caller, tc.target); !refused(r) {
			t.Errorf("list as %q for %q should be refused, got %+v", tc.caller, tc.target, r)
		}
	}
	r := watchIPC(t, ui, IPCRequest{Action: "watch_list", From: "coach"})
	var own []WatchListing
	if !r.OK || json.Unmarshal([]byte(r.Data), &own) != nil || len(own) != 1 || own[0].Owner != "coach" {
		t.Errorf("plain list should still show only the lead's own watches, got %+v", r)
	}
	if r := watchIPC(t, ui, IPCRequest{Action: "watch_cancel", From: "coach", Target: "w1"}); !refused(r) ||
		!strings.Contains(r.Error, "only its own") || ui.watches.WaitingFor("eng1") != 1 {
		t.Errorf("lead cancel should leave w1 waiting, got %+v", r)
	}
	ui.project = nil
	if r := list("coach", "eng1"); !refused(r) {
		t.Errorf("list without a project should be refused, got %+v", r)
	}
}

func TestWatchIPC_LeadComesFromTheConnection(t *testing.T) {
	ui := watchTUI(t)
	ui.project = &config.Project{Leads: map[string]string{"eng1": "coach"}}
	watchIdentify = func(*TUI, net.Conn, string) (string, error) { return "eng2", nil }
	conn := &fakeConn{}
	ui.HandleExtended(conn, IPCRequest{Action: "watch_list", From: "coach", Target: "eng1", Text: `{"all":true}`}, nil)
	var r IPCResponse
	if err := json.Unmarshal(conn.written[:conn.findNewline()], &r); err != nil || r.OK || r.Data != "" || !strings.Contains(r.Error, "lead") {
		t.Fatalf("claimed lead should be refused even for an empty list: %+v, %v", r, err)
	}
}

// Outside any pane: set and cancel are refused, list --all is answered.
func TestWatchIPC_OutsideAPane(t *testing.T) {
	tui := watchTUI(t)
	watchIPC(t, tui, setIPC("eng6", beadReq("ini-a", "w")))
	if resp := watchIPC(t, tui, setIPC("", beadReq("ini-b", "w"))); resp.OK || !strings.Contains(resp.Error, "inside your agent's pane") {
		t.Errorf("set outside = %+v", resp)
	}
	if resp := watchIPC(t, tui, IPCRequest{Action: "watch_cancel", Target: "w1"}); resp.OK {
		t.Errorf("cancel outside = %+v", resp)
	}
	if resp := watchIPC(t, tui, IPCRequest{Action: "watch_list", Text: `{"all":true}`}); !resp.OK {
		t.Errorf("list --all outside = %+v", resp)
	}
	if n := len(tui.watches.Snapshot(opsT0)); n != 1 {
		t.Errorf("%d watches, want only eng6's", n)
	}
}

// A window with no store (a second window, initech serve, before load)
// refuses every action with one line and sets nothing.
func TestWatchIPC_NoStore_RefusesEveryAction(t *testing.T) {
	tui := watchTUI(t)
	tui.watches = nil
	for _, req := range []IPCRequest{setIPC("eng6", beadReq("ini-a", "w")),
		{Action: "watch_list", From: "eng6"}, {Action: "watch_cancel", From: "eng6", Target: "w1"}} {
		if resp := watchIPC(t, tui, req); resp.OK || !strings.Contains(resp.Error, "keeps no watches") {
			t.Errorf("%s = %+v", req.Action, resp)
		}
	}
}

// The validator's refusal is the answer, and nothing is stored.
func TestWatchIPC_TheValidatorsRefusal_SetsNothing(t *testing.T) {
	tui := watchTUI(t)
	watchValidatorFor = func(*TUI) watchValidator {
		return func(watch.Kind, map[string]string, string) error { return errUnknownBeadForTest }
	}
	if resp := watchIPC(t, tui, setIPC("eng6", beadReq("ini-zzz", "w"))); resp.OK || resp.Error != errUnknownBeadForTest.Error() {
		t.Errorf("set = %+v", resp)
	}
	if n := len(tui.watches.Snapshot(opsT0)); n != 0 {
		t.Errorf("%d stored", n)
	}
}

var errUnknownBeadForTest = errorString("ini-zzz is not a bead bd knows; nothing set")

type errorString string

func (e errorString) Error() string { return string(e) }

// A sleeping owner's watch says it wakes, unless it holds until the owner wakes.
func TestWatchIPC_ListSaysWhenALineWillWakeItsOwner(t *testing.T) {
	p := &Pane{name: "eng6"}
	p.suspended = true
	tui := watchTUI(t, p)
	watchIPC(t, tui, setIPC("eng6", beadReq("ini-a", "wakes me")))
	held := beadReq("ini-b", "holds")
	held.HoldIfAsleep = true
	watchIPC(t, tui, setIPC("eng6", held))
	var rows []WatchListing
	json.Unmarshal([]byte(watchIPC(t, tui, IPCRequest{Action: "watch_list", From: "eng6", Text: `{}`}).Data), &rows)
	for _, r := range rows {
		if r.Wakes != !r.HoldIfAsleep {
			t.Errorf("%s (%s): wakes=%v", r.ID, r.Why, r.Wakes)
		}
	}
}

// watch_count is how many waiting watches an agent holds, for the kept line
// of clear and restart; ended watches do not count.
func TestWatchIPC_Count_IsTheAgentsWaitingWatches(t *testing.T) {
	tui := watchTUI(t)
	watchIPC(t, tui, setIPC("eng6", beadReq("ini-a", "w")))
	watchIPC(t, tui, setIPC("eng6", beadReq("ini-b", "w")))
	watchIPC(t, tui, setIPC("eng4", beadReq("ini-c", "w")))
	watchIPC(t, tui, IPCRequest{Action: "watch_cancel", From: "eng6", Target: "w2"})
	if resp := watchIPC(t, tui, IPCRequest{Action: "watch_count", Target: "eng6"}); !resp.OK || resp.Data != "1" {
		t.Errorf("count = %+v, want 1", resp)
	}
}

// The owner is the connection's, never what the request says about itself:
// a request claiming eng4 from eng6's pane sets eng6's watch.
func TestWatchIPC_TheOwnerIsTheConnections_NotTheRequests(t *testing.T) {
	tui := watchTUI(t)
	watchIdentify = func(*TUI, net.Conn, string) (string, error) { return "eng6", nil }
	body, _ := json.Marshal(beadReq("ini-a", "w"))
	conn := &fakeConn{}
	tui.handleIPCWatch(conn, IPCRequest{Action: "watch_set", From: "eng4", Text: string(body)})
	if ws := tui.watches.Snapshot(opsT0); len(ws) != 1 || ws[0].Owner != "eng6" {
		t.Errorf("stored = %+v, want eng6's", ws)
	}
}

// Feed it nothing: an empty or unreadable set is refused and sets nothing.
func TestWatchIPC_AnEmptyOrUnreadableSet_SetsNothing(t *testing.T) {
	tui := watchTUI(t)
	for _, text := range []string{"", "{", "[]"} {
		if resp := watchIPC(t, tui, IPCRequest{Action: "watch_set", From: "eng6", Text: text}); resp.OK {
			t.Errorf("%q was set: %+v", text, resp)
		}
	}
	if n := len(tui.watches.Snapshot(opsT0)); n != 0 {
		t.Errorf("%d stored", n)
	}
}

// Reachability: through 2B's real watchValidate (not a stand-in), against
// a bead poll that knows ini-a: a plain deadline and ini-a are set, a bead
// the poll does not know is refused, and so is a status ini-a already has.
// (Before window 1's first poll 2B cannot know which beads exist and lets the
// id through; that window is 2B's, by design.)
func TestWatchIPC_TheRealValidator_IsTheOneSetRuns(t *testing.T) {
	tui := watchTUI(t)
	tui.watchBeads = map[string]bdBead{"ini-a": {ID: "ini-a", Status: "in_progress"}}
	watchValidatorFor = func(t *TUI) watchValidator { return t.watchValidate }
	if resp := watchIPC(t, tui, setIPC("eng6", beadReq("ini-a", "read it"))); !resp.OK {
		t.Fatalf("ini-a refused: %+v", resp)
	}
	already := beadReq("ini-a", "w")
	already.Params["status"] = "in_progress"
	if resp := watchIPC(t, tui, setIPC("eng6", already)); resp.OK || !strings.Contains(resp.Error, "already in_progress") {
		t.Errorf("a status the bead already has: %+v", resp)
	}
	dl := WatchSetRequest{Kind: watch.KindDeadline, Why: "tell me at eleven", Deadline: opsT0.Add(time.Hour)}
	if resp := watchIPC(t, tui, setIPC("eng6", dl)); !resp.OK {
		t.Fatalf("plain deadline refused: %+v", resp)
	}
	resp := watchIPC(t, tui, setIPC("eng6", beadReq("ini-nope", "w")))
	if resp.OK {
		t.Fatalf("a bead the poll never saw was accepted: %+v", resp)
	}
	if !strings.Contains(resp.Error, "no bead ini-nope") {
		t.Errorf("refusal = %q", resp.Error)
	}
	if n := len(tui.watches.Snapshot(opsT0)); n != 2 {
		t.Errorf("%d stored, want ini-a's and the deadline", n)
	}
}

// An agent under initech serve keeps no watches: the daemon answers every
// watch action with the no-store line (exit 1 at the command), never
// "unknown action", which the command would read as an older initech and
// tell the agent to restart (exit 2), which cannot help.
func TestDaemon_WatchActions_AreTheNoStoreLine_NotUnknownAction(t *testing.T) {
	d := &Daemon{}
	for _, action := range []string{"watch_set", "watch_list", "watch_cancel", "watch_count"} {
		conn := &fakeConn{}
		if !d.HandleExtended(conn, IPCRequest{Action: action, From: "eng6"}, nil) {
			t.Errorf("%s: the daemon left it unhandled, so it reads as unknown action", action)
			continue
		}
		var resp IPCResponse
		if err := json.Unmarshal(conn.written[:conn.findNewline()], &resp); err != nil {
			t.Fatalf("%s: unparseable reply %q", action, conn.written)
		}
		if resp.OK || resp.Error != watchNoStoreLine {
			t.Errorf("%s = %+v, want %q", action, resp, watchNoStoreLine)
		}
	}
}
