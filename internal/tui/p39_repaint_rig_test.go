package tui

// p39_repaint_rig_test.go measures how much WINDOW 1 repaints when nothing on
// screen is changing (ini-p39).
//
// The bead's evidence came from ini-aqy's dump: panes that print six lines once
// and then sleep, yet window 1's raw PTY output carried those lines ~60 times
// a second. tcell's differential update exists to make a static frame cost
// nothing; this rig is the number that says whether it does. Same shape as the
// aqy rig -- the real binary on a real PTY, sh children whose screen is static
// by construction -- with six panes and no viewer.
//
// Four numbers over at least five seconds after boot has settled: sentinel-row
// emissions (the bead's own metric, per pane per second), bytes per second,
// frames per second from the app log's periodic frame stamps, and the TUI
// process's CPU%. The assertion is the acceptance criterion: static content
// emits ~nothing. Skipped under -short (it builds the binary and boots a
// fleet); no environment gate, so CI's full-suite leg runs it as is.

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

const (
	p39Panes    = 6
	p39Sentinel = "LINE-1-P39-STATIC"
	p39Window   = 5 * time.Second
)

// p39Measurement is one window's worth of numbers.
type p39Measurement struct {
	window                time.Duration
	sentinelPerPanePerSec float64
	bytesPerSec           float64
	framesPerSec          float64
	cpuPercent            float64
	sentinelCount         int
}

func TestP39_StaticFleetRepaintsNothing(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary and boots a six-pane fleet; run without -short")
	}
	t.Parallel()
	root, err := os.MkdirTemp("", "p39")
	if err != nil {
		t.Fatalf("temp: %v", err)
	}
	defer os.RemoveAll(root)
	roles := []string{"super", "eng1", "eng2", "eng3", "qa1", "qa2"}
	for _, role := range roles {
		os.MkdirAll(filepath.Join(root, role), 0o755)
		os.WriteFile(filepath.Join(root, role, "CLAUDE.md"), []byte("# "+role+"\n"), 0o644)
	}
	cfg := "project: p39\nroot: " + root + "\nroles:\n"
	for _, role := range roles {
		cfg += "    - " + role + "\n"
	}
	cfg += "claude_command:\n    - sh\nclaude_args:\n    - \"-c\"\n" +
		"    - \"for i in 1 2 3 4 5 6; do echo LINE-$i-P39-STATIC; done; while read -r line; do :; done\"\n"
	os.WriteFile(filepath.Join(root, "initech.yaml"), []byte(cfg), 0o644)

	bin := filepath.Join(t.TempDir(), "initech-p39")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	// Stream the real render and activity log on the child's fd 3. A
	// static screen may emit no PTY bytes for the whole measurement.
	logR, logW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer logR.Close()
	defer logW.Close()
	dir := filepath.Join(root, ".initech")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/fd/3", filepath.Join(dir, logFileName)); err != nil {
		t.Fatal(err)
	}
	w1 := newCmd(bin, root)
	w1.ExtraFiles = []*os.File{logW}
	w1.Env = append(w1.Env, "INITECH_SOCKET="+filepath.Join(dir, "unused.sock"), "INITECH_AGENT=", "DO_NOT_TRACK=1")
	ptmx, err := pty.StartWithSize(w1, &pty.Winsize{Rows: 40, Cols: 120})
	logW.Close() // The scanner sees EOF if window 1 exits.
	if err != nil {
		t.Fatalf("start window 1: %v", err)
	}
	out := recordPipe(t, ptmx)
	defer func() {
		w1.Process.Kill()
		w1.Wait()
		ptmx.Close()
		<-out.done
	}()

	log := bufio.NewScanner(logR)
	p39AwaitStatic(t, log, out)
	m := p39Measure(t, w1.Process.Pid, log, out)
	t.Logf("ini-p39 static fleet (%d panes, %s window): sentinel row emitted %d times = %.1f per pane per second; "+
		"%.0f bytes/s; %.1f frames/s; TUI CPU %.1f%%",
		p39Panes, m.window, m.sentinelCount, m.sentinelPerPanePerSec, m.bytesPerSec, m.framesPerSec, m.cpuPercent)

	// The acceptance criterion: static content emits ~nothing. One straggler
	// frame per pane at the window's edge is tolerated; sixty a second is not.
	if m.sentinelCount > p39Panes {
		t.Errorf("window 1 re-emitted static content %d times in %s (%.1f per pane per second); "+
			"tcell's differential update is being defeated every frame", m.sentinelCount, m.window, m.sentinelPerPanePerSec)
	}
}

var (
	p39ActivityLine = regexp.MustCompile(`msg="\[activity\] state changed" pane=(\S+) from=\S+ to=(\S+)`)
	p39FrameLine    = regexp.MustCompile(`time=(\S+) level=INFO msg="\[render\] screen.Show done" frame=(\d+)`)
)

// p39AwaitStatic waits for each pane to go idle and the PTY to show all
// six blocks. The original boot bound is checked on log events.
func p39AwaitStatic(t *testing.T, log *bufio.Scanner, out *pipeRecord) {
	t.Helper()
	boot := time.Now()
	idle := make(map[string]bool)
	var painted strings.Builder
	for log.Scan() {
		if a := p39ActivityLine.FindStringSubmatch(log.Text()); a != nil {
			if a[2] == "idle" {
				idle[a[1]] = true
			} else {
				delete(idle, a[1])
			}
		}
		if time.Since(boot) > 30*time.Second {
			t.Fatalf("fleet did not settle: %d of %d panes idle", len(idle), p39Panes)
		}
		if len(idle) == p39Panes {
			painted.WriteString(out.take())
			if strings.Count(painted.String(), "LINE-6-P39-STATIC") >= p39Panes {
				return
			}
		}
	}
	t.Fatalf("render log ended before the fleet settled: %v", log.Err())
}

// End on a completed frame spanning at least the original five seconds.
// A stopped renderer cannot pass just by producing no bytes.
func p39Measure(t *testing.T, pid int, log *bufio.Scanner, out *pipeRecord) p39Measurement {
	t.Helper()
	startCPU := p39CPUSeconds(t, pid)
	start := time.Now()
	var m p39Measurement
	var prevAt time.Time
	var prevFrame int
	for log.Scan() {
		f := p39FrameLine.FindStringSubmatch(log.Text())
		if f == nil {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, f[1])
		if err != nil {
			t.Fatal(err)
		}
		frame, err := strconv.Atoi(f[2])
		if err != nil {
			t.Fatal(err)
		}
		m.window = at.Sub(start)
		if m.window >= p39Window {
			if prevFrame != 0 && at.After(prevAt) {
				m.framesPerSec = float64(frame-prevFrame) / at.Sub(prevAt).Seconds()
			}
			break
		}
		prevFrame, prevAt = frame, at
	}
	if m.window < p39Window {
		t.Fatalf("render log ended before a full static window: %v", log.Err())
	}
	endCPU := p39CPUSeconds(t, pid)
	tail := out.take()
	if path := os.Getenv("P39_DUMP"); path != "" {
		// The window's raw bytes, for reading which cells were re-emitted.
		if err := os.WriteFile(path, []byte(tail), 0o644); err != nil {
			t.Logf("dump: %v", err)
		}
	}

	m.sentinelCount = strings.Count(tail, p39Sentinel)
	secs := m.window.Seconds()
	m.sentinelPerPanePerSec = float64(m.sentinelCount) / p39Panes / secs
	m.bytesPerSec = float64(len(tail)) / secs
	m.cpuPercent = (endCPU - startCPU) / secs * 100
	return m
}

// p39CPUSeconds reads the process's cumulative CPU time from ps (portable
// across the darwin runners this suite runs on).
func p39CPUSeconds(t *testing.T, pid int) float64 {
	t.Helper()
	out, err := exec.Command("ps", "-o", "cputime=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		t.Fatalf("ps: %v", err)
	}
	// "MM:SS.ss" or "HH:MM:SS".
	parts := strings.Split(strings.TrimSpace(string(out)), ":")
	secs := 0.0
	for _, p := range parts {
		v, err := strconv.ParseFloat(p, 64)
		if err != nil {
			t.Fatalf("parse cputime %q: %v", out, err)
		}
		secs = secs*60 + v
	}
	return secs
}
