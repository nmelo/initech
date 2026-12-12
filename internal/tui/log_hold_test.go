package tui

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

// Never consult the operator's marker, including in the ordinary rotation tests.
func logHoldHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return filepath.Join(home, ".config", "initech", "log-hold")
}

func setTestLogHold(t *testing.T) string {
	t.Helper()
	path := logHoldHome(t)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("Operator, 9 May, preserve logs\nprivate detail"), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Seed both generations with distinguishable contents. The active log is
// sparse so the test crosses the real rotation boundary without a large write.
func seedLogGenerations(t *testing.T, root, name string, size int64) string {
	t.Helper()
	dir := filepath.Join(root, ".initech")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path+".1", []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	return path
}

func checkLogGenerations(t *testing.T, path string, size int64, entries ...string) {
	t.Helper()
	if b, err := os.ReadFile(path + ".1"); err != nil || string(b) != "first" {
		t.Errorf("%s.1 replaced or lost (%d bytes, %v)", path, len(b), err)
	}
	b, err := os.ReadFile(path)
	if err != nil || int64(len(b)) < size || string(b[:6]) != "second" {
		t.Fatalf("%s lost active log (%d bytes, %v)", path, len(b), err)
	}
	for _, entry := range entries {
		if !strings.Contains(string(b[size:]), entry) {
			t.Errorf("%s missing appended %q", path, entry)
		}
	}
}

func TestLogHold_RestartsKeepBothGenerationsAcrossRigs(t *testing.T) {
	marker := setTestLogHold(t)
	roots := []string{t.TempDir(), t.TempDir()}
	for _, root := range roots {
		path := seedLogGenerations(t, root, logFileName, logMaxBytes)
		for _, entry := range []string{"third", "fourth"} {
			closeLog := InitLogger(root, slog.LevelInfo)
			LogInfo("test", entry)
			closeLog()
		}
		checkLogGenerations(t, path, logMaxBytes, "third", "fourth")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	root := roots[0]
	path := filepath.Join(root, ".initech", logFileName)
	closeLog := InitLogger(root, slog.LevelInfo)
	LogInfo("test", "after lift")
	closeLog()
	if !fileHas(t, path+".1", "fourth") || !fileHas(t, path, "after lift") {
		t.Fatal("rotation did not resume after lift")
	}
}

func TestLogHold_CrashWritesKeepBothGenerations(t *testing.T) {
	root := t.TempDir()
	path := seedLogGenerations(t, root, "crash.log", crashLogCap+1)
	// A hold placed on a running rig must cover its next dump.
	marker := setTestLogHold(t)
	appendCrashLog(root, "third\n")
	appendCrashLog(root, "fourth\n")
	checkLogGenerations(t, path, crashLogCap+1, "third", "fourth")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	appendCrashLog(root, "after lift\n")
	if !fileHas(t, path+".1", "fourth") || !fileHas(t, path, "after lift") {
		t.Fatal("crash rotation did not resume after lift")
	}
}

func TestLogHold_UncertainMarkerPreservesBothLogs(t *testing.T) {
	marker := logHoldHome(t)
	// A non-directory parent makes lookup fail even for a privileged test.
	if err := os.WriteFile(filepath.Dir(filepath.Dir(marker)), nil, 0600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	log := seedLogGenerations(t, root, logFileName, logMaxBytes)
	crash := seedLogGenerations(t, root, "crash.log", crashLogCap+1)
	closeLog := InitLogger(root, slog.LevelInfo)
	LogInfo("test", "third")
	closeLog()
	appendCrashLog(root, "third")
	checkLogGenerations(t, log, logMaxBytes, "third")
	checkLogGenerations(t, crash, crashLogCap+1, "third")
	if got := LogHoldStatus(root); !strings.Contains(got, "Log hold ON") || !strings.Contains(got, "marker unreadable") {
		t.Errorf("uncertain status: %q", got)
	}
}

func TestLogHold_EmptyMarkerStillProtectsLogs(t *testing.T) {
	marker := setTestLogHold(t)
	if err := os.Truncate(marker, 0); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	path := seedLogGenerations(t, root, logFileName, logMaxBytes)
	rotateIfNeeded(path)
	checkLogGenerations(t, path, logMaxBytes)
	if got := LogHoldStatus(root); !strings.Contains(got, "Log hold ON") || !strings.Contains(got, "empty marker") {
		t.Errorf("empty marker: %q", got)
	}
}

func TestLogHold_StartupRecordsSetAndLift(t *testing.T) {
	marker := setTestLogHold(t)
	root := t.TempDir()
	closeLog := InitLogger(root, slog.LevelInfo)
	closeLog()
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	closeLog = InitLogger(root, slog.LevelInfo)
	closeLog()
	b, err := os.ReadFile(filepath.Join(root, ".initech", logFileName))
	if err != nil || bytes.Count(b, []byte("log hold on")) != 1 || bytes.Count(b, []byte("log hold off")) != 1 || bytes.Contains(b, []byte("private detail")) {
		t.Fatalf("expected one audit line per start, got %q (%v)", b, err)
	}
}

func TestLogHold_StatusCountsBothGenerationsAndWarnsOnLowSpace(t *testing.T) {
	root := t.TempDir()
	logHoldHome(t)
	if got := LogHoldStatus(root); got != "" {
		t.Fatalf("no hold: %q", got)
	}
	marker := setTestLogHold(t)
	seedLogGenerations(t, root, logFileName, 101)
	seedLogGenerations(t, root, "crash.log", 202)
	got := LogHoldStatus(root)
	if !strings.Contains(got, "Log hold ON") || !strings.Contains(got, "Operator, 9 May, preserve logs") || strings.Contains(got, "private detail") || !strings.Contains(got, "313 bytes kept") || !strings.Contains(got, "bytes free") {
		t.Fatalf("status: %q", got)
	}
	for _, tc := range []struct {
		free uint64
		low  bool
	}{{0, true}, {1<<30 - 1, true}, {1 << 30, false}} {
		if got := logSpaceSummary(tc.free, nil); strings.Contains(got, "LOW DISK SPACE") != tc.low {
			t.Errorf("%d bytes free: %q", tc.free, got)
		}
	}
	if !strings.Contains(logSpaceSummary(0, os.ErrPermission), "unknown") {
		t.Error("a failed free-space read must be explicit")
	}
	if err := os.WriteFile(marker, []byte("reason\x1b[1m\nnot for status"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := LogHoldStatus(""); !strings.Contains(got, "unknown") || !strings.Contains(got, "reason") || strings.ContainsAny(got, "\x1b\n") {
		t.Fatalf("unknown root and unsafe first line: %q", got)
	}
}

func TestLogHold_FailedOpenOrWriteWarnsOnce(t *testing.T) {
	for _, mode := range []string{"open", "write"} {
		t.Run(mode, func(t *testing.T) {
			setTestLogHold(t)
			root := t.TempDir()
			path := filepath.Join(root, ".initech", logFileName)
			if mode == "open" {
				if err := os.MkdirAll(path, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path+".1", []byte("preserve"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var stderr bytes.Buffer
			synctest.Test(t, func(t *testing.T) {
				lines := recordInitechLines(t)
				ui, screen := simTUI(t, 120, 24, testPane("super"))
				alerts := newLogAlerts(&stderr)
				defer initLogger(root, slog.LevelInfo, alerts)()
				if mode == "write" {
					if err := appLogger.file.Close(); err != nil {
						t.Fatal(err)
					}
				}
				LogInfo("test", "first failed write")
				LogInfo("test", "second failed write")
				select {
				case warning := <-alerts.messages:
					ui.showLogFailure(warning)
				default:
					t.Fatal("no warning reached the window")
				}
				ui.renderStatusBar()
				screen.Show()
				if !strings.Contains(simScreenText(screen), "NOT being logged") {
					t.Fatal("warning missing from rendered window")
				}
				synctest.Wait()
				got := lines.all()
				if len(alerts.messages) != 0 || strings.Count(stderr.String(), "NOT being logged") != 1 || !strings.Contains(ui.logWarning, "Log hold ON") || !strings.Contains(ui.logWarning, "NOT being logged") || len(got) != 1 || got[0] != "super|initech|[from initech] "+ui.logWarning {
					t.Fatalf("window %q, stderr %q, super %q", ui.logWarning, stderr.String(), got)
				}
			})
			if mode == "open" && !fileHas(t, path+".1", "preserve") {
				t.Fatal("open failure lost previous log")
			}
		})
	}
}

func TestLogHold_CrashFailureAndDaemonNotice(t *testing.T) {
	setTestLogHold(t)
	root := t.TempDir()
	var console, stderr bytes.Buffer
	synctest.Test(t, func(t *testing.T) {
		lines := recordInitechLines(t)
		d := &Daemon{console: &console, panes: []*Pane{testPane("super")}}
		alerts := newLogAlerts(&stderr)
		defer initLogger(root, slog.LevelInfo, alerts)()
		if err := os.Mkdir(filepath.Join(root, ".initech", "crash.log"), 0700); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if appendCrashLog(root, "dump") != "" {
				t.Fatal("failed crash report claimed success")
			}
		}
		select {
		case line := <-alerts.messages:
			d.showLogFailure(line)
		default:
			t.Fatal("no crash write warning")
		}
		synctest.Wait()
		got := lines.all()
		if len(alerts.messages) != 0 || strings.Count(stderr.String(), "NOT written to crash.log") != 1 || console.String() != stderr.String() || len(got) != 1 || got[0] != "super|initech|[from initech] "+strings.TrimSpace(console.String()) {
			t.Fatalf("stderr %q, console %q, super %q", stderr.String(), console.String(), got)
		}
	})
}
