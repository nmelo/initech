package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/tui"
)

// Run through Cobra so the fixture exercises argument parsing, project
// discovery, the real file names and the printed columns together.
func utilCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out, stderr bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs(append([]string{"util"}, args...))
	defer func() {
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
	}()
	for _, name := range []string{"since", "until"} {
		f := utilCmd.Flags().Lookup(name)
		if err := f.Value.Set(""); err != nil {
			t.Fatal(err)
		}
		f.Changed = false
	}
	err := rootCmd.Execute()
	if stderr.Len() != 0 {
		t.Errorf("unexpected Cobra diagnostic (Execute prints the error): %s", stderr.String())
	}
	return strings.Join(strings.Fields(out.String()), " "), err
}

func utilProject(t *testing.T, backup, current string) {
	t.Helper()
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", filepath.Join(t.TempDir(), "absent.sock"))
	old := utilNow
	utilNow = func() time.Time { return time.Date(2025, 1, 1, 1, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { utilNow = old })
	dir := t.TempDir()
	writeTestConfig(t, dir, []string{"eng1", "eng2", "qa1"})
	t.Chdir(dir)
	if err := os.Mkdir(".initech", 0700); err != nil {
		t.Fatal(err)
	}
	for suffix, data := range map[string]string{".1": backup, "": current} {
		if data != "" {
			if err := os.WriteFile(filepath.Join(".initech", "initech.log"+suffix), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

const utilEnd = "2025-01-01T01:00:00Z"

func TestUtilSharesFromTransitions(t *testing.T) {
	utilProject(t, `time=2024-12-31T18:57:00.000-05:00 level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
time=2024-12-31T23:59:00Z level=INFO msg="[activity] state changed" pane=eng2 from=dead to=suspended by=liveness
`, `time=2025-01-01T00:06:00Z level=INFO msg="[activity] state changed" pane=eng1 from=running to=waiting by=waiting-input
time=2025-01-01T00:18:00Z level=INFO msg="[activity] state changed" pane=eng1 from=waiting to=idle by=byte-recency
time=2025-01-01T00:36:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=suspended by=liveness
time=2025-01-01T00:42:00Z level=INFO msg="[activity] state changed" pane=eng1 from=suspended to=dead by=liveness
time=2025-01-01T01:00:00Z level=INFO msg="[activity] state changed" pane=eng1 from=dead to=running by=byte-recency
`)
	got, err := utilCLI(t, "eng1,eng2", "--since", "1h", "--until", utilEnd)
	if err != nil {
		t.Fatal(err)
	}
	want := "Period 2025-01-01T00:00:00Z to 2025-01-01T01:00:00Z (1h0m0s) " +
		"Agent Running Waiting Idle Suspended Dead Unknown Covered " +
		"eng1 10% 20% 30% 10% 30% 0% 1h0m0s " +
		"eng2 0% 0% 0% 100% 0% 0% 1h0m0s " +
		"Group 5% 10% 15% 55% 15% 0% 1h0m0s"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestUtilGapsAndCoverage(t *testing.T) {
	utilProject(t, `time=2025-01-01T00:12:00Z level=INFO msg="[activity] state changed" pane=eng1 from=running to=idle by=byte-recency
time=2025-01-01T00:24:00Z level=INFO msg="[tui] exiting" pid=51
`, `time=2025-01-01T00:36:00Z level=INFO msg="[tui] starting" version=dev pid=52
time=2025-01-01T00:42:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=waiting by=waiting-input
time=2025-01-01T00:48:00Z level=INFO msg="[resource] agent suspended" agent=eng1 idle=5m
time=2025-01-01T00:54:00Z level=INFO msg="[resource] resuming agent" agent=eng1 trigger=message
time=2025-01-01T01:05:00Z level=INFO msg="[tui] exiting" pid=52
`)
	got, err := utilCLI(t, "all", "--since", "2025-01-01T00:00:00Z", "--until", utilEnd)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []string{
		"eng1 0% 10% 20% 10% 0% 60% 24m0s",
		"eng2 0% 0% 0% 0% 0% 100% 0s",
		"qa1 0% 0% 0% 0% 0% 100% 0s",
		"Group 0% 3% 7% 3% 0% 87% 8m0s",
	} {
		if !strings.Contains(got, row) {
			t.Errorf("missing %q in %s", row, got)
		}
	}
}

func TestUtilInterruptedSessionEndsAtLastRecord(t *testing.T) {
	utilProject(t, "", `time=2024-12-31T23:59:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
time=2025-01-01T00:15:00Z level=INFO msg="[perf] minute" frames=100
time=2025-01-01T01:29:59Z level=INFO msg="[logger] log hold on"
time=2025-01-01T01:30:00Z level=INFO msg="[tui] starting" pid=52
`)
	got, err := utilCLI(t, "eng1", "--since", "1h", "--until", utilEnd)
	if err != nil || !strings.Contains(got, "eng1 25% 0% 0% 0% 0% 75% 15m0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}

func TestUtilGlobsAndMeanBeforeRounding(t *testing.T) {
	utilProject(t, "", `time=2025-01-01T00:00:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
time=2025-01-01T00:00:00Z level=INFO msg="[activity] state changed" pane=eng2 from=running to=idle by=byte-recency
time=2025-01-01T00:00:21.600Z level=INFO msg="[activity] state changed" pane=eng1 from=running to=idle by=byte-recency
time=2025-01-01T01:00:00Z level=INFO msg="[perf] minute"
`)
	got, err := utilCLI(t, "eng*,eng1", "--since", "1h", "--until", utilEnd)
	if err != nil || strings.Count(got, "eng1 ") != 1 || strings.Contains(got, "qa1") ||
		!strings.Contains(got, "eng1 1% 0% 99%") || !strings.Contains(got, "eng2 0% 0% 100%") ||
		!strings.Contains(got, "Group 0% 0% 100%") {
		t.Fatalf("report %q, err %v", got, err)
	}
	got, err = utilCLI(t, "qa*", "--since", "1h", "--until", utilEnd)
	if err != nil || strings.Contains(got, "eng") || !strings.Contains(got, "qa1 0% 0% 0% 0% 0% 100% 0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}

func TestUtilRefusesPartialReport(t *testing.T) {
	utilProject(t, "", `time=2025-01-01T00:30:00Z level=INFO msg="[perf] minute"
`)
	for _, args := range [][]string{
		{"eng1"}, {"all", "--since", "0s"}, {"all", "--since", "-2m"},
		{"eng1", "--since", "yesterday"}, {"all", "--since", "1h", "--until", "nonsense"},
		{"all", "--since", "1h", "--until", ""},
		{"eng1", "--since", utilEnd, "--until", utilEnd},
		{"eng1", "--since", "1h", "--until", "9999-01-01T00:00:00Z"},
		{"eng1,absent", "--since", "1h"}, {"eng1,", "--since", "1h"},
		{"[", "--since", "1h"}, {"absent*", "--since", "1h"},
	} {
		got, err := utilCLI(t, args...)
		if exitCode(err) != 1 || got != "" || strings.Contains(err.Error(), "\n") {
			t.Errorf("%v: want one error and no report, got %q, %v", args, got, err)
		}
	}
	if err := os.Mkdir(filepath.Join(".initech", "initech.log.1"), 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := utilCLI(t, "all", "--since", "1h", "--until", utilEnd); exitCode(err) != 1 || out != "" || !strings.Contains(err.Error(), "initech.log.1") {
		t.Fatalf("unreadable backup: output %q, err %v", out, err)
	}
}

func TestUtilLiveMinuteUsesStatusWithoutBackdating(t *testing.T) {
	skipWindows(t)
	utilProject(t, "", `time=2025-01-01T00:57:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
time=2025-01-01T00:58:00Z level=INFO msg="[activity] state changed" pane=eng2 from=running to=idle by=byte-recency
time=2025-01-01T00:59:30Z level=INFO msg="[activity] state changed" pane=eng1 from=running to=waiting by=waiting-input
`)
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	sock, requests := scriptedIPC(t, map[string]tui.IPCResponse{
		"list": {OK: true, Project: &tui.IPCProject{Root: root}, Data: `[
			{"name":"eng1","alive":true,"activity":"waiting"},
			{"name":"eng2","alive":false,"activity":"suspended"},
			{"name":"qa1","alive":false,"activity":"dead"},
			{"name":"eng1","host":"remote","alive":true,"activity":"running"}
		]`},
	})
	t.Setenv("INITECH_SOCKET", sock)
	got, err := utilCLI(t, "all", "--since", "1m")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []string{
		"Agent Now Running Waiting Idle Suspended Dead Unknown Covered",
		"eng1 waiting 50% 50% 0% 0% 0% 0% 1m0s",
		"eng2 suspended 0% 0% 0% 0% 0% 100% 0s",
		"qa1 stopped 0% 0% 0% 0% 0% 100% 0s",
	} {
		if !strings.Contains(got, row) {
			t.Errorf("missing %q in %s", row, got)
		}
	}
	if req := requests(); len(req) != 1 || req[0].Action != "list" {
		t.Errorf("want only the list snapshot, got %+v", req)
	}
}

func TestUtilUnrecordedSuspensionAndResume(t *testing.T) {
	utilProject(t, "", `time=2024-12-31T23:57:00Z level=INFO msg="[activity] state changed" pane=eng1 from=running to=idle by=byte-recency
time=2025-01-01T00:12:00Z level=INFO msg="[live-tick] skip dead/suspended" agent=eng1 alive=false suspended=true
time=2025-01-01T00:42:00Z level=INFO msg="[resource] resuming agent" agent=eng1 trigger=message
time=2025-01-01T00:48:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
time=2025-01-01T00:49:00Z level=INFO msg="[resource] agent resumed" agent=eng1 trigger=message
time=2025-01-01T01:00:00Z level=INFO msg="[perf] minute"
`)
	got, err := utilCLI(t, "eng1", "--since", "1h", "--until", utilEnd)
	if err != nil || !strings.Contains(got, "eng1 20% 0% 0% 50% 0% 30% 42m0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}

func TestUtilStoppedRigDoesNotExtendPastLastObservation(t *testing.T) {
	utilProject(t, "", `time=2024-12-31T23:59:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
time=2025-01-01T00:15:00Z level=INFO msg="[perf] minute"
`)
	t.Setenv("INITECH_SOCKET", "") // Discover the absent socket under the fixture root.
	got, err := utilCLI(t, "eng1", "--since", "1h")
	if err != nil || !strings.Contains(got, "eng1 unknown 25% 0% 0% 0% 0% 75% 15m0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}

func TestUtilFailedLiveQueryStillAllowsOfflineHistory(t *testing.T) {
	utilProject(t, "", `time=2025-01-01T00:00:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
`)
	out, err := utilCLI(t, "eng1", "--since", "1h")
	if exitCode(err) != 1 || out != "" || !strings.Contains(err.Error(), "query TUI") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("failed live query: output %q, err %v", out, err)
	}
	out, err = utilCLI(t, "eng1", "--since", "1h", "--until", utilEnd)
	if err != nil || !strings.Contains(out, "eng1 100% 0% 0% 0% 0% 0% 1h0m0s") {
		t.Fatalf("offline history: output %q, err %v", out, err)
	}
}

func TestUtilLaterResumeRevealsUncertainIdleTime(t *testing.T) {
	// A manual park writes no transition. The first evidence of it can
	// be in the next file, after the end of the period being measured.
	utilProject(t, `time=2025-01-01T00:00:00Z level=INFO msg="[activity] state changed" pane=eng1 from=waiting to=running
time=2025-01-01T00:00:00Z level=INFO msg="[activity] state changed" pane=eng2 from=running to=idle
time=2025-01-01T00:00:00Z level=INFO msg="[activity] state changed" pane=qa1 from=running to=idle
time=2025-01-01T00:15:00Z level=INFO msg="[activity] state changed" pane=eng1 from=running to=idle
time=2025-01-01T01:01:00Z level=INFO msg="[perf] minute"
`, `time=2025-01-01T01:02:00Z level=INFO msg="[activity] state changed" pane=eng2 from=idle to=running
time=2025-01-01T01:03:00Z level=INFO msg="[activity] state changed" pane=eng2 from=running to=idle
time=2025-01-01T01:04:00Z level=INFO msg="[resource] resuming agent" agent=eng1 trigger=message
time=2025-01-01T01:05:00Z level=INFO msg="[resource] resuming agent" agent=eng2 trigger=message
time=2025-01-01T01:06:00Z level=INFO msg="[live-tick] skip dead/suspended" agent=qa1 alive=false suspended=true
`)
	got, err := utilCLI(t, "all", "--since", "1h", "--until", utilEnd)
	if err != nil || !strings.Contains(got, "eng1 25% 0% 0% 0% 0% 75% 15m0s") ||
		!strings.Contains(got, "eng2 0% 0% 100% 0% 0% 0% 1h0m0s") ||
		!strings.Contains(got, "qa1 0% 0% 0% 0% 0% 100% 0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}

func TestUtilPriorStateLastsThroughQuietPeriod(t *testing.T) {
	utilProject(t, `time=2024-12-31T20:00:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=waiting by=waiting-input
`, "")
	got, err := utilCLI(t, "eng1", "--since", "1h", "--until", utilEnd)
	if err != nil || !strings.Contains(got, "eng1 0% 100% 0% 0% 0% 0% 1h0m0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}

func TestUtilClockTimesAndUnknownHistory(t *testing.T) {
	utilProject(t, "", "")
	utilNow = func() time.Time { return time.Date(2025, 1, 1, 14, 0, 0, 0, time.FixedZone("local", 3600)) }
	got, err := utilCLI(t, "eng1", "--since", "09:00", "--until", "10:30")
	if err != nil || !strings.Contains(got, "Period 2025-01-01T09:00:00+01:00 to 2025-01-01T10:30:00+01:00 (1h30m0s)") ||
		!strings.Contains(got, "eng1 0% 0% 0% 0% 0% 100% 0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}

func TestUtilUnknownTransitionAndShutdown(t *testing.T) {
	utilProject(t, "", `time=2025-01-01T00:00:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
time=2025-01-01T00:06:00Z level=INFO msg="[activity] state changed" pane=eng1 from=running to=future
time=2025-01-01T00:12:00Z level=INFO msg="[activity] state changed" pane=eng1 from=future to=idle by=byte-recency
time=2025-01-01T00:24:00Z level=ERROR msg="[tui] killed by signal" signal=terminated
`)
	got, err := utilCLI(t, "eng1", "--since", "1h", "--until", utilEnd)
	if err != nil || !strings.Contains(got, "eng1 10% 0% 20% 0% 0% 70% 18m0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}

func TestUtilRefusesAnotherProjectsLiveState(t *testing.T) {
	skipWindows(t)
	utilProject(t, "", "")
	sock, _ := scriptedIPC(t, map[string]tui.IPCResponse{
		"list": {OK: true, Project: &tui.IPCProject{Root: t.TempDir()}, Data: "[]"},
	})
	t.Setenv("INITECH_SOCKET", sock)
	if out, err := utilCLI(t, "eng1", "--since", "1m"); exitCode(err) != 1 || out != "" || !strings.Contains(err.Error(), "INITECH_SOCKET") {
		t.Fatalf("mixed projects: report %q, err %v", out, err)
	}
}

func TestUtilLiveSamplesAfterRotation(t *testing.T) {
	// A rotated file can start with a snapshot, with no earlier transition.
	utilProject(t, "", `time=2025-01-01T00:06:00Z level=INFO msg="[live-tick] score" agent=eng1 total=1 bead="" activity=background
time=2025-01-01T00:18:00Z level=INFO msg="[live-tick] skip dead/suspended" agent=eng1 alive=false suspended=false
time=2025-01-01T00:36:00Z level=INFO msg="[pane] restarted" name=eng1 carried=0
time=2025-01-01T00:42:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
time=2025-01-01T00:54:00Z level=INFO msg="[daemon] shutdown" signal=terminated
`)
	got, err := utilCLI(t, "eng1", "--since", "1h", "--until", utilEnd)
	if err != nil || !strings.Contains(got, "eng1 20% 0% 20% 0% 30% 30% 42m0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}

func TestUtilCrashWarningPrecedesRestart(t *testing.T) {
	// Both the logger and the crash warning belong to the next launch.
	utilProject(t, "", `time=2025-01-01T00:00:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
time=2025-01-01T00:15:00Z level=INFO msg="[perf] minute"
time=2025-01-01T00:44:58Z level=INFO msg="[logger] log hold off"
time=2025-01-01T00:44:59Z level=WARN msg="[pid] previous instance exited without clean shutdown" pid=51
time=2025-01-01T00:45:00Z level=INFO msg="[tui] starting" pid=52 agents=3
time=2025-01-01T00:48:00Z level=INFO msg="[activity] state changed" pane=eng1 from=running to=idle by=byte-recency
time=2025-01-01T00:54:00Z level=ERROR msg="[tui] panic" value=oops
`)
	got, err := utilCLI(t, "eng1", "--since", "1h", "--until", utilEnd)
	if err != nil || !strings.Contains(got, "eng1 25% 0% 10% 0% 0% 65% 21m0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}

func TestUtilViewerDoesNotInterruptLocalSession(t *testing.T) {
	utilProject(t, "", `time=2024-12-31T23:50:00Z level=INFO msg="[tui] starting" pid=51 agents=3
time=2024-12-31T23:59:00Z level=INFO msg="[activity] state changed" pane=eng1 from=idle to=running by=byte-recency
time=2025-01-01T00:14:59Z level=INFO msg="[logger] log hold off"
time=2025-01-01T00:15:00Z level=INFO msg="[tui] starting" pid=52 agents=0
time=2025-01-01T00:30:00Z level=INFO msg="[tui] exiting" pid=52
time=2025-01-01T00:45:00Z level=INFO msg="[tui] exiting" pid=51
`)
	got, err := utilCLI(t, "eng1", "--since", "1h", "--until", utilEnd)
	if err != nil || !strings.Contains(got, "eng1 75% 0% 0% 0% 0% 25% 45m0s") {
		t.Fatalf("report %q, err %v", got, err)
	}
}
