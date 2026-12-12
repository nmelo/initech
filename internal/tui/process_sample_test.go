package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Count at the executable boundary so a second ps for just the name also
// counts. The same list answers the old separate queries and the batch.
func samplePanes(t *testing.T) (*TUI, func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the counting ps fixture runs under /bin/sh")
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PS_CALLS", calls)
	t.Setenv("PS_RESULT", "ok")
	const ps = `#!/bin/sh
echo x >> "$PS_CALLS"
case "$PS_RESULT" in
  fail) exit 1 ;;
  empty) exit 0 ;;
  malformed) echo "bad row"; exit 0 ;;
esac
case "$*" in
  "-o comm= -p 10") echo /bin/sh; exit ;;
  "-o comm= -p 11") echo "/opt/My Tools/Agent  Two"; exit ;;
  "-o comm= -p 19") exit 1 ;;
  "-o comm= -p "*) echo job; exit ;;
  "-A -o pid= -o ppid= -o etime= -o comm=") printf '10 1 00:01 sh\n20 10 00:01 claude\n'; exit ;;
  "-eo pid=,ppid=,rss="|"-eo pid=,ppid=,rss=,comm=") ;;
  *) exit 2 ;;
esac
printf '%s\n' '  10  1  22 /bin/sh' '30 20 900 claude' '20 10 80 worker' '31 10 300 helper' \
 '11 1 400 /opt/My Tools/Agent  Two' '32 11 100 worker' '12 1 12 job' '13 1 13 job' \
 '14 1 14 job' '15 1 15 job' '16 1 16 job' '17 1 17 job' '18 1 18 job' '45 1 9000 elsewhere'
`
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(ps), 0700); err != nil {
		t.Fatal(err)
	}
	var panes []*Pane
	for pid := 10; pid < 20; pid++ {
		panes = append(panes, &Pane{name: fmt.Sprint("pane", pid), alive: true, pid: pid})
	}
	return newTestTUI(panes...), func() int {
		b, err := os.ReadFile(calls)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(b), "x")
	}
}

var sampleRSS = []int64{900, 400, 12, 13, 14, 15, 16, 17, 18, 0}
var sampleNames = []string{"sh", "Agent  Two", "job", "job", "job", "job", "job", "job", "job", ""}

func TestPollAllRSS_OneListForTenPanes(t *testing.T) {
	ui, calls := samplePanes(t)
	ui.panes[9].(*Pane).setMemoryRSS(42) // a gone process on a good list really clears
	ui.pollAllRSS()
	if n := calls(); n != 1 {
		t.Errorf("one monitor round started ps %d times, want 1", n)
	}
	for i, want := range sampleRSS {
		if got := ui.panes[i].(*Pane).MemoryRSS(); got != want {
			t.Errorf("pane %d RSS %d, want %d", i, got, want)
		}
	}
}

func TestCeiling_SharesTheMonitorListForAwakeCount(t *testing.T) {
	ui, calls := samplePanes(t)
	ui.ceiling.reads = ceilingAt(t, 1).reads()
	ui.ceiling.reads.procTable = defaultCeilingReads().procTable
	ui.pollAllRSS()
	before := calls()
	ui.stepCeiling(time.Now())
	r, _, _, _ := ui.ceiling.gate.Snapshot()
	if !r.AwakeOK || r.Awake != 1 || calls() != before {
		t.Fatalf("awake=%d known=%v, extra ps calls=%d, want 1 true 0", r.Awake, r.AwakeOK, calls()-before)
	}
}

func TestRefreshTopData_OneListOffMainForTenPanes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Both channels in the worker's runOnMain select live in the bubble.
		ui, calls := samplePanes(t)
		ui.ipcCh = make(chan ipcAction, 1)
		ui.mainGoroutineID = currentGoroutineID()
		ui.processes.read = func() (*procTree, error) {
			if currentGoroutineID() == ui.mainGoroutineID {
				t.Error("top read ps on the main goroutine")
			}
			return readResourceTree()
		}
		ui.cmdTop()
		ui.refreshTopData()
		synctest.Wait()
		if n := calls(); n != 1 {
			t.Errorf("one top refresh started ps %d times, want 1", n)
		}
		// Force a rebuild while the result is still waiting for the UI.
		// The worker may fill process fields only on the current rows.
		ui.top.selected = 1
		ui.panes[0], ui.panes[1] = ui.panes[1], ui.panes[0]
		ui.topReconcile()
		ui.refreshTopData()
		select {
		case op := <-ui.ipcCh:
			op.fn()
			close(op.done)
		default:
			t.Error("top did not dispatch its result from a worker")
		}
		if calls() != 1 || len(ui.ipcCh) != 0 || ui.top.selected != 0 || ui.top.data[0].PID != 11 {
			t.Fatal("duplicated work or lost the highlighted pane during the read")
		}
		for _, e := range ui.top.data {
			i := e.PID - 10
			if e.RSS != sampleRSS[i] || e.Comm != sampleNames[i] {
				t.Errorf("pid %d got %d %q, want %d %q", e.PID, e.RSS, e.Comm, sampleRSS[i], sampleNames[i])
			}
		}
	})
}

func TestPollAllRSS_UnreadableListPreservesFiguresAndWarnsOnce(t *testing.T) {
	for _, mode := range []string{"fail", "empty", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			ui, _ := samplePanes(t)
			logs := captureLogs(t)
			ui.pollAllRSS()
			t.Setenv("PS_RESULT", mode)
			ui.pollAllRSS()
			for i, want := range sampleRSS {
				if got := ui.panes[i].(*Pane).MemoryRSS(); got != want {
					t.Errorf("pane %d RSS after bad read %d, want %d", i, got, want)
					break
				}
			}
			if n := strings.Count(logs.String(), "level=WARN"); n != 1 {
				t.Errorf("warnings=%d, want 1", n)
			}
		})
	}
}

func TestRefreshTopData_OneListFailureKeepsLastRows(t *testing.T) {
	ui, calls := samplePanes(t)
	logs := captureLogs(t)
	synctest.Test(t, func(t *testing.T) {
		ui.cmdTop()
		ui.refreshTopData()
		synctest.Wait()
		t.Setenv("PS_RESULT", "empty")
		<-time.After(2 * time.Second) // virtual time in this bubble
		ui.refreshTopData()
		synctest.Wait()
		if got := ui.top.data[0]; got.RSS != 900 || got.Comm != "sh" {
			t.Errorf("after failed refresh got %d %q, want 900 sh", got.RSS, got.Comm)
		}
		if n := strings.Count(logs.String(), "level=WARN"); n != 1 || calls() != 2 {
			t.Errorf("warnings=%d reads=%d, want 1 and 2", n, calls())
		}
	})
}

// A freshly woken pane can be younger than the monitor's latest list.
// The gate resets admissions after the CPU sample, so it must count that pane.
func TestCeiling_SharedListIncludesWakesDuringCPURead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ui, _ := samplePanes(t)
		p := ui.panes[0].(*Pane)
		p.pid = 0
		ui.processes.latest.Store(parseProcTable("11 1 00:01 sh", time.Now().Add(-time.Second)))
		ui.ceiling.reads = ceilingAt(t, 1).reads()
		ui.ceiling.reads.procTable = defaultCeilingReads().procTable
		ui.ceiling.reads.cpu = func() (float64, error) {
			p.pid, p.startedAt = 10, time.Now()
			return 19, nil
		}
		ui.stepCeiling(time.Now())
		r, _, _, _ := ui.ceiling.gate.Snapshot()
		if !r.AwakeOK || r.Awake != 1 {
			t.Fatalf("awake after wake during CPU read = %d known=%v, want 1 true", r.Awake, r.AwakeOK)
		}
	})
}

func TestPollAllRSS_OneWarningPerOutageAcrossReaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ui, calls := samplePanes(t)
		logs := captureLogs(t)
		ui.ceiling.reads = ceilingAt(t, 1).reads()
		ui.ceiling.reads.procTable = defaultCeilingReads().procTable
		ui.pollAllRSS()
		t.Setenv("PS_RESULT", "fail")
		ui.pollAllRSS()
		ui.stepCeiling(time.Now()) // the last good list is still fresh for the gate
		ui.pollAllRSS()
		<-time.After(2 * time.Second) // virtual time makes top request its own read
		ui.cmdTop()
		ui.refreshTopData()
		synctest.Wait()
		warnings := func() int { return strings.Count(logs.String(), "level=WARN") }
		if n := warnings(); n != 1 || calls() != 4 {
			t.Errorf("first outage: warnings=%d, reads=%d, want 1 and 4", n, calls())
		}
		t.Setenv("PS_RESULT", "ok")
		ui.pollAllRSS()
		t.Setenv("PS_RESULT", "empty")
		ui.pollAllRSS()
		if n := warnings(); n != 2 || calls() != 6 {
			t.Errorf("after recovery and a new outage: warnings=%d, reads=%d, want 2 and 6", n, calls())
		}
	})
}
