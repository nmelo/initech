//go:build darwin || linux

package machine

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
)

func TestFleet_DeadWriterAddsNothing(t *testing.T) {
	checkFleetWriter(t, os.Getpid(), 5)

	// The same executable has exited, but has not been reaped yet.
	// SIGCHLD lets us sample this state before Wait releases the pid.
	exited := make(chan os.Signal, 1)
	signal.Notify(exited, syscall.SIGCHLD)
	defer signal.Stop(exited)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	<-exited
	defer func() {
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	checkFleetWriter(t, cmd.Process.Pid, 0)
}
