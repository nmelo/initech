package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/machine"
)

type quitReplyConn struct {
	dispatchConn
	beforeReply func()
}

func (c *quitReplyConn) Write(b []byte) (int, error) {
	if len(c.written) == 0 {
		c.beforeReply()
	}
	return c.dispatchConn.Write(b)
}

func TestCeilingShutdown_LastWriteIsZero(t *testing.T) {
	fm := ceilingAt(t, 5)
	fm.ps = "10 1 01:00 claude\n11 1 01:00 claude\n12 1 01:00 claude\n13 1 01:00 claude\n14 1 01:00 claude\n"
	panes := []*Pane{testPane("a"), testPane("b"), testPane("c"), testPane("d"), testPane("e")}
	for i, p := range panes {
		p.pid = 10 + i
	}
	now := time.Unix(1000, 0)
	tui := newTestTUI(panes...)
	tui.ceiling.reads = fm.reads()
	check := func(phase string, want int) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(fm.dir, machine.FleetDir, "initech.json"))
		if err != nil {
			t.Fatal(err)
		}
		var f machine.FleetFile
		if json.Unmarshal(data, &f) != nil || f.Rig != "initech" || f.PID != os.Getpid() || f.Awake != want {
			t.Errorf("%s: fleet file = %s, want this window with %d awake", phase, data, want)
		}
	}
	tui.stepCeiling(now)
	check("running", 5)

	// Quit while the next tick is reading the process table. It has
	// already taken its five sightings and will finish after the quit.
	sample := tui.ceiling.reads.procTable
	tui.ceiling.reads.procTable = func() (*procTree, error) {
		conn := &quitReplyConn{beforeReply: func() { check("before OK", 0) }}
		tui.handleIPCQuit(conn)
		if resp := decodeDispatchResponse(t, &conn.dispatchConn); !resp.OK || len(resp.Notices) != 0 {
			t.Fatalf("quit: %+v", resp)
		}
		check("at quit", 0)
		return sample()
	}
	tui.stepCeiling(now.Add(machine.WriteEvery))
	select {
	case <-tui.quitCh:
	default:
		t.Fatal("the second sample did not run the quit handler")
	}
	check("after late tick", 0)

	// A local quit has no IPC handler to publish the final zero.
	local := newTestTUI(panes...)
	local.ceiling.reads = fm.reads()
	local.stepCeiling(now)
	check("local running", 5)
	local.requestQuit()
	check("local quit", 0)
}

func TestCeilingShutdown_FailedFinalWriteStillStops(t *testing.T) {
	fm := ceilingAt(t, 5)
	tui := ceilingTUI(t, fm, time.Unix(1000, 0))
	// A directory in the way makes rename fail even for a privileged user.
	path := filepath.Join(fm.dir, machine.FleetDir, "initech.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	logs := captureLogs(t)
	conn := &dispatchConn{}
	tui.handleIPCQuit(conn)
	select {
	case <-tui.quitCh:
	default:
		t.Fatal("failed fleet write prevented shutdown")
	}
	resp := decodeDispatchResponse(t, conn)
	if !resp.OK || len(resp.Notices) != 1 || !strings.HasPrefix(resp.Notices[0], "note: could not clear this rig's machine count (") ||
		!strings.HasSuffix(resp.Notices[0], "); it stops counting within 3 minutes") {
		t.Errorf("quit reply: %+v", resp)
	}
	if countLines(logs, "initech.json") != 1 || countLines(logs, "\n") != 1 {
		t.Errorf("want one log line naming the file: %s", logs.String())
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		t.Fatalf("shutdown removed something other than its fleet file: %v", err)
	}
}

func TestCeilingShutdown_ViewerLeavesWriterAlone(t *testing.T) {
	fm := ceilingAt(t, 5)
	f := machine.FleetFile{Rig: "initech", PID: 123, Time: time.Unix(1000, 0).UTC(), Awake: 5}
	if err := machine.WriteFleet(fm.dir, f); err != nil {
		t.Fatal(err)
	}
	viewer := newTestTUI()
	// Run takes its boot reading before loading the window assignment.
	viewer.viewerProcess = true
	viewer.ceiling.reads = fm.reads()
	viewer.stepCeiling(f.Time)
	viewer.windowID = WindowPeerName(2)
	viewer.requestQuit()
	data, err := os.ReadFile(filepath.Join(fm.dir, machine.FleetDir, "initech.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got machine.FleetFile
	if json.Unmarshal(data, &got) != nil || got != f {
		t.Fatalf("viewer changed window 1's count: %s", data)
	}
}
