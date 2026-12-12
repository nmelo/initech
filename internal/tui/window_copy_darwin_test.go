package tui

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/appserve"
	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/machine"
)

// Check the real macOS process name, listener owner and fleet PID while
// the copy is alive. Only the edge from a caller to its parent is supplied.
func TestWindowCopy_AncestryHolderAndFleetRecognizeTheProcess(t *testing.T) {
	if os.Getenv("TEST_COPY_LISTENER") == "1" {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		fmt.Println(listener.Addr())
		io.Copy(io.Discard, os.Stdin)
		return
	}
	home := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "Library", "Application Support", "initech", "versions", "1.0.0-abcd1234abcd", "initech")
	if err := appserve.InstallCopy(appserve.SystemCodesign, exe, path); err != nil {
		t.Fatal(err)
	}
	child := exec.Command(path, "-test.run=^TestWindowCopy_AncestryHolderAndFleetRecognizeTheProcess$")
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	child.Env = []string{"HOME=" + home, "TEST_COPY_LISTENER=1", "INITECH_AGENT=", "INITECH_SOCKET=" + home + "/dead.sock"}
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
	defer func() {
		in.Close()
		if err := child.Wait(); err != nil {
			t.Error(err)
		}
	}()
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() {
		t.Fatal("no listener address")
	}
	pid := child.Process.Pid
	_, end := walkAncestry(os.Getpid(), nil, func(int) (int, error) { return pid, nil }, procIsInitech)
	if end != walkOtherInitech {
		t.Fatalf("walk ended at %v, want another initech", end)
	}
	now := time.Now()
	h := inspectListenerHolder(&iexec.DefaultRunner{}, scanner.Text(), now)
	if h == nil || h.PID != pid || !h.isInitech() {
		t.Fatalf("listener holder = %+v, want initech PID %d", h, pid)
	}
	if err := machine.WriteFleet(home, machine.FleetFile{Rig: "sample", PID: pid, Time: now, Awake: 3}); err != nil {
		t.Fatal(err)
	}
	if got := machine.SumOthers(home, "", now, machine.PIDAlive); got != 3 {
		t.Fatalf("fleet counted %d agents, want 3", got)
	}
}
