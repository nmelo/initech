package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

func TestCommandForCLI(t *testing.T) {
	for _, tc := range []struct {
		command *cobra.Command
		args    string
	}{
		{watchSetCmd, "watch set --why review --until 1h"},
		{watchCancelCmd, "watch cancel w1"},
		{cronAddCmd, "cron add --to qa1 --message review --every 5m"},
		{cronRemoveCmd, "cron remove s1"},
		{stripCmd, "strip review"},
	} {
		t.Run(tc.command.CommandPath(), func(t *testing.T) {
			prepareWatch(t)
			t.Setenv("INITECH_AGENT", "other")
			t.Setenv(tui.PaneKeyEnv, "")
			f := startWatchFake(t, setOK("ok"))
			rootCmd.SetArgs(append(strings.Fields(tc.args), "--for", "eng1"))
			rootCmd.SetOut(&bytes.Buffer{})
			rootCmd.SetErr(&bytes.Buffer{})
			t.Cleanup(func() {
				if flag := tc.command.Flags().Lookup("for"); flag != nil {
					flag.Value.Set("")
					flag.Changed = false
				}
				cronTo, cronAt, cronEvery, cronMessage, cronCommand = "", "", "", "", ""
			})
			if err := rootCmd.Execute(); err != nil {
				t.Fatal(err)
			}
			sent := f.requests()
			if len(sent) != 1 {
				t.Fatalf("%d requests", len(sent))
			}
			data, _ := json.Marshal(sent[0])
			var wire struct{ From, For string }
			if err := json.Unmarshal(data, &wire); err != nil || wire.For != "eng1" || wire.From != "other" {
				t.Fatalf("wire owner and caller: %+v, %v", wire, err)
			}
		})
	}
}

func TestCommandOutsideExit(t *testing.T) {
	const need = "say which agent this is for: --for <agent>"
	for _, args := range []string{"watch set --why review --until 1h", "watch cancel w1", "cron add --to qa1 --message review --every 5m", "strip review"} {
		t.Run(args, func(t *testing.T) {
			prepareWatch(t)
			t.Setenv("INITECH_AGENT", "")
			t.Setenv(tui.PaneKeyEnv, "")
			f := startWatchFake(t, func(tui.IPCRequest) tui.IPCResponse { return tui.IPCResponse{Error: need} })
			rootCmd.SetArgs(strings.Fields(args))
			var out bytes.Buffer
			var code int
			t.Cleanup(stubExitRoot(t, func(n int) { code = n }))
			restore, stderr := captureStderr(t)
			rootCmd.SetOut(&out)
			rootCmd.SetErr(os.Stderr)
			Execute()
			restore()
			if code != 1 || out.Len() != 0 || stderr.String() != need+"\n" || len(f.requests()) != 1 {
				t.Fatalf("exit %d stdout %q stderr %q", code, out.String(), stderr.String())
			}
		})
	}
}

func TestCommandOlderWindow(t *testing.T) {
	for _, tc := range []struct{ args, refusal, host string }{
		{"watch cancel w1 --for eng1", `unknown action "watch_cancel_for"`, "window 1"},
		{"watch set --why review --until 1h", "run initech watch from inside your agent's pane", "window 1"},
		{"watch list", "outside any agent's pane there are no own watches: use initech watch list --all", "window 1"},
		{"cron remove s1", "removing a job needs to know which agent asks: this command acts for the agent whose pane runs it", "window 1"},
		{"strip review", "a Codex pane cannot set a strip yet", "hosts the strip"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			prepareWatch(t)
			t.Setenv("INITECH_AGENT", "")
			t.Setenv(tui.PaneKeyEnv, "")
			f := startWatchFake(t, func(tui.IPCRequest) tui.IPCResponse { return tui.IPCResponse{Error: tc.refusal} })
			rootCmd.SetArgs(strings.Fields(tc.args))
			rootCmd.SetErr(&bytes.Buffer{})
			rootCmd.SetOut(&bytes.Buffer{})
			err := rootCmd.Execute()
			if err == nil || !strings.Contains(err.Error(), "restart") || !strings.Contains(err.Error(), tc.host) || len(f.requests()) != 1 {
				t.Fatalf("error %v, requests %d", err, len(f.requests()))
			}
		})
	}
}

func TestCommandSetFromInLists(t *testing.T) {
	t.Setenv("INITECH_AGENT", "")
	t.Setenv(tui.PaneKeyEnv, "")
	startWatchFake(t, func(tui.IPCRequest) tui.IPCResponse {
		return tui.IPCResponse{OK: true, WatchAll: true, Data: `[{"ID":"w1","Owner":"eng1","SetFrom":"terminal"}]`}
	})
	out, err, _ := runWatch(t, "list")
	if err != nil || !strings.Contains(out, "set from a terminal") || !strings.Contains(out, "eng1") {
		t.Fatalf("watch: %q %v", out, err)
	}
	startWatchFake(t, setOK(`[{"ID":"s1","Owner":"eng1","Message":"`+strings.Repeat("x", 68)+`","SetFrom":"another rig"}]`))
	out, err = runCron(t, "list")
	if err != nil || !strings.Contains(out, "set from another rig") {
		t.Fatalf("cron: %q %v", out, err)
	}
}

func TestCommandServeClient(t *testing.T) {
	t.Setenv("INITECH_AGENT", "eng1")
	t.Setenv(tui.PaneKeyEnv, "test-only")
	req := stampSender(tui.IPCRequest{Action: "send", Target: "super"})
	if req.PaneKey != "test-only" || req.From != "eng1" {
		t.Fatal("bare send lost its fallback identity")
	}
	if stampSender(tui.IPCRequest{Action: "send", Host: "desk", Target: "super"}).PaneKey != "" {
		t.Fatal("host-qualified send carried the key")
	}
	_, err := deliverRequestVia(&bytes.Buffer{}, func(tui.IPCRequest) (*tui.IPCResponse, error) {
		return &tui.IPCResponse{Error: "only an agent this serve started can send to another machine through it"}, nil
	}, req)
	if err == nil || !strings.Contains(err.Error(), "restart initech serve") {
		t.Fatalf("old serve error: %v", err)
	}
}
