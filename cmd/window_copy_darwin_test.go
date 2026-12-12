package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/nmelo/initech/internal/appserve"
	"github.com/nmelo/initech/internal/tui"
)

// The child exercises the real commands up to the terminal boundary in its
// own session. Its pipe keeps it alive while the parent replaces the build.
func TestWindowCopy_SurvivesRemovalOfInstalledFile(t *testing.T) {
	if v := os.Getenv("TEST_WINDOW_RELEASE"); v != "" {
		Version = v
		ready := func(copyErr error) error {
			if copyErr != nil {
				return copyErr
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			if _, set := os.LookupEnv("_INITECH_WINDOW_LOCK_FD"); set {
				t.Fatal("window lock marker reached pane startup")
			}
			fmt.Printf("%d %s\n", os.Getpid(), exe)
			_, err = io.Copy(io.Discard, os.Stdin)
			return err
		}
		tuiRun = func(cfg tui.Config) error { return ready(cfg.WindowCopyErr) }
		runDaemon = func(cfg tui.DaemonConfig) error { return ready(cfg.WindowCopyErr) }
		dialWindowOne = func(string) error { return nil }
		rootCmd.SetArgs(strings.Fields(os.Getenv("TEST_WINDOW_ARGS")))
		Execute()
		return
	}

	home, err := filepath.EvalSymlinks(t.TempDir()) // /var is /private/var on macOS.
	if err != nil {
		t.Fatal(err)
	}
	writeWindowProject(t, home)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(home, "bin", "initech")
	if err := appserve.InstallCopy(appserve.SystemCodesign, exe, src); err != nil {
		t.Fatal(err)
	}
	first, crashFirst := startScratchWindow(t, home, src, "1.2.3", "")
	fi, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	second, crashSecond := startScratchWindow(t, home, src, "1.2.3", "--window 2")
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	still, err := os.Stat(first)
	if err != nil {
		t.Fatalf("running window lost its program when the installed file went away: %v", err)
	}
	root := filepath.Join(home, "Library", "Application Support", "initech", "versions")
	if first != second || !os.SameFile(fi, still) || filepath.Dir(filepath.Dir(first)) != root ||
		filepath.Base(first) != "initech" || !strings.HasPrefix(filepath.Base(filepath.Dir(first)), "1.2.3-") ||
		!appserve.SameBytes(first, exe) {
		t.Fatalf("windows did not keep one copy of the same program: %s, %s", first, second)
	}
	// A second independent user must hold the lock when the first goes away.
	crashFirst()
	newPath, _ := startScratchWindow(t, home, exe, "1.2.4", "serve")
	if newPath == exe || newPath == first || !strings.HasPrefix(filepath.Base(filepath.Dir(newPath)), "1.2.4-") {
		t.Fatalf("serve did not use the new version: %s", newPath)
	}
	if _, err := os.Stat(first); err != nil {
		t.Fatalf("pruned a live window after its peer crashed: %v", err)
	}
	crashSecond()
	startScratchWindow(t, home, exe, "1.2.4", "")
	if _, err := os.Stat(filepath.Dir(first)); !os.IsNotExist(err) {
		t.Fatalf("last crash did not release the old copy: %v", err)
	}
}

func startScratchWindow(t *testing.T, home, src, version, args string) (string, func()) {
	t.Helper()
	child := exec.Command(src, "-test.run=^TestWindowCopy_SurvivesRemovalOfInstalledFile$")
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	child.Dir = home
	child.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TEST_WINDOW_RELEASE=" + version, "TEST_WINDOW_ARGS=" + args,
		"INITECH_SOCKET=" + filepath.Join(home, "dead.sock"), "INITECH_AGENT=", "INITECH_MOCK_AGENT=/bin/echo"}
	child.Stderr = os.Stderr
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		if child.ProcessState == nil {
			if err := child.Wait(); err != nil {
				t.Error(err)
			}
		}
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	path, ok := strings.CutPrefix(strings.TrimSpace(line), fmt.Sprintf("%d ", child.Process.Pid))
	if !ok {
		t.Fatalf("did not continue in the same process: %q", line)
	}
	return path, func() {
		if err := child.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		if err := child.Wait(); err == nil || !child.ProcessState.Sys().(syscall.WaitStatus).Signaled() {
			t.Fatalf("expected an abrupt exit, got %v", err)
		}
	}
}
