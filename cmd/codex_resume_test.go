package cmd

import (
	"testing"
	"time"

	"github.com/nmelo/initech/internal/tui"
)

func TestResumeCodexDeadline(t *testing.T) {
	if got := ipcDeadlineFor("resume"); got != 45*time.Second {
		t.Errorf("resume deadline = %v", got)
	}
	if got := ipcDeadlineFor("peek"); got != ipcCallTimeout {
		t.Errorf("peek deadline = %v", got)
	}
}

func TestResumeCodexExit(t *testing.T) {
	skipWindows(t) // startFakeIPC uses a Unix socket.
	const line = "seat is awake with a new session: its earlier conversation could not be continued (Codex conversation lookup failed); re-dispatch its bead"
	for _, tc := range []struct {
		name string
		resp tui.IPCResponse
		code int
		want string
	}{
		{"ordinary", tui.IPCResponse{OK: true, Data: "resumed seat; no queued messages"}, 0, "resumed seat; no queued messages"},
		{"fallback", tui.IPCResponse{Error: line}, 1, line},
		{"unconfirmed", tui.IPCResponse{Error: "seat is awake, but initech could not confirm its conversation came back; peek seat"}, 2, "seat is awake, but initech could not confirm its conversation came back; peek seat"},
		{"running", tui.IPCResponse{Error: "seat is not suspended (running)"}, 2, "seat is not suspended (running)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("INITECH_AGENT", "")
			t.Setenv("INITECH_SOCKET", startFakeIPC(t, tc.resp))
			code := 0
			defer stubExitRoot(t, func(n int) { code = n })()
			previous := rootCmd.ErrOrStderr()
			restore, stderr := captureStderr(t)
			rootCmd.SetErr(nil)
			defer rootCmd.SetErr(previous)
			rootCmd.SetArgs([]string{"resume", "seat"})
			defer rootCmd.SetArgs(nil)
			Execute()
			restore()
			if code != tc.code || stderr.String() != tc.want+"\n" {
				t.Errorf("exit %d stderr %q", code, stderr.String())
			}
		})
	}
}
