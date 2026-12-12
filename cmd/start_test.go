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

const startRiskLine = "note: a Claude pane whose session was moved to the background starts empty; its work stays in that background session\n"

func TestRunStart_BackgroundSessionRiskBeforeStart(t *testing.T) {
	skipWindows(t)
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_MOCK_AGENT", "")
	dir := shortProjectDir(t)
	t.Chdir(dir)
	mustWriteFile(t, filepath.Join(dir, "initech.yaml"), "project: demo\nroot: "+dir+`
roles: [one, two, custom, fresh, similar, resume, other, code]
claude_args: [--continue]
role_overrides:
  two: {claude_args: [--model, example, --continue]}
  custom: {command: [claude, --continue]}
  fresh: {claude_args: []}
  similar: {claude_args: [--continue-other]}
  resume: {command: [claude, --resume]}
  other: {agent_type: generic, command: [tool, --continue]}
  code: {command: [codex, --continue]}
`)
	for _, tc := range []struct {
		name, targets, want string
	}{
		{"global flags", "one", startRiskLine},
		{"mixed batch", "other two one", startRiskLine},
		{"role flags", "two", startRiskLine},
		{"complete command", "custom", startRiskLine},
		{"role clears flags", "fresh", ""},
		{"different flag", "similar", ""},
		{"command replaces flags", "resume", ""},
		{"non-Claude", "other", ""},
		{"inferred Codex", "code", ""},
		{"unknown role", "absent", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkStartRisk(t, dir, tc.targets, tc.want)
		})
	}
	t.Run("mock", func(t *testing.T) {
		t.Setenv("INITECH_MOCK_AGENT", "standin")
		checkStartRisk(t, dir, "one", "")
	})
	t.Run("other socket", func(t *testing.T) {
		checkStartRisk(t, shortProjectDir(t), "one", "")
	})
	t.Run("no project", func(t *testing.T) {
		t.Chdir(t.TempDir())
		checkStartRisk(t, dir, "one", "")
	})
}

func checkStartRisk(t *testing.T, dir, roles, want string) {
	t.Helper()
	var stderr lockedBuffer
	// Check stderr as the stand-in receives each start, before it
	// replies. No pane or Claude process runs in this test.
	sock := tui.SocketPath(dir, "demo")
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("INITECH_SOCKET", sock)
	done := make(chan struct{})
	var requested []string
	t.Cleanup(func() {
		ln.Close()
		<-done
		if got := strings.Join(requested, " "); got != roles {
			t.Errorf("start requests = %q, want %q", got, roles)
		}
	})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var req tui.IPCRequest
			if err := json.NewDecoder(conn).Decode(&req); err != nil || req.Action != "start" {
				t.Errorf("expected start request, got %q, error %v", req.Action, err)
			}
			requested = append(requested, req.Target)
			if got := stderr.String(); got != want {
				t.Errorf("stderr before starting %s = %q, want %q", req.Target, got, want)
			}
			if err := json.NewEncoder(conn).Encode(tui.IPCResponse{OK: true}); err != nil {
				t.Error(err)
			}
			conn.Close()
		}
	}()

	var stdout bytes.Buffer
	startBead = ""
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&stderr)
	targets := strings.Fields(roles)
	rootCmd.SetArgs(append([]string{"start"}, targets...))
	t.Cleanup(func() { rootCmd.SetArgs(nil); rootCmd.SetOut(nil); rootCmd.SetErr(nil) })
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	wantOut := "Started " + strings.Join(targets, ".\nStarted ") + ".\n"
	if stdout.String() != wantOut || stderr.String() != want {
		t.Errorf("stdout %q, stderr %q, want %q and %q", stdout.String(), stderr.String(), wantOut, want)
	}
}

func TestRunStart_NoTargetsNoAdvisory(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", filepath.Join(t.TempDir(), "unused.sock"))
	startBead = ""
	var stderr bytes.Buffer
	rootCmd.SetErr(&stderr)
	rootCmd.SetArgs([]string{"start"})
	t.Cleanup(func() { rootCmd.SetArgs(nil); rootCmd.SetErr(nil) })
	if err := rootCmd.Execute(); err == nil || strings.Contains(stderr.String(), startRiskLine) {
		t.Fatalf("start without a target: err %v, stderr %q", err, stderr.String())
	}
}

func TestRunStart_Success(t *testing.T) {
	skipWindows(t)
	fakeProjectWithIPC(t, tui.IPCResponse{OK: true, Data: "started"})

	startBead = ""
	defer func() { startBead = "" }()

	var stdout bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"start", "eng1"})
	defer rootCmd.SetArgs(nil)

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(stdout.String(), "Started eng1") {
		t.Errorf("stdout = %q, want 'Started eng1'", stdout.String())
	}
}

func TestRunStart_AlreadyRunning(t *testing.T) {
	skipWindows(t)
	fakeProjectWithIPC(t, tui.IPCResponse{OK: true, Data: "already running"})

	startBead = ""
	defer func() { startBead = "" }()

	var stdout bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"start", "eng1"})
	defer rootCmd.SetArgs(nil)

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(stdout.String(), "already running") {
		t.Errorf("stdout = %q, want 'already running'", stdout.String())
	}
}

func TestRunStart_BeadWithMultipleAgentsError(t *testing.T) {
	skipWindows(t)
	fakeProjectWithIPC(t, tui.IPCResponse{OK: true})

	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"start", "eng1", "eng2", "--bead", "ini-abc"})
	defer rootCmd.SetArgs(nil)

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error for --bead with multiple agents")
	}
	if !strings.Contains(err.Error(), "single agent") {
		t.Errorf("error = %q, want 'single agent' constraint", err.Error())
	}
}

func TestRunStart_IPCError(t *testing.T) {
	skipWindows(t)
	fakeProjectWithIPC(t, tui.IPCResponse{OK: false, Error: "unknown agent"})

	startBead = ""
	defer func() { startBead = "" }()

	var stdout bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"start", "nobody"})
	defer rootCmd.SetArgs(nil)

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(stdout.String(), "unknown agent") {
		t.Errorf("stdout = %q, want warning about unknown agent", stdout.String())
	}
}

func TestRunStart_MultipleAgents(t *testing.T) {
	skipWindows(t)
	fakeProjectWithIPC(t, tui.IPCResponse{OK: true, Data: "started"})

	startBead = ""
	defer func() { startBead = "" }()

	var stdout bytes.Buffer
	rootCmd.SetOut(&stdout)
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{"start", "eng1", "eng2"})
	defer rootCmd.SetArgs(nil)

	if err := rootCmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Count(stdout.String(), "Started") != 2 {
		t.Errorf("expected 2 'Started' messages, got: %q", stdout.String())
	}
}
