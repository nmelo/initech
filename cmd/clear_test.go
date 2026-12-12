package cmd

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/tui"
)

func TestRunClear_NoArgs(t *testing.T) {
	err := runClear(clearCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "specify agent") {
		t.Errorf("expected error about specifying agents, got: %v", err)
	}
}

func TestRunClear_SingleAgent(t *testing.T) {
	skipWindows(t)
	srv := startClearIPC(t, func(req tui.IPCRequest) tui.IPCResponse {
		if req.Action != "send" || req.Target != "eng1" || req.Text != "/clear" || !req.Enter {
			t.Errorf("unexpected request: %+v", req)
		}
		return tui.IPCResponse{OK: true}
	})
	t.Setenv("INITECH_SOCKET", srv)

	var buf bytes.Buffer
	clearCmd.SetOut(&buf)
	t.Cleanup(func() { clearCmd.SetOut(nil) })

	if err := runClear(clearCmd, []string{"eng1"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(buf.String(), "Cleared eng1") {
		t.Errorf("output = %q, want 'Cleared eng1'", buf.String())
	}
}

func TestRunClear_MultipleAgents(t *testing.T) {
	skipWindows(t)
	var received []string
	srv := startClearIPC(t, func(req tui.IPCRequest) tui.IPCResponse {
		received = append(received, req.Target)
		return tui.IPCResponse{OK: true}
	})
	t.Setenv("INITECH_SOCKET", srv)

	var buf bytes.Buffer
	clearCmd.SetOut(&buf)
	t.Cleanup(func() { clearCmd.SetOut(nil) })

	if err := runClear(clearCmd, []string{"eng1", "eng2", "qa1"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(received) != 3 {
		t.Errorf("expected 3 IPC calls, got %d", len(received))
	}
	for _, name := range []string{"eng1", "eng2", "qa1"} {
		if !strings.Contains(buf.String(), "Cleared "+name) {
			t.Errorf("output missing 'Cleared %s'", name)
		}
	}
}

func TestRunClear_All_SkipsSuper(t *testing.T) {
	skipWindows(t)
	panes := []tui.PaneInfo{
		{Name: "super", Alive: true},
		{Name: "eng1", Alive: true},
		{Name: "eng2", Alive: true},
	}
	var cleared []string
	srv := startClearIPC(t, func(req tui.IPCRequest) tui.IPCResponse {
		if req.Action == "list" {
			data, _ := json.Marshal(panes)
			return tui.IPCResponse{OK: true, Data: string(data)}
		}
		cleared = append(cleared, req.Target)
		return tui.IPCResponse{OK: true}
	})
	t.Setenv("INITECH_SOCKET", srv)

	clearAll = true
	t.Cleanup(func() { clearAll = false })

	var buf bytes.Buffer
	clearCmd.SetOut(&buf)
	t.Cleanup(func() { clearCmd.SetOut(nil) })

	if err := runClear(clearCmd, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, name := range cleared {
		if name == "super" {
			t.Error("--all should skip super")
		}
	}
	if len(cleared) != 2 {
		t.Errorf("expected 2 clears (eng1, eng2), got %d: %v", len(cleared), cleared)
	}
}

func TestRunClear_AgentNotFound(t *testing.T) {
	skipWindows(t)
	srv := startClearIPC(t, func(req tui.IPCRequest) tui.IPCResponse {
		return tui.IPCResponse{OK: false, Error: "pane not found: ghost"}
	})
	t.Setenv("INITECH_SOCKET", srv)

	var buf bytes.Buffer
	clearCmd.SetOut(&buf)
	clearCmd.SetErr(&buf)
	t.Cleanup(func() { clearCmd.SetOut(nil); clearCmd.SetErr(nil) })

	err := runClear(clearCmd, []string{"ghost"})
	if err == nil {
		t.Fatal("expected error for unknown agent")
	}
	if !strings.Contains(buf.String(), "pane not found") {
		t.Errorf("output = %q, want mention of pane not found", buf.String())
	}
}

func startClearIPC(t *testing.T, handler func(tui.IPCRequest) tui.IPCResponse) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "clr-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	sockPath := filepath.Join(dir, "test.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			scanner := tui.NewIPCScanner(conn)
			if scanner.Scan() {
				var req tui.IPCRequest
				json.Unmarshal(scanner.Bytes(), &req)
				// clear asks how many watches an agent kept after clearing it;
				// these tests are about the clear itself, so none are kept.
				resp := tui.IPCResponse{OK: true, Data: "0"}
				if req.Action != "watch_count" {
					resp = handler(req)
				}
				data, _ := json.Marshal(resp)
				conn.Write(data)
				conn.Write([]byte("\n"))
			}
			conn.Close()
		}
	}()
	return sockPath
}

func TestRunClear_UpdateMenuReportsDeferral(t *testing.T) {
	skipWindows(t)
	const reason = "held: codex is at a dialog (update picker), 0 ahead (receipt abc)"
	t.Setenv("INITECH_SOCKET", startClearIPC(t, func(req tui.IPCRequest) tui.IPCResponse {
		if req.Target != "codex" || req.Text != "/clear" || !req.Enter {
			t.Errorf("clear request %+v", req)
		}
		return tui.IPCResponse{OK: true, Delivery: tui.DeliveryHeld, Data: reason}
	}))
	var output bytes.Buffer
	clearCmd.SetOut(&output)
	t.Cleanup(func() { clearCmd.SetOut(nil) })
	if err := runClear(clearCmd, []string{"codex"}); err != nil || output.String() != reason+"\n" {
		t.Fatalf("clear said %q, error %v", output.String(), err)
	}
}

func TestGrokClearReportsRefusal(t *testing.T) {
	skipWindows(t)
	const reason = "not delivered: the message starts with /, which Grok reads as a command; put a word before it"
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", startClearIPC(t, func(req tui.IPCRequest) tui.IPCResponse {
		if req.Action != "send" || req.Text != "/clear" || !req.Enter || req.Target != "builder" {
			t.Errorf("clear request %+v", req)
		}
		return tui.IPCResponse{Delivery: tui.DeliveryNotDelivered, Error: reason}
	}))
	var out, errOut bytes.Buffer
	clearCmd.SetOut(&out)
	clearCmd.SetErr(&errOut)
	t.Cleanup(func() { clearCmd.SetOut(nil); clearCmd.SetErr(nil) })
	err := runClear(clearCmd, []string{"builder"})
	if v69Exit(err) != 1 || err.Error() != "1 agent(s) could not be cleared" || out.Len() != 0 || errOut.String() != "builder: "+reason+"\n" {
		t.Fatalf("clear stdout %q stderr %q error %v", out.String(), errOut.String(), err)
	}
}

// Run through the command's exit path. An unconfirmed send normally exits
// 2, but clear counts failed targets and returns 1, even among successes.
func TestRunClearCodexVerdicts(t *testing.T) {
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", startClearIPC(t, func(req tui.IPCRequest) tui.IPCResponse {
		if !req.Clear || req.Action != "send" || req.Text != "/clear" || !req.Enter {
			t.Errorf("missing clear request: %+v", req)
		}
		if req.Target == "second" {
			return tui.IPCResponse{OK: true, Delivery: tui.DeliveryUnconfirmed, Data: "no proof"}
		}
		return tui.IPCResponse{OK: true, Delivery: tui.DeliveryDelivered}
	}))
	prev := refreshStableCopy
	refreshStableCopy = func() {}
	defer func() { refreshStableCopy = prev }()
	defer rootCmd.SetArgs(nil)
	defer clearCmd.SetOut(nil)
	defer clearCmd.SetErr(nil)
	var exit int
	defer stubExitRoot(t, func(code int) { exit = code })()
	for _, tc := range []struct {
		targets  []string
		code     int
		out, err string
	}{
		{[]string{"first"}, 0, "Cleared first.\n", ""},
		{[]string{"first", "second", "third"}, 1, "Cleared first.\nCleared third.\n", "could not confirm delivery to second: no proof; peek the pane\n1 agent(s) could not be cleared\n"},
	} {
		exit = 0
		var out bytes.Buffer
		rootCmd.SetArgs(append([]string{"clear"}, tc.targets...))
		clearCmd.SetOut(&out)
		restore, stderr := captureStderr(t)
		clearCmd.SetErr(os.Stderr)
		Execute()
		restore()
		if exit != tc.code || out.String() != tc.out || stderr.String() != tc.err {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", tc.targets, exit, out.String(), stderr.String())
		}
	}
}
