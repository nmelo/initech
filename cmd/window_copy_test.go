package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/nmelo/initech/internal/tui"
)

func TestWindowCopy_DevAndEmptyVersionStayInPlace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	versions := []string{"", "dev", "1.2.3-rc1", "../../outside"}
	if runtime.GOOS != "darwin" {
		versions = append(versions, "1.2.3")
	}
	for _, v := range versions {
		if err := startWindowCopy(v); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "Library")); !os.IsNotExist(err) {
		t.Fatal("an exempt build entered the copies folder")
	}
}

func TestWindowCopy_FailureStillStartsEachWindow(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("INITECH_SOCKET", filepath.Join(dir, "dead.sock"))
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_MOCK_AGENT", "/bin/echo")
	writeWindowProject(t, dir)
	origStart, origTUI, origDaemon, origDial, origNum := startWindowCopy, tuiRun, runDaemon, dialWindowOne, windowNum
	t.Cleanup(func() {
		startWindowCopy, tuiRun, runDaemon, dialWindowOne, windowNum = origStart, origTUI, origDaemon, origDial, origNum
	})
	dialWindowOne = func(string) error { return nil }
	for _, cause := range []error{syscall.ENOSPC, os.ErrPermission, fmt.Errorf("bad signature"), syscall.ENOEXEC} {
		startWindowCopy = func(string) error { return cause }
		var calls []string
		tuiRun = func(c tui.Config) error {
			if c.WindowCopyErr != cause {
				t.Fatal("lost the reason for the window warning")
			}
			calls = append(calls, fmt.Sprint(windowNum))
			return nil
		}
		runDaemon = func(c tui.DaemonConfig) error {
			if c.WindowCopyErr != cause {
				t.Fatal("lost the reason for the daemon warning")
			}
			calls = append(calls, "serve")
			return nil
		}
		for _, n := range []int{0, 2} {
			windowNum = n
			if err := runTUI(rootCmd, nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := runServe(serveCmd, nil); err != nil {
			t.Fatal(err)
		}
		if strings.Join(calls, " ") != "0 2 serve" {
			t.Fatalf("after %v started %v", cause, calls)
		}
	}
}

func writeWindowProject(t *testing.T, dir string) {
	t.Helper()
	mustWriteFile(t, filepath.Join(dir, "worker", "CLAUDE.md"), "# worker")
	const fixture = `project: sample
root: .
roles: [worker]
telemetry: false
window_listen: ':7000'
mode: headless
listen: ':7001'
peer_name: server
token: fixture
`
	if err := os.WriteFile(filepath.Join(dir, "initech.yaml"), []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
}
