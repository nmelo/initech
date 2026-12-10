//go:build !windows

package tui

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ini-x8qm: a caller outside the pane's processes. Claude Code's background
// host runs a session's tools under 'claude bg-spare' under 'claude
// bg-pty-host', whose parent is PID 1. That host is shared by every rig on a
// machine, so these tests never start one (the CTO's line, 2026-12-10): they
// stand in a double-forked child that launchd adopts, the same chain, with no
// initech process in it, carrying the pane's key as a pane's environment
// would.

// orphanReport is what the helper sends back: its parent PID and the reply.
type orphanReport struct {
	PPID  int    `json:"ppid"`
	Reply string `json:"reply"`
}

// orphanCall runs one request line against the unix socket sock from a
// double-forked child whose parent is PID 1, and returns its report. The
// child reports over a socket this test listens on, so the wait is on that
// event; the deadline only ends a broken run.
func orphanCall(t *testing.T, sock, line string) orphanReport {
	t.Helper()
	dir, err := os.MkdirTemp("", "x8r") // short: socket paths have a length limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	report := filepath.Join(dir, "r")
	ln, err := net.Listen("unix", report)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// sh starts the helper in the background and exits at once: the helper
	// is orphaned and launchd (or init) adopts it.
	cmd := exec.Command("/bin/sh", "-c", `"$0" -test.run='^TestX8OrphanHelperProcess$' >/dev/null 2>&1 & exit 0`, exe)
	cmd.Env = append(os.Environ(), "X8_SOCK="+sock, "X8_LINE="+line, "X8_REPORT="+report)
	if err := cmd.Run(); err != nil {
		t.Fatalf("start the orphan: %v", err)
	}
	// cmd.Run returned: sh has exited, so the helper is already adopted.
	// Tell it to go; it reports on the same connection.
	ln.(*net.UnixListener).SetDeadline(time.Now().Add(30 * time.Second)) // a hang guard
	conn, err := ln.Accept()
	if err != nil {
		t.Fatalf("no report from the orphan: %v", err)
	}
	defer conn.Close()
	fmt.Fprintln(conn, "go")
	var r orphanReport
	if err := json.NewDecoder(conn).Decode(&r); err != nil {
		t.Fatalf("orphan report: %v", err)
	}
	if r.PPID != 1 {
		t.Fatalf("the helper's parent is %d, not PID 1: not the orphan shape", r.PPID)
	}
	return r
}

// TestX8OrphanHelperProcess is the orphan's body; it does nothing unless
// orphanCall started it.
func TestX8OrphanHelperProcess(t *testing.T) {
	sock, report := os.Getenv("X8_SOCK"), os.Getenv("X8_REPORT")
	if sock == "" || report == "" {
		return
	}
	// Wait for the test's go, sent once the sh that started us has exited:
	// by then we are adopted. An event, no clock.
	rep, err := net.Dial("unix", report)
	if err != nil {
		return
	}
	defer rep.Close()
	rep.SetDeadline(time.Now().Add(30 * time.Second)) // a hang guard
	if _, err := bufio.NewReader(rep).ReadString('\n'); err != nil {
		return
	}
	r := orphanReport{PPID: os.Getppid()}
	if conn, err := net.Dial("unix", sock); err == nil {
		conn.SetDeadline(time.Now().Add(20 * time.Second))
		fmt.Fprintln(conn, os.Getenv("X8_LINE"))
		if line, err := bufio.NewReader(conn).ReadString('\n'); err == nil {
			r.Reply = strings.TrimSpace(line)
		} else {
			r.Reply = "no reply: " + err.Error()
		}
		conn.Close()
	} else {
		r.Reply = "dial: " + err.Error()
	}
	json.NewEncoder(rep).Encode(r)
}

// x8Window serves tu's IPC on a real socket and returns its path.
func x8Window(t *testing.T, tu *TUI) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "x8w")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	cleanup, err := tu.startIPC(sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	return sock
}

// withRigKey makes secret this process's rig key for the test.
func withRigKey(t *testing.T, secret string) *rigPaneKey {
	t.Helper()
	k := &rigPaneKey{secret: []byte(secret)}
	prev := currentPaneKey()
	setProcessPaneKey(k)
	t.Cleanup(func() { setProcessPaneKey(prev) })
	return k
}

// orphanIPC sends req to tu's window from the orphan and decodes the reply.
func orphanIPC(t *testing.T, tu *TUI, req IPCRequest) IPCResponse {
	t.Helper()
	line, _ := json.Marshal(req)
	r := orphanCall(t, x8Window(t, tu), string(line))
	var resp IPCResponse
	if err := json.Unmarshal([]byte(r.Reply), &resp); err != nil {
		t.Fatalf("reply %q: %v", r.Reply, err)
	}
	return resp
}

// AC1 and AC5, strip: an orphan carrying eng1's key sets and clears eng1's
// strip. At base the walk alone refuses it.
func TestX8Orphan_StripSetsAndClearsWithThePaneKey(t *testing.T) {
	k := withRigKey(t, "rig-a-secret")
	tu := newTestTUI(newEmuPane("eng1", 80, 24), newEmuPane("eng2", 80, 24))
	tu.strips = loadStripBook(filepath.Join(t.TempDir(), "strip.yaml"), time.Now())
	for _, items := range [][]string{{"a", "b"}, nil} {
		resp := orphanIPC(t, tu, IPCRequest{Action: "strip", Target: "eng1", Items: items, PaneKey: k.paneKeyFor("eng1")})
		if !resp.OK {
			t.Fatalf("strip %v from the orphan: %+v", items, resp)
		}
	}
	if got := tu.strips.get("eng1"); len(got) != 0 {
		t.Errorf("eng1's strip after the clear: %v", got)
	}
}

// AC2 and AC8: refused with one line, key or no key: another pane named; no
// key; a key for another agent; rig A's key against rig B's window.
func TestX8Orphan_StripRefusesWhatTheKeyDoesNotProve(t *testing.T) {
	rigB := withRigKey(t, "rig-b-secret")
	rigA := &rigPaneKey{secret: []byte("rig-a-secret")}
	tu := newTestTUI(newEmuPane("eng1", 80, 24), newEmuPane("eng2", 80, 24))
	tu.strips = loadStripBook(filepath.Join(t.TempDir(), "strip.yaml"), time.Now())
	for name, req := range map[string]IPCRequest{
		"another pane named":     {Action: "strip", Target: "eng2", Items: []string{"x"}, PaneKey: rigB.paneKeyFor("eng1")},
		"no key":                 {Action: "strip", Target: "eng1", Items: []string{"x"}},
		"another agent's key":    {Action: "strip", Target: "eng1", Items: []string{"x"}, PaneKey: rigB.paneKeyFor("eng2")},
		"rig A's key on rig B's": {Action: "strip", Target: "eng1", Items: []string{"x"}, PaneKey: rigA.paneKeyFor("eng1")},
	} {
		resp := orphanIPC(t, tu, req)
		if resp.OK || !strings.Contains(resp.Error, "initech strip sets only the strip of the pane it runs in") {
			t.Errorf("%s: %+v, want the strip refusal", name, resp)
		}
		if req.PaneKey != "" && strings.Contains(resp.Error, req.PaneKey) {
			t.Errorf("%s: the refusal prints the key", name)
		}
	}
	if got := tu.strips.get("eng1"); len(got) != 0 {
		t.Errorf("a refused call set eng1's strip: %v", got)
	}
}

// AC1 and AC5, cron: the orphan's job is owned by the key's agent, and only
// that agent may remove it.
func TestX8Orphan_CronKeepsTheOwner(t *testing.T) {
	k := withRigKey(t, "rig-a-secret")
	tu, _ := cronTUI(t)
	tu.panes = []PaneView{newEmuPane("eng1", 80, 24), newEmuPane("eng2", 80, 24)}
	body, _ := json.Marshal(CronAddRequest{To: "qa1", At: "09:30 weekdays", Message: "standup"})
	resp := orphanIPC(t, tu, IPCRequest{Action: "cron_add", Text: string(body), PaneKey: k.paneKeyFor("eng1")})
	if !resp.OK || !strings.Contains(resp.Data, "owned by eng1") {
		t.Fatalf("cron add from the orphan: %+v", resp)
	}
	if resp = orphanIPC(t, tu, IPCRequest{Action: "cron_remove", Target: "s1", PaneKey: k.paneKeyFor("eng2")}); resp.OK {
		t.Errorf("eng2's key removed eng1's job: %+v", resp)
	}
	if resp = orphanIPC(t, tu, IPCRequest{Action: "cron_remove", Target: "s1", PaneKey: k.paneKeyFor("eng1")}); !resp.OK {
		t.Errorf("eng1's key could not remove its job: %+v", resp)
	}
}

// AC1, AC3, AC5 and AC9, watch: the key gives the right owner; an agent that
// cannot be proved is refused with why, never taken for someone outside any
// pane; with neither name nor key the caller is outside any pane, as before.
func TestX8Orphan_WatchOwnerIsRightOrRefused(t *testing.T) {
	k := withRigKey(t, "rig-a-secret")
	tu := watchTUI(t, newEmuPane("eng1", 80, 24))
	resp := orphanIPC(t, tu, setIPCKey("", k.paneKeyFor("eng1"), beadReq("ini-a", "read it")))
	if !resp.OK || resp.Data != "w1" {
		t.Fatalf("watch set from the orphan with eng1's key: %+v", resp)
	}
	if w := tu.watches.Snapshot(opsT0); len(w) != 1 || w[0].Owner != "eng1" {
		t.Errorf("watches %+v, want one owned by eng1", w)
	}
	resp = orphanIPC(t, tu, setIPCKey("eng1", "", beadReq("ini-b", "read it")))
	if resp.OK || !strings.Contains(resp.Error, "sent no pane key") {
		t.Errorf("an agent with no key: %+v, want refused with why", resp)
	}
	resp = orphanIPC(t, tu, setIPCKey("", "", beadReq("ini-c", "read it")))
	if resp.OK || !strings.Contains(resp.Error, "run initech watch from inside your agent's pane") {
		t.Errorf("outside any pane: %+v, want today's refusal", resp)
	}
	if w := tu.watches.Snapshot(opsT0); len(w) != 1 {
		t.Errorf("a refused set stored a watch: %+v", w)
	}
}

// setIPCKey is a watch_set request as the new CLI sends it: the agent and the
// pane key from the pane's environment.
func setIPCKey(from, key string, r WatchSetRequest) IPCRequest {
	req := setIPC(from, r)
	req.PaneKey = key
	return req
}

// AC4: the serve daemon's sender check keeps its rule on the same shapes,
// with its own key.
func TestX8Orphan_TheServeDaemonKeepsItsRule(t *testing.T) {
	k := withRigKey(t, "serve-secret")
	d := &Daemon{headless: true, panes: []*Pane{newEmuPane("eng1", 80, 24)}}
	dir, err := os.MkdirTemp("", "x8d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadString('\n')
			agent, err := d.identifySendingPane(c, strings.TrimSpace(line))
			if err != nil {
				fmt.Fprintln(c, "refused: "+err.Error())
			} else {
				fmt.Fprintln(c, "agent: "+agent)
			}
			c.Close()
		}
	}()
	if r := orphanCall(t, sock, k.paneKeyFor("eng1")); r.Reply != "agent: eng1" {
		t.Errorf("the serve's own key: %q, want eng1", r.Reply)
	}
	for name, key := range map[string]string{"no key": "", "another rig's key": (&rigPaneKey{secret: []byte("rig-a-secret")}).paneKeyFor("eng1")} {
		if r := orphanCall(t, sock, key); !strings.HasPrefix(r.Reply, "refused: not inside one of its panes") {
			t.Errorf("%s: %q, want refused", name, r.Reply)
		}
	}
}
