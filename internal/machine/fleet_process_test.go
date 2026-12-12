package machine

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Check the real process probe on a fresh file so the age cutoff cannot
// explain a zero. Reading a rejected file must leave it intact.
func checkFleetWriter(t *testing.T, pid, want int) {
	t.Helper()
	dir := t.TempDir()
	now := time.Unix(1000, 0)
	if err := WriteFleet(dir, FleetFile{Rig: "sample", PID: pid, Time: now, Awake: 5}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FleetDir, "sample.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := SumOthers(dir, "", now, PIDAlive); got != want {
		t.Errorf("pid %d added %d awake, want %d", pid, got, want)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("counting changed the fleet file: %v", err)
	}
}

func TestFleet_LiveAndExitedWriters(t *testing.T) {
	checkFleetWriter(t, os.Getpid(), 5)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	checkFleetWriter(t, cmd.ProcessState.Pid(), 0)
}

func TestFleet_EmptyFolderAndInvalidPIDsAddNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, FleetDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := SumOthers(dir, "", time.Unix(1000, 0), PIDAlive); got != 0 {
		t.Fatalf("empty fleet added %d awake", got)
	}
	if PIDAlive(0) || PIDAlive(-1) {
		t.Error("invalid PID identified a writer")
	}
	// On 64-bit systems, narrowing this pid would select this process.
	if pid := int(int64(os.Getpid()) + 1<<32); pid != os.Getpid() && PIDAlive(pid) {
		t.Error("an out-of-range PID wrapped to a live writer")
	}
}

func TestFleet_ReusedPIDAddsNothing(t *testing.T) {
	// A real unrelated process owns the pid. Keep it alive on its input
	// pipe for the entire read without relying on a sleep or pid churn.
	cmd := exec.Command("/bin/cat")
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd.exe", "/D", "/Q")
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	checkFleetWriter(t, cmd.Process.Pid, 0)
	if _, err := in.Write([]byte("\n")); err != nil {
		t.Fatal(err)
	}
}
