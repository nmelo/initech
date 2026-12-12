package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ini-qiv AC3: the bounds stay as they are. The first boot's alarm is seven
// minutes and the tests' is eighteen; a hang is found and fixed, never waited
// out with a wider bound.
func TestSimTest_TheBoundsAreSevenAndEighteenMinutes(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(repoRootForWorkflows(t), "app", "scripts", "sim-test.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range regexp.MustCompile(`alarm (\d+);`).FindAllSubmatch(src, -1) {
		got = append(got, string(m[1]))
	}
	if strings.Join(got, ",") != "420,1080" {
		t.Errorf("sim-test.sh alarms %v, want the boot's 420 and the tests' 1080 seconds", got)
	}
}

type probePoll struct {
	written, now int64 // Unix seconds, as read by BSD stat and date
}

// probeRun feeds the real probe one log mtime and clock reading per poll.
// With a one-second threshold, even a subsecond gap can span two integer
// seconds. Keep the write and poll together until the test advances time.
func probeRun(t *testing.T, body string, polls ...probePoll) (out, said string) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("hang-probe.sh reads BSD stat: macOS only")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "x.log")
	if err := os.WriteFile(log, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	out = log + ".hang"

	// The stand-in stays alive until we close its input. Its argument must
	// never appear in the process tree.
	fake := exec.Command("cat", "-u")
	in, err := fake.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := fake.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = in.Close()
		if err := fake.Wait(); err != nil {
			t.Error(err)
		}
	}()

	// Source the script so the clock and sample stubs exist only in this
	// shell. Reaching the next poll means the last record is fully written.
	const drive = `
sleep() {
  read -r now stamp || exit 0
  TZ=UTC touch -t "$stamp" "$log" || exit 1
}
date() { command date -r "$now" "$@"; }
sample() { :; }
source "$0"
exit 1
`
	var ticks bytes.Buffer
	for _, p := range polls {
		fmt.Fprintln(&ticks, p.now, time.Unix(p.written, 0).UTC().Format("200601021504.05"))
	}
	script := filepath.Join(repoRootForWorkflows(t), "app", "scripts", "hang-probe.sh")
	probe := exec.Command("bash", "-c", drive, script, strconv.Itoa(fake.Process.Pid), log, "FAKE-UDID", out)
	probe.Env = append(os.Environ(), "HANG_QUIET=1", "HANG_SIMCTL=false", "HANG_DERIVED="+dir)
	probe.Stdin = &ticks
	output, err := probe.CombinedOutput()
	if err != nil {
		t.Fatalf("hang probe: %v\n%s", err, output)
	}
	return out, string(output)
}

// A suite log keeps moving for two polls, then misses a write. The probe
// records it at the one-second boundary. A later poll would report 61s if
// it overwrote the first record.
func TestHangProbe_ASuiteGoneQuietIsRecordedOnce(t *testing.T) {
	const suite = "Test Suite 'All tests' passed at 2026-11-04 18:23:38.943.\n\t Executed 23 tests, with 0 failures (0 unexpected) in 497.542 (497.580) seconds\n"
	out, said := probeRun(t, suite, probePoll{100, 100}, probePoll{101, 101}, probePoll{101, 102}, probePoll{101, 162})
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("reading hang record: %v; probe said %q", err, said)
	}
	got := string(b)
	for _, want := range []string{"hang probe at ", "the log silent 1s after", "## process tree under xcodebuild", "## in the device FAKE-UDID", "## newest result bundle"} {
		if !strings.Contains(got, want) {
			t.Errorf("record lacks %q:\n%s", want, got)
		}
	}
	var tree []string
	for _, l := range strings.Split(got, "\n") {
		if strings.HasSuffix(strings.TrimSpace(l), "cat") {
			tree = append(tree, l)
		}
	}
	if len(tree) != 1 {
		t.Errorf("the tree does not name the stand-in by command alone:\n%s", got)
	}
	if strings.Contains(got, "cat -u") {
		t.Errorf("the record carries a command line:\n%s", got)
	}
	if strings.Count(said, "xcodebuild silent ") != 1 || !strings.Contains(said, "xcodebuild silent 1s after") {
		t.Errorf("want one step log line at 1s, got %q", said)
	}
}

func TestHangProbe_ASlowTestOrAMovingLogRecordsNothing(t *testing.T) {
	check := func(name, body string, polls ...probePoll) {
		t.Helper()
		out, said := probeRun(t, body, polls...)
		if _, err := os.Stat(out); !os.IsNotExist(err) || said != "" {
			t.Errorf("%s: want no hang record or output, stat error %v, probe said %q", name, err, said)
		}
	}
	check("slow test", "    t =    12.32s Tap \"Enter\" Button\n    t =    12.35s     Check for interrupting elements\n",
		probePoll{100, 160})
	check("moving log", "Test Suite 'All tests' passed at 2026-11-04 18:23:38.943.\n",
		probePoll{100, 100}, probePoll{101, 101}, probePoll{102, 102})
}

// sim-test.sh changes into the app folder before the tests, so the probe is
// started by a path read before that cd; a path from $0 then names no file
// (run 41952270959: "app/scripts/hang-probe.sh: No such file or directory").
func TestSimTest_TheProbeIsStartedByAPathReadBeforeTheCd(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(repoRootForWorkflows(t), "app", "scripts", "sim-test.sh"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	here := strings.Index(s, `here=$(cd "$(dirname "$0")" && pwd)`)
	cd := strings.Index(s, `cd "$app" || exit 2`)
	start := strings.Index(s, `"$here/hang-probe.sh" "$xb"`)
	if here < 0 || cd < 0 || start < 0 || !(here < cd && cd < start) {
		t.Errorf("want here= (at %d) before the cd (at %d) before the probe's start by $here (at %d)", here, cd, start)
	}
	if strings.Contains(s, `"$(dirname "$0")/hang-probe.sh"`) {
		t.Error("the probe is started by a path from $0, which names no file after the cd")
	}
}

// ini-qiv: after the last test xcodebuild ran `simctl diagnose` on the device
// and waited for it (run 41958263102: ten minutes, most of the way to the
// tests' alarm). sim-test.sh turns that collection off on the xcodebuild test
// line itself; removing the flag brings the hang back.
func TestSimTest_XcodebuildCollectsNoDiagnosticsAfterTheTests(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(repoRootForWorkflows(t), "app", "scripts", "sim-test.sh"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	i := strings.Index(s, "xcodebuild test -project")
	if i < 0 {
		t.Fatal("sim-test.sh has no xcodebuild test line: this guard is reading nothing")
	}
	end := strings.Index(s[i:], "> \"$log\"")
	if end < 0 {
		t.Fatal("the xcodebuild test line has no redirect to the log: this guard cannot find its end")
	}
	if !strings.Contains(s[i:i+end], "-collect-test-diagnostics never") {
		t.Errorf("the xcodebuild test line does not pass -collect-test-diagnostics never:\n%s", s[i:i+end])
	}
}
