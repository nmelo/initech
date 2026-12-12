package cmd

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

func TestRestartCodexDeadline(t *testing.T) {
	if d := ipcDeadlineFor("restart"); d != 45*time.Second {
		t.Fatalf("restart deadline %v", d)
	}
	if d := ipcDeadlineFor("start"); d != ipcCallTimeout {
		t.Errorf("stop then start deadline %v", d)
	}
}

func TestRestartCodexExit(t *testing.T) {
	const fresh = "seat is awake with a new session: its earlier conversation could not be continued (Codex exited while resuming)"
	const fallback = fresh + "; re-dispatch its bead"
	const slow = "seat is awake, but initech could not confirm its conversation came back; peek seat"
	delivered := tui.IPCResponse{OK: true, Delivery: tui.DeliveryDelivered}
	for _, tc := range []struct {
		name, failure, bead string
		send                tui.IPCResponse
		code, sends         int
		line                string
	}{
		{"continued", "", "work", delivered, 0, 1, ""},
		{"fresh", fallback, "", delivered, 1, 0, fallback},
		{"unconfirmed", slow, "", delivered, 2, 0, slow},
		{"send on fresh", fallback, "work", delivered, 1, 1, fresh + "; bead delivered to seat"},
		{"held", fallback, "work", tui.IPCResponse{OK: true, Delivery: tui.DeliveryHeld, Data: "held: at dialog (receipt 4)"}, 1, 1, fresh + "; bead held: at dialog (receipt 4)"},
		{"send unconfirmed", fallback, "work", tui.IPCResponse{OK: true, Delivery: tui.DeliveryUnconfirmed, Data: "unreadable"}, 2, 1, fresh + "; could not confirm delivery to seat: unreadable; peek the pane"},
		{"refused", fallback, "work", tui.IPCResponse{Error: "full"}, 1, 1, fresh + "; could not dispatch the bead to seat: full"},
		{"do not send on unconfirmed", slow, "work", delivered, 2, 0, slow + "; bead not sent, use initech send seat 'Resume work.'"},
		{"hard error", "restart failed", "work", delivered, 1, 0, "restart failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("INITECH_AGENT", "")
			oldDelay, oldBead := resumeDispatchDelay, restartBead
			resumeDispatchDelay, restartBead = 0, ""
			defer func() { resumeDispatchDelay, restartBead = oldDelay, oldBead }()
			f := startWatchFake(t, func(req tui.IPCRequest) tui.IPCResponse {
				switch req.Action {
				case "restart":
					return tui.IPCResponse{OK: tc.failure == "", Error: tc.failure, RestartFresh: tc.failure == fallback}
				case "send":
					return tc.send
				}
				return tui.IPCResponse{}
			})
			args := []string{"restart", "seat"}
			if tc.bead != "" {
				args = append(args, "--bead", tc.bead)
			}
			rootCmd.SetArgs(args)
			defer rootCmd.SetArgs(nil)
			previous, prevOut := rootCmd.ErrOrStderr(), rootCmd.OutOrStdout()
			rootCmd.SetErr(nil)
			rootCmd.SetOut(new(bytes.Buffer))
			defer rootCmd.SetErr(previous)
			defer rootCmd.SetOut(prevOut)
			code := 0
			defer stubExitRoot(t, func(n int) { code = n })()
			restore, stderr := captureStderr(t)
			Execute()
			restore()
			sends := 0
			for _, req := range f.requests() {
				if req.Action == "send" {
					sends++
					if req.Target != "seat" || req.Text != "[from initech] Restarted. Resume work." || !req.Enter {
						t.Errorf("wrong dispatch: %+v", req)
					}
				}
			}
			want := tc.line
			if want != "" {
				want += "\n"
			}
			if code != tc.code || stderr.String() != want || sends != tc.sends {
				t.Errorf("exit %d, stderr %q, %d sends", code, stderr.String(), sends)
			}
		})
	}
}

func TestRestartCodexCleared(t *testing.T) {
	const line = "seat starts with a new session: it was cleared"
	t.Setenv("INITECH_AGENT", "")
	startWatchFake(t, func(req tui.IPCRequest) tui.IPCResponse {
		if req.Action == "restart" {
			return tui.IPCResponse{OK: true, Data: line}
		}
		return tui.IPCResponse{}
	})
	bead := restartBead
	restartBead = ""
	defer func() { restartBead = bead }()
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := runRestart(cmd, []string{"seat"}); err != nil || out.String() != line+"\n" {
		t.Fatalf("cleared restart: %q, %v", out.String(), err)
	}
}

func TestDispatchContinuing(t *testing.T) {
	for _, tc := range []struct {
		kind, args string
		continuing bool
	}{
		{"codex", "", true},
		{"claude-code", "claude_args: [--continue]\n", true},
		{"claude-code", "claude_args: [--model, haiku]\n", false},
	} {
		t.Run(tc.kind+tc.args, func(t *testing.T) {
			warnRig(t, "dispatch_context_warn_percent: 80\n"+tc.args)
			p := warnPane("eng1", pct(85))
			p["agent_type"] = tc.kind
			startWarnTUI(t, p)
			_, line, err := assignAs(t, "", "eng1", "ini-abc")
			if err != nil || !strings.Contains(line, "clear it (initech clear eng1)") || strings.Contains(line, "restart") == tc.continuing {
				t.Fatalf("advice %q err %v", line, err)
			}
		})
	}
}
