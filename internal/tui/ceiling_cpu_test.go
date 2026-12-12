package tui

import (
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestCeiling_ResumeUsesCPU(t *testing.T) {
	for _, tc := range []struct {
		name        string
		load, cpu   float64
		freeGB      int64
		wantRefusal string
	}{
		{"idle Mac", 45, 19, 16, ""},
		{"busy below load limit", 5, 90, 16, "CPU 90% over 2 s at or over 90%"},
		{"low memory", 45, 19, 6, "6.0 GB free at or under 8 GB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				parked := NewParkedPane(PaneConfig{Name: "eng1"}, 10, 40)
				tui := newTestTUI(parked)
				tui.agentEvents = make(chan AgentEvent, 64)
				var spawned atomic.Int32
				tui.paneSpawner = fakePaneSpawner(t, &spawned)
				fm := ceilingAt(t, tc.load)
				fm.freeKB = tc.freeGB * 1024 * 1024
				tui.ceiling.reads = fm.reads()
				tui.ceiling.reads.cpu = func() (float64, error) { return tc.cpu, nil }
				tui.stepCeiling(time.Now())
				resp := ipcCall(t, func(c net.Conn) { tui.handleIPCResume(c, IPCRequest{Target: "eng1"}) })
				p := tui.panes[0].(*Pane)
				if p != parked {
					defer p.Close()
				}
				if tc.wantRefusal == "" {
					if !resp.OK || spawned.Load() != 1 || p == parked || p.IsSuspended() {
						t.Fatalf("wake: %+v, spawned %d", resp, spawned.Load())
					}
					return
				}
				if resp.OK || spawned.Load() != 0 || p != parked || !p.IsSuspended() ||
					!strings.Contains(resp.Error, tc.wantRefusal) || resp.Error != p.ceilingNoteText() {
					t.Fatalf("hold: %+v, spawned %d, note %q", resp, spawned.Load(), p.ceilingNoteText())
				}
			})
		})
	}
}

func TestCeiling_CPUFleet(t *testing.T) {
	prev := ceilingDefaults
	t.Cleanup(func() { ceilingDefaults = prev })
	now := time.Unix(1000, 0)
	for _, tc := range []struct {
		cpu, load float64
		err       error
		held      bool
		want      string
	}{
		{19, 45, nil, false, "CPU 19% over 2 s"},
		{98.5, 5, nil, true, "CPU 98.5% over 2 s"},
		{19, 45, errors.New("no CPU"), true, "load 45"},
		{100, 5, errors.ErrUnsupported, false, "load 5"},
	} {
		reads := ceilingAt(t, tc.load).reads()
		reads.cpu = func() (float64, error) { return tc.cpu, tc.err }
		ceilingDefaults = func() ceilingReads { return *reads }
		tui := newTestTUI()
		tui.stepCeiling(now)
		f, direct := tui.FleetSnapshot(), ReadFleetNow(now)
		if tui.ceiling.logged["CPU"] != (tc.err != nil && !errors.Is(tc.err, errors.ErrUnsupported)) {
			t.Errorf("CPU error %v, logged %v", tc.err, tui.ceiling.logged)
		}
		if strings.Contains(f.Line, "90% CPU") != (tc.err == nil) {
			t.Errorf("wrong active limit: %s", f.Line)
		}
		if f.AtCeiling != tc.held || direct.AtCeiling != tc.held || f.Line != direct.Line ||
			!strings.Contains(f.Line, tc.want) || f.Load == nil || *f.Load != tc.load {
			t.Errorf("CPU %g, load %g: window %+v, uncached %+v", tc.cpu, tc.load, f, direct)
		}
	}
}

// A wake that completes during sampling must count when Step resets admissions.
func TestCeiling_CountsWakesDuringCPURead(t *testing.T) {
	fm := ceilingAt(t, 5)
	fm.ps = "501 1 01:00 claude\n"
	p := testPane("worker")
	tu := newTestTUI(p)
	tu.ceiling.reads = fm.reads()
	tu.ceiling.reads.cpu = func() (float64, error) {
		p.pid = 501
		return 19, nil
	}
	synctest.Test(t, func(t *testing.T) {
		tu.refreshMachineCeiling(time.Now())
		synctest.Wait()
	})
	r, _, _, _ := tu.ceiling.gate.Snapshot()
	if !r.AwakeOK || r.Awake != 1 {
		t.Fatalf("awake after the CPU read: %+v", r)
	}
}

// A window that closed while sampling cannot publish a new machine reading.
func TestCeiling_QuitDuringCPURead(t *testing.T) {
	tu := newTestTUI()
	tu.ipcCh = make(chan ipcAction)
	tu.ceiling.reads = ceilingAt(t, 5).reads()
	tu.ceiling.reads.cpu = func() (float64, error) {
		close(tu.quitCh)
		return 95, nil
	}
	tu.stepCeiling(time.Unix(1000, 0))
	if f := tu.FleetSnapshot(); f != nil {
		t.Fatalf("published after quit: %+v", f)
	}
}
