package tui

import (
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/watch"
)

func callerIs(name string) commandProbe {
	return func(net.Conn) (connIdentity, walkEnd) {
		if name == "" {
			return connIdentity{}, walkOrphan
		}
		return connIdentity{agent: name}, walkPane
	}
}

func TestCommandsByPlace(t *testing.T) {
	_, foreignKey := commandTestKeys(t)
	for _, place := range []struct {
		name                       string
		end                        walkEnd
		from, forName, source, key string
	}{
		{"own", walkPane, "eng1", "", "", ""},
		{"terminal", walkOrphan, "", "eng1", "terminal", ""},
		{"script", walkOrphan, "", "eng1", "terminal", ""},
		{"another-rig", walkOtherInitech, "other", "eng1", "another rig", ""},
		{"windows", walkLost, "eng1", "", "", ""},
		{"failed-read", walkLost, "eng1", "", "", ""},
		{"foreign-orphan", walkOrphan, "eng1", "eng2", "another rig", foreignKey},
		{"foreign-lost", walkLost, "eng1", "eng2", "another rig", foreignKey},
	} {
		for _, action := range []string{"watch_set", "watch_cancel", "watch_list", "cron_add", "cron_remove", "strip", "send"} {
			t.Run(place.name+"/"+action, func(t *testing.T) {
				stubAfter(t)
				owner := place.forName
				if owner == "" {
					owner = place.from
				}
				p := newEmuPane(owner, 80, 24)
				ui := watchTUI(t, p)
				if owner != "eng1" {
					// The foreign caller has a namesake in this rig.
					ui.panes = append(ui.panes, newEmuPane("eng1", 80, 24))
				}
				ui.strips = loadStripBook(filepath.Join(t.TempDir(), stripFileWindowOne), opsT0)
				ui.sched = newRigScheduler(t.TempDir(), ui, func() time.Time { return opsT0 })
				ui.sched.isAgent = func(n string) bool { return n == "eng1" || n == owner }
				identify := func(net.Conn) (connIdentity, walkEnd) { return connIdentity{agent: "eng1"}, place.end }
				if place.name == "windows" {
					// net.Pipe has no Unix peer PID, like TCP on Windows.
					identify = nil
				}
				ui.probeCommand = identify
				req := IPCRequest{Action: action, From: place.from}
				job := CronAddRequest{To: "qa1", Every: "5m", Message: "meeting"}
				switch action {
				case "watch_set":
					req = setIPC(place.from, beadReq("b1", "check"))
				case "watch_cancel", "watch_list":
					id, err := watchSet(ui.watches, (&validateLog{}).ok, owner, beadReq("b1", "check"), opsT0)
					if err != nil {
						t.Fatal(err)
					}
					if action == "watch_cancel" {
						req.Target = id
					}
				case "cron_add":
					req = cronAddReq(place.from, job)
				case "cron_remove":
					ui.probeCommand = callerIs(owner)
					if r := stripCall(t, ui.handleIPCCron, cronAddReq(owner, job)); !r.OK {
						t.Fatal(r.Error)
					}
					ui.probeCommand = identify
					req.Target = "s1"
				case "strip":
					req.Target = place.from
					req.Items = []string{"review"}
				case "send":
					mac := &macSide{verdict: SendVerdict{Outcome: DeliveryDelivered}}
					d := peerServe(t, mac)
					d.probeCommand = identify
					req.Target, req.Text, req.Enter = "super", "review", true
					if req.From == "" {
						req.From = OutsideSender
					}
					req.PaneKey = place.key
					r := sendVia(t, d, req)
					got := mac.asked()
					if !r.OK || len(got) != 1 || got[0].From != req.From || got[0].Text != req.Text {
						t.Fatalf("send %+v, received %+v", r, got)
					}
					return
				}
				req.PaneKey = place.key
				if place.key != "" && (action == "watch_set" || action == "cron_add") {
					r := stripCall(t, func(c net.Conn, q IPCRequest) { dispatchIPC(ui, c, q, nil) }, req)
					if r.OK || r.Error != NeedAgent || len(ui.watches.Snapshot(opsT0)) != 0 || len(ui.sched.snapshot()) != 0 {
						t.Errorf("implicit owner: got %+v, want missing name and no write", r)
					}
				}
				if action != "watch_list" && !(action == "cron_remove" && place.source == "terminal") {
					req.For = place.forName
					if req.For != "" {
						req.Action += "_for"
					}
				}
				r := stripCall(t, func(c net.Conn, q IPCRequest) { dispatchIPC(ui, c, q, nil) }, req)
				if !r.OK {
					t.Fatal(r.Error)
				}
				switch action {
				case "watch_set":
					rows := ui.watches.Snapshot(opsT0)
					if len(rows) != 1 || rows[0].Owner != owner {
						t.Fatalf("watches %+v", rows)
					}
					if rows[0].SetFrom != place.source {
						t.Fatalf("watch source %q, want %q", rows[0].SetFrom, place.source)
					}
				case "watch_list":
					var rows []WatchListing
					if json.Unmarshal([]byte(r.Data), &rows) != nil || len(rows) != 1 || rows[0].Owner != owner {
						t.Fatalf("list %s", r.Data)
					}
				case "watch_cancel":
					if n := ui.watches.WaitingFor(owner); n != 0 {
						t.Fatalf("%d waiting", n)
					}
				case "cron_add":
					jobs := ui.sched.snapshot()
					if len(jobs) != 1 || jobs[0].Owner != owner {
						t.Fatalf("jobs %+v", jobs)
					}
					if jobs[0].SetFrom != place.source {
						t.Fatalf("job source %q, want %q", jobs[0].SetFrom, place.source)
					}
				case "cron_remove":
					if jobs := ui.sched.snapshot(); len(jobs) != 0 {
						t.Fatalf("left %+v", jobs)
					}
				case "strip":
					if got := p.StripItems(); len(got) != 1 || got[0] != "review" {
						t.Fatalf("strip %q", got)
					}
				}
			})
		}
	}
}

func TestCommandOwnerBoundaries(t *testing.T) {
	for _, tc := range []struct{ caller, name, want string }{
		{"", "", "say which agent this is for: --for <agent>"},
		{"", "missing", "not an agent"},
		{"eng1", "eng2", "eng1"},
		{"eng1", "eng1", ""},
	} {
		t.Run(tc.caller+"-for-"+tc.name, func(t *testing.T) {
			stubAfter(t)
			ui := watchTUI(t, newEmuPane("eng1", 80, 24), newEmuPane("eng2", 80, 24))
			ui.probeCommand = callerIs(tc.caller)
			req := setIPC("", beadReq("b1", "review"))
			req.For = tc.name
			r := stripCall(t, ui.handleIPCWatch, req)
			if tc.want == "" {
				if !r.OK || ui.watches.WaitingFor("eng1") != 1 {
					t.Fatalf("self: %+v", r)
				}
			} else if r.OK || !strings.Contains(r.Error, tc.want) || len(ui.watches.Snapshot(opsT0)) != 0 {
				t.Fatalf("got %+v, want %q and no write", r, tc.want)
			}
		})
	}
}

func TestNamedOwnerDelivery(t *testing.T) {
	t.Run("watch", func(t *testing.T) {
		sendBubble(t, func(t *testing.T) {
			r := newDeliverRig(t, t.TempDir())
			before := watchHandlerNow
			watchHandlerNow = func() time.Time { return wdT0 }
			t.Cleanup(func() { watchHandlerNow = before })
			req := setIPC("", WatchSetRequest{Kind: watch.KindDeadline, Why: "read it", Deadline: wdT0.Add(time.Minute)})
			req.For = "eng4"
			resp := stripCall(t, r.tu.handleIPCWatch, req)
			if !resp.OK {
				t.Fatal(resp.Error)
			}
			r.tu.judgeWatchPass(wdT0.Add(time.Minute))
			r.settle()
			if !strings.Contains(r.typed(), "FIRED: read it") || r.watch(resp.Data).Delivery.Delivered.IsZero() {
				t.Fatalf("owner got %q", r.typed())
			}
		})
	})
	t.Run("job", func(t *testing.T) {
		ui, clk := cronTUI(t, newEmuPane("eng1", 80, 24))
		host := &fakeScheduleHost{refuse: map[string]string{"gone": "offline"}}
		ui.sched.host = host
		for _, to := range []string{"qa1", "gone"} {
			req := cronAddReq("", CronAddRequest{To: to, At: "2026-11-09 03:31", Message: "review"})
			req.For = "eng1"
			r := stripCall(t, ui.handleIPCCron, req)
			if !r.OK {
				t.Fatal(r.Error)
			}
		}
		ui.sched.step(clk, clockAt(9, 3, 31))
		got, _ := host.snap()
		lines := strings.Join(got, "\n")
		if !strings.Contains(lines, "qa1|eng1|[from eng1, schedule o1] review") || !strings.Contains(lines, "eng1|initech|") || !strings.Contains(lines, "offline") {
			t.Fatalf("delivery and owner alert: %q", got)
		}
	})
}

// Use the same agent name in two rigs with independent fixture keys.
func commandTestKeys(t *testing.T) (local, foreign string) {
	t.Helper()
	k := &rigPaneKey{secret: []byte("fixture")}
	other := &rigPaneKey{secret: []byte("other fixture")}
	prev := currentPaneKey()
	setProcessPaneKey(k)
	t.Cleanup(func() { setProcessPaneKey(prev) })
	return k.paneKeyFor("eng2"), other.paneKeyFor("eng1")
}

// A copied name does not override a local process, and a failed read does
// not override a valid key. A foreign process never inherits either.
func TestCommandIdentityOrder(t *testing.T) {
	local, foreign := commandTestKeys(t)
	for _, tc := range []struct {
		end                       walkEnd
		key, stamp, owner, source string
	}{
		{walkPane, local, "eng2", "eng1", ""},
		{walkLost, local, "eng1", "eng2", ""},
		{walkOrphan, local, "eng1", "eng2", ""},
		{walkOtherInitech, local, "eng1", "", "another rig"},
		{walkPane, foreign, "eng2", "eng1", ""},
		{walkOrphan, foreign, "eng1", "", "another rig"},
		{walkLost, foreign, "eng1", "", "another rig"},
		{walkLost, foreign, "", "", "another rig"},
		{walkLost, "", "eng1", "eng1", ""},
		{walkLost, "", "@operator", "", "terminal"},
		{walkLost, "", "", "", "terminal"},
	} {
		req := IPCRequest{From: tc.stamp, PaneKey: tc.key}
		c := identifyCommand(nil, req, []*Pane{{name: "eng1"}, {name: "eng2"}}, func(net.Conn) (connIdentity, walkEnd) {
			return connIdentity{agent: "eng1"}, tc.end
		})
		if c.agent != tc.owner || c.source != tc.source {
			t.Errorf("end %d, stamp %q got %+v, want %q %q", tc.end, tc.stamp, c, tc.owner, tc.source)
		}
	}
}

func TestCommandOwnershipAcrossActions(t *testing.T) {
	stubAfter(t)
	ui := watchTUI(t, newEmuPane("eng1", 80, 24), newEmuPane("eng2", 80, 24))
	ui.sched = newRigScheduler(t.TempDir(), ui, func() time.Time { return opsT0 })
	ui.sched.isAgent = func(name string) bool { return name == "eng1" || name == "eng2" }
	ui.strips = loadStripBook(filepath.Join(t.TempDir(), stripFileWindowOne), opsT0)
	call := func(req IPCRequest) IPCResponse {
		t.Helper()
		return stripCall(t, func(c net.Conn, q IPCRequest) { dispatchIPC(ui, c, q, nil) }, req)
	}
	ui.probeCommand = callerIs("")
	set := setIPC("", beadReq("b1", "review"))
	add := cronAddReq("", CronAddRequest{To: "qa1", Every: "1h", Message: "review"})
	set.For, add.For = "eng1", "eng1"
	logs := captureLogs(t)
	for _, q := range []IPCRequest{set, add} {
		if r := call(q); !r.OK {
			t.Fatal(r.Error)
		}
	}
	for _, kind := range []string{"watch", "job"} {
		if !strings.Contains(logs.String(), kind+" set from a terminal") {
			t.Errorf("missing source of %s in log", kind)
		}
	}
	cancel := IPCRequest{Action: "watch_cancel", Target: "w1", For: "eng1"}
	remove := IPCRequest{Action: "cron_remove", Target: "s1", For: "eng1"}
	strip := IPCRequest{Action: "strip", For: "eng1", Items: []string{"item"}}
	for _, q := range []IPCRequest{set, cancel, add, remove, strip} {
		ui.probeCommand = callerIs("eng2")
		q.From = "eng1"
		if r := call(q); r.OK || !strings.Contains(r.Error, "only eng2") {
			t.Errorf("%s as eng2: %+v", q.Action, r)
		}
		ui.probeCommand = func(net.Conn) (connIdentity, walkEnd) { return connIdentity{}, walkOtherInitech }
		q.For = ""
		if r := call(q); r.OK || r.Error != NeedAgent {
			t.Errorf("%s unnamed: %+v", q.Action, r)
		}
		q.Action += "_for"
		if r := call(q); r.OK || r.Error != NeedAgent {
			t.Errorf("%s empty: %+v", q.Action, r)
		}
	}
	if ui.watches.WaitingFor("eng1") != 1 || len(ui.sched.snapshot()) != 1 || len(ui.strips.get("eng1")) != 0 {
		t.Fatal("a refusal changed state")
	}
	ui.probeCommand = callerIs("eng1")
	cancel.For, remove.For = "", ""
	for _, q := range []IPCRequest{cancel, remove} {
		if r := call(q); !r.OK {
			t.Fatalf("owner %s: %s", q.Action, r.Error)
		}
	}
}

func TestCommandWatchLimitIsTheOwners(t *testing.T) {
	ui, load := watchMachine(t)
	ui.panes = []PaneView{newEmuPane("eng1", 80, 24)}
	load("ceiling: {sessions: 17}\n---\nwatches:\n  max_waiting_per_owner: 1\n")
	req := setIPC("", WatchSetRequest{Kind: watch.KindDeadline, Why: "review", Deadline: opsT0.Add(time.Hour)})
	req.For = "eng1"
	if r := stripCall(t, ui.handleIPCWatch, req); !r.OK {
		t.Fatal(r.Error)
	}
	if r := setDeadline(t, ui, "eng1", 2); r.OK || !strings.Contains(r.Error, "at most 1") || ui.watches.WaitingFor("eng1") != 1 {
		t.Errorf("second watch %+v", r)
	}
}
