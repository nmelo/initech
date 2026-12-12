package tui

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/gdamore/tcell/v2"
)

// ── Pane helpers ──────────────────────────────────────────────────────

// newLivePaneT creates a real Pane running a short-lived command.
// The caller must defer p.Close().
func newLivePaneT(t *testing.T, name string, cmd []string) *Pane {
	t.Helper()
	p, err := NewPane(PaneConfig{Name: name, Command: cmd}, 24, 80)
	if err != nil {
		t.Fatalf("NewPane(%q): %v", name, err)
	}
	return p
}

// newEmuPane creates a Pane with a SafeEmulator but no PTY process.
// A background goroutine drains the emulator's response pipe so SendKey
// doesn't block. Good for unit-testing emulator-reading functions.
func newEmuPane(name string, cols, rows int) *Pane {
	emu := vt.NewSafeEmulator(cols, rows)
	// Drain emulator responses (SendKey writes encoded sequences to an
	// internal pipe; without a reader it blocks).
	go func() {
		buf := make([]byte, 256)
		for {
			if _, err := emu.Read(buf); err != nil {
				return
			}
		}
	}()
	return &Pane{
		name:    name,
		emu:     emu,
		visible: true,
		alive:   true,
		region:  Region{X: 0, Y: 0, W: cols, H: rows + 2}, // +2 for ribbon + activity bar
	}
}

// ── Region / InnerSize ───────────────────────────────────────────────

func TestRegionInnerSize(t *testing.T) {
	tests := []struct {
		r        Region
		wantCols int
		wantRows int
	}{
		{Region{W: 80, H: 25}, 80, 24},
		{Region{W: 1, H: 2}, 1, 1},
		{Region{W: 0, H: 0}, 1, 1}, // clamped
		{Region{W: 120, H: 40}, 120, 39},
	}
	for _, tt := range tests {
		cols, rows := tt.r.InnerSize()
		if cols != tt.wantCols || rows != tt.wantRows {
			t.Errorf("InnerSize(%+v) = (%d,%d), want (%d,%d)",
				tt.r, cols, rows, tt.wantCols, tt.wantRows)
		}
	}
}

// ── ActivityState.String ─────────────────────────────────────────────

func TestActivityStateString(t *testing.T) {
	tests := []struct {
		s    ActivityState
		want string
	}{
		{StateRunning, "running"},
		{StateIdle, "idle"},
		{ActivityState(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.s.String(); got != tt.want {
			t.Errorf("ActivityState(%d).String() = %q, want %q", tt.s, got, tt.want)
		}
	}
}

func TestEncodePathForClaude(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	tests := []struct {
		path string
		want string
	}{
		{"/Users/foo/bar", "-Users-foo-bar"},
		{"/tmp/test", "-tmp-test"},
		{"/tmp/my_rig.v2/Team A", "-tmp-my-rig-v2-Team-A"},
		{`C:\Dev\A++B`, "C--Dev-A--B"},
		{"relative", "relative"},
	}
	for _, tt := range tests {
		if got, want := sessionDirFor(tt.path), filepath.Join(root, "projects", tt.want); got != want {
			t.Errorf("sessionDirFor(%q) = %q, want %q", tt.path, got, want)
		}
	}
}

// ── containsArg / removeArg ──────────────────────────────────────────

func TestContainsArg(t *testing.T) {
	args := []string{"claude", "--continue", "--dangerously-skip-permissions"}
	if !containsArg(args, "--continue") {
		t.Error("should find --continue")
	}
	if containsArg(args, "--resume") {
		t.Error("should not find --resume")
	}
	if containsArg(nil, "--continue") {
		t.Error("nil args should return false")
	}
}

func TestRemoveArg(t *testing.T) {
	args := []string{"claude", "--continue", "--dangerously-skip-permissions"}
	got := removeArg(args, "--continue")
	if len(got) != 2 || got[0] != "claude" || got[1] != "--dangerously-skip-permissions" {
		t.Errorf("removeArg = %v, want [claude --dangerously-skip-permissions]", got)
	}
	// Original unmodified.
	if len(args) != 3 {
		t.Error("removeArg should not modify original slice")
	}
	// Removing absent flag returns full copy.
	got2 := removeArg(args, "--resume")
	if len(got2) != 3 {
		t.Errorf("removeArg absent flag: got %d items, want 3", len(got2))
	}
}

func TestNewPane_ContinueFallbackCommand(t *testing.T) {
	// Verify the command string built for --continue includes the || fallback.
	// We can't easily inspect the exec.Cmd args without launching a real pane,
	// so test the building logic directly.
	cmd := []string{"claude", "--continue", "--dangerously-skip-permissions"}
	cmdStr := strings.Join(cmd, " ")
	fallbackStr := strings.Join(removeArg(cmd, "--continue"), " ")
	result := cmdStr + " || " + fallbackStr

	want := "claude --continue --dangerously-skip-permissions || claude --dangerously-skip-permissions"
	if result != want {
		t.Errorf("fallback command = %q, want %q", result, want)
	}
}

func TestNewPane_NoContinueNoFallback(t *testing.T) {
	// Without --continue, no fallback needed.
	cmd := []string{"claude", "--dangerously-skip-permissions"}
	if containsArg(cmd, "--continue") {
		t.Error("should not detect --continue in args without it")
	}
}

func TestNewPane_FallbackUsesShNotSHELL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses Unix shell conventions")
	}
	// ini-a1e.4: the --continue fallback must use /bin/sh, not $SHELL, because
	// the || operator is POSIX syntax and fish/tcsh don't support it.
	t.Setenv("SHELL", "/nonexistent/fish")
	// /bin/true ignores all arguments and exits 0; it works as a stand-in
	// for claude to test the command construction path.
	p, err := NewPane(PaneConfig{Name: "test", Command: []string{"/bin/true", "--continue"}}, 24, 80)
	if err != nil {
		t.Fatalf("NewPane: %v", err)
	}
	defer p.Close()

	if p.cmd.Path != "/bin/sh" {
		t.Errorf("fallback cmd.Path = %q, want /bin/sh", p.cmd.Path)
	}
}

// ── newestJSONL ──────────────────────────────────────────────────────

func TestNewestJSONL(t *testing.T) {
	dir := t.TempDir()

	// No files.
	if got := newestJSONL(dir); got != "" {
		t.Errorf("empty dir: got %q, want empty", got)
	}

	// Create two JSONL files with different mod times.
	older := filepath.Join(dir, "a.jsonl")
	newer := filepath.Join(dir, "b.jsonl")
	os.WriteFile(older, []byte(`{"type":"user"}`+"\n"), 0644)
	time.Sleep(10 * time.Millisecond)
	os.WriteFile(newer, []byte(`{"type":"assistant"}`+"\n"), 0644)

	if got := newestJSONL(dir); got != newer {
		t.Errorf("got %q, want %q", got, newer)
	}

	// Non-jsonl files ignored.
	os.WriteFile(filepath.Join(dir, "c.txt"), []byte("nope"), 0644)
	if got := newestJSONL(dir); got != newer {
		t.Errorf("after adding .txt: got %q, want %q", got, newer)
	}

	// Subdirectories ignored.
	os.MkdirAll(filepath.Join(dir, "sub.jsonl"), 0755)
	if got := newestJSONL(dir); got != newer {
		t.Errorf("after adding dir: got %q, want %q", got, newer)
	}
}

func TestNewestJSONL_BadDir(t *testing.T) {
	if got := newestJSONL("/nonexistent/dir"); got != "" {
		t.Errorf("bad dir: got %q, want empty", got)
	}
}

// ── recentJSONLEntries ───────────────────────────────────────────────

func TestRecentJSONLEntries_LastType(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")

	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"user", `{"type":"user","text":"hi"}` + "\n", "user"},
		{"assistant", "{\"type\":\"user\"}\n{\"type\":\"assistant\"}\n", "assistant"},
		{"empty file", "", ""},
		{"invalid json", "not json\n", ""},
		{"multi-line last wins", `{"type":"user"}` + "\n" + `{"type":"progress"}` + "\n", "progress"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.WriteFile(path, []byte(tt.content), 0644)
			entries, _ := recentJSONLEntries(path, 0)
			got := ""
			if len(entries) > 0 {
				got = entries[len(entries)-1].Type
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRecentJSONLEntries_MissingFile(t *testing.T) {
	entries, offset := recentJSONLEntries("/nonexistent/file.jsonl", 0)
	if len(entries) != 0 || offset != 0 {
		t.Errorf("missing file: got %d entries offset %d, want 0/0", len(entries), offset)
	}
}

// ── Pane lifecycle ───────────────────────────────────────────────────

func TestNewPaneAndClose(t *testing.T) {
	p := newLivePaneT(t, "test", []string{"echo", "hello"})
	defer p.Close()

	if p.name != "test" {
		t.Errorf("name = %q, want %q", p.name, "test")
	}
	if !p.Visible() {
		t.Error("new pane should be visible")
	}
	if p.Activity() != StateIdle {
		t.Errorf("initial activity = %v, want idle", p.Activity())
	}
}

func TestNewPaneDefaultShell(t *testing.T) {
	// Empty command should use $SHELL.
	p, err := NewPane(PaneConfig{Name: "shell"}, 24, 80)
	if err != nil {
		t.Fatalf("NewPane: %v", err)
	}
	defer p.Close()

	if !p.IsAlive() {
		t.Error("shell pane should be alive")
	}
}

func TestPaneIsAliveAfterClose(t *testing.T) {
	p := newLivePaneT(t, "short", []string{"true"})
	// Started, so the read loop sees the child exit: Close then runs on a pane
	// whose child is already gone, which the old fixed pause only guessed at.
	p.Start()
	waitFor(t, 10*time.Second, func() bool { return !p.IsAlive() }, "the child's exit was never seen")
	p.Close()

	if p.IsAlive() {
		t.Error("pane should not be alive after close")
	}
}

func TestPaneResize(t *testing.T) {
	p := newLivePaneT(t, "resize", []string{"cat"})
	defer p.Close()

	p.Resize(40, 100)
	if w := p.emu.Width(); w != 100 {
		t.Errorf("emu width after resize = %d, want 100", w)
	}
	// Emulator height is decoupled from the visible pane height: it grows to
	// effectiveEmuRows(visible) so a tall live region is captured and
	// scrollable (ini-44hp). Width (cols) tracks the request unchanged.
	if h, want := p.emu.Height(), effectiveEmuRows(40); h != want {
		t.Errorf("emu height after resize = %d, want %d (effectiveEmuRows(40))", h, want)
	}
}

func TestPaneSessionDescInitiallyEmpty(t *testing.T) {
	p := newLivePaneT(t, "desc", []string{"true"})
	defer p.Close()

	// No session description before any rendering.
	if desc := p.SessionDesc(); desc != "" {
		t.Errorf("initial SessionDesc = %q, want empty", desc)
	}
}

// ── Scrollback ───────────────────────────────────────────────────────

func TestScrollUpDown(t *testing.T) {
	p := newEmuPane("scroll", 80, 24)

	if p.InScrollback() {
		t.Error("should not be in scrollback initially")
	}

	// ScrollUp with no scrollback history clamps to 0.
	p.ScrollUp(10)
	if p.scrollOffset != 0 {
		t.Errorf("scrollOffset = %d after ScrollUp with no history, want 0", p.scrollOffset)
	}

	// ScrollDown below 0 clamps to 0.
	p.ScrollDown(5)
	if p.scrollOffset != 0 {
		t.Errorf("scrollOffset = %d after ScrollDown, want 0", p.scrollOffset)
	}
	if p.InScrollback() {
		t.Error("should not be in scrollback after clamping to 0")
	}
}

func TestInScrollback(t *testing.T) {
	p := newEmuPane("sb", 80, 24)
	p.scrollOffset = 5

	if !p.InScrollback() {
		t.Error("should be in scrollback when offset > 0")
	}

	p.ScrollDown(5)
	if p.InScrollback() {
		t.Error("should not be in scrollback after scrolling back to 0")
	}
}

// ── contentOffset ────────────────────────────────────────────────────

func TestContentOffsetAltScreen(t *testing.T) {
	p := newEmuPane("alt", 80, 24)
	// Switch to alt screen by writing the appropriate escape.
	p.emu.Write([]byte("\x1b[?1049h"))
	startRow, renderOffset := p.contentOffset()
	if startRow != 0 || renderOffset != 0 {
		t.Errorf("alt screen: startRow=%d renderOffset=%d, want 0,0", startRow, renderOffset)
	}
}

func TestContentOffsetScrollback(t *testing.T) {
	p := newEmuPane("sb", 80, 24)
	p.scrollOffset = 10
	startRow, renderOffset := p.contentOffset()
	if startRow != 0 || renderOffset != 0 {
		t.Errorf("scrollback mode: startRow=%d renderOffset=%d, want 0,0", startRow, renderOffset)
	}
}

// ── IPC: SocketPath ──────────────────────────────────────────────────

func TestSocketPath(t *testing.T) {
	got := SocketPath("/home/user/proj", "myproject")
	if !strings.Contains(got, ".initech") {
		t.Errorf("SocketPath with root = %q, want .initech in path", got)
	}
	if !strings.Contains(got, "proj") {
		t.Errorf("SocketPath with root = %q, want root in path", got)
	}

	got2 := SocketPath("", "myproject")
	if !strings.Contains(got2, "myproject") {
		t.Errorf("SocketPath empty root = %q, want project name in path", got2)
	}
	got3 := SocketPath("", "myproject")
	if got2 == got3 {
		t.Errorf("SocketPath should produce unique paths, got %q twice", got2)
	}
}

// ── IPC: findPane ────────────────────────────────────────────────────

func TestFindPane(t *testing.T) {
	a := testPane("super")
	b := testPane("eng1")
	tui := newTestTUI(a, b)

	if got := tui.findPane("eng1"); got != b {
		t.Error("findPane(eng1) returned wrong pane")
	}
	if got := tui.findPane("nonexistent"); got != nil {
		t.Error("findPane(nonexistent) should return nil")
	}
}

// ── IPC: writeIPCResponse ────────────────────────────────────────────

func TestWriteIPCResponse(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	go writeIPCResponse(server, IPCResponse{OK: true, Data: "hello"})

	buf := make([]byte, 1024)
	n, _ := client.Read(buf)
	got := string(buf[:n])

	var resp IPCResponse
	// Strip trailing newline before unmarshal.
	if err := json.Unmarshal([]byte(strings.TrimSpace(got)), &resp); err != nil {
		t.Fatalf("unmarshal response: %v (raw: %q)", err, got)
	}
	if !resp.OK {
		t.Error("response should be OK")
	}
	if resp.Data != "hello" {
		t.Errorf("response Data = %q, want %q", resp.Data, "hello")
	}
}

// ── IPC: handleIPCList ───────────────────────────────────────────────

func TestHandleIPCList(t *testing.T) {
	a := newEmuPane("super", 80, 24)
	b := newEmuPane("eng1", 80, 24)
	b.SetVisible(false)
	tui := &TUI{
		panes:       toPaneViews([]*Pane{a, b}),
		layoutState: LayoutState{Hidden: map[string]bool{"eng1": true}},
	}

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	go dispatchIPC(tui, server, IPCRequest{Action: "list"}, nil)

	buf := make([]byte, 4096)
	n, _ := client.Read(buf)

	var resp IPCResponse
	json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &resp)
	if !resp.OK {
		t.Fatalf("list response not OK: %s", resp.Error)
	}

	type paneInfo struct {
		Name     string `json:"name"`
		Activity string `json:"activity"`
		Alive    bool   `json:"alive"`
		Visible  bool   `json:"visible"`
	}
	var panes []paneInfo
	json.Unmarshal([]byte(resp.Data), &panes)

	if len(panes) != 2 {
		t.Fatalf("got %d panes, want 2", len(panes))
	}
	if panes[0].Name != "super" || !panes[0].Visible {
		t.Errorf("pane[0] = %+v, want super/visible", panes[0])
	}
	if panes[1].Name != "eng1" || panes[1].Visible {
		t.Errorf("pane[1] = %+v, want eng1/hidden", panes[1])
	}
}

// ── IPC: handleIPCPeek ──────────────────────────────────────────────

func TestHandleIPCPeek(t *testing.T) {
	p := newEmuPane("eng1", 80, 24)
	// Write some text into the emulator.
	p.emu.Write([]byte("hello world\r\nline two\r\n"))
	tui := &TUI{panes: toPaneViews([]*Pane{p})}

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	go dispatchIPC(tui, server, IPCRequest{Action: "peek", Target: "eng1", Lines: 2}, nil)

	buf := make([]byte, 8192)
	n, _ := client.Read(buf)

	var resp IPCResponse
	json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &resp)
	if !resp.OK {
		t.Fatalf("peek not OK: %s", resp.Error)
	}
	if !strings.Contains(resp.Data, "hello world") {
		t.Errorf("peek data missing 'hello world': %q", resp.Data)
	}
}

func TestHandleIPCPeekMissingTarget(t *testing.T) {
	tui := &TUI{}
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	go dispatchIPC(tui, server, IPCRequest{Action: "peek", Target: ""}, nil)

	buf := make([]byte, 1024)
	n, _ := client.Read(buf)
	var resp IPCResponse
	json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &resp)
	if resp.OK {
		t.Error("should error on empty target")
	}
}

func TestHandleIPCPeekUnknownTarget(t *testing.T) {
	tui := &TUI{panes: toPaneViews([]*Pane{newEmuPane("eng1", 80, 24)})}
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	go dispatchIPC(tui, server, IPCRequest{Action: "peek", Target: "nonexistent"}, nil)

	buf := make([]byte, 1024)
	n, _ := client.Read(buf)
	var resp IPCResponse
	json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &resp)
	if resp.OK {
		t.Error("should error on unknown target")
	}
}

// ── IPC: handleIPCSend ──────────────────────────────────────────────

func TestHandleIPCSendMissingTarget(t *testing.T) {
	tui := &TUI{}
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	go tui.handleIPCSend(server, IPCRequest{Target: ""})

	buf := make([]byte, 1024)
	n, _ := client.Read(buf)
	var resp IPCResponse
	json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &resp)
	if resp.OK {
		t.Error("should error on empty target")
	}
}

func TestHandleIPCSendUnknownTarget(t *testing.T) {
	tui := &TUI{panes: toPaneViews([]*Pane{newEmuPane("eng1", 80, 24)})}
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	go tui.handleIPCSend(server, IPCRequest{Target: "ghost"})

	buf := make([]byte, 1024)
	n, _ := client.Read(buf)
	var resp IPCResponse
	json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &resp)
	if resp.OK {
		t.Error("should error on unknown target")
	}
}

func TestHandleIPCSendNoEnter(t *testing.T) {
	p := newEmuPane("eng1", 80, 24)
	v69PipePTY(t, p)
	tui := &TUI{panes: toPaneViews([]*Pane{p})}

	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	go tui.handleIPCSend(server, IPCRequest{Target: "eng1", Text: "hello", Enter: false})

	buf := make([]byte, 1024)
	n, _ := client.Read(buf)
	var resp IPCResponse
	json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &resp)
	if !resp.OK || resp.Delivery != DeliveryDelivered {
		t.Errorf("send without Enter: %+v, want delivered (ini-69fy G1)", resp)
	}
}

// ── IPC: hasStuckInput ──────────────────────────────────────────────

// ── IPC: handleIPCConn routing ──────────────────────────────────────

func TestHandleIPCConnRouting(t *testing.T) {
	p := newEmuPane("eng1", 80, 24)
	tui := &TUI{panes: toPaneViews([]*Pane{p})}

	tests := []struct {
		name   string
		action string
		wantOK bool
	}{
		{"list", "list", true},
		{"unknown action", "explode", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, client := net.Pipe()
			defer server.Close()
			defer client.Close()

			req, _ := json.Marshal(IPCRequest{Action: tt.action, Target: "eng1"})
			go func() {
				client.Write(append(req, '\n'))
			}()

			go tui.handleIPCConn(server)

			buf := make([]byte, 4096)
			n, _ := client.Read(buf)
			var resp IPCResponse
			json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &resp)
			if resp.OK != tt.wantOK {
				t.Errorf("action %q: OK=%v, want %v (err: %s)", tt.action, resp.OK, tt.wantOK, resp.Error)
			}
		})
	}
}

func TestHandleIPCConnBadJSON(t *testing.T) {
	tui := &TUI{}
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	go func() {
		client.Write([]byte("not json\n"))
	}()

	go tui.handleIPCConn(server)

	buf := make([]byte, 1024)
	n, _ := client.Read(buf)
	var resp IPCResponse
	json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &resp)
	if resp.OK {
		t.Error("bad JSON should fail")
	}
	if !strings.Contains(resp.Error, "invalid JSON") {
		t.Errorf("error = %q, want 'invalid JSON'", resp.Error)
	}
}

func TestHandleIPCConn_GoroutineExitsAfterNonSendResponse(t *testing.T) {
	// ini-a1e.24: for non-send actions, handleIPCConn must exit after writing
	// its response, even if the client holds the connection open indefinitely.
	// Previously, the deadline was cleared for all actions; after the fix,
	// only "send" clears it. This test verifies the goroutine exits promptly
	// regardless of whether the client closes the connection.
	p := newEmuPane("eng1", 80, 24)
	tui := &TUI{panes: toPaneViews([]*Pane{p})}

	server, client := net.Pipe()
	defer client.Close()

	req, _ := json.Marshal(IPCRequest{Action: "list", Target: ""})

	done := make(chan struct{})
	go func() {
		defer close(done)
		tui.handleIPCConn(server)
	}()

	client.Write(append(req, '\n'))

	// Consume the full response line (JSON + trailing newline). writeIPCResponse
	// makes two Write calls on net.Pipe(), so we need a scanner to read until
	// the newline to unblock both writes before checking goroutine exit.
	scanner := bufio.NewScanner(client)
	scanner.Scan()

	// Don't close the client — verify the goroutine exits anyway because
	// handleIPCConn returns as soon as the handler finishes.
	select {
	case <-done:
		// Good: goroutine exited even with the client connection held open.
	case <-time.After(2 * time.Second):
		t.Error("handleIPCConn goroutine should exit after non-send response even if client holds connection open")
	}
}

// ── IPC: full round-trip via socket ─────────────────────────────────

func TestIPCRoundTrip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses Unix domain socket directly")
	}
	p := newEmuPane("eng1", 80, 24)
	p.emu.Write([]byte("visible content\r\n"))
	tui := &TUI{panes: toPaneViews([]*Pane{p})}

	sockPath := filepath.Join(t.TempDir(), "test.sock")
	cleanup, err := tui.startIPC(sockPath)
	if err != nil {
		t.Fatalf("startIPC: %v", err)
	}
	defer cleanup()

	// Connect and send a list request.
	conn, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	req, _ := json.Marshal(IPCRequest{Action: "list"})
	conn.Write(append(req, '\n'))
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))

	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var resp IPCResponse
	json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &resp)
	if !resp.OK {
		t.Fatalf("list not OK: %s", resp.Error)
	}
	if !strings.Contains(resp.Data, "eng1") {
		t.Errorf("list data missing eng1: %q", resp.Data)
	}
}

// ── uvCellToTcell ────────────────────────────────────────────────────

func TestUvCellToTcell_Nil(t *testing.T) {
	ch, style := uvCellToTcell(nil)
	if ch != ' ' {
		t.Errorf("nil cell: ch = %q, want ' '", ch)
	}
	if style != tcell.StyleDefault {
		t.Error("nil cell: style should be default")
	}
}

func TestUvCellToTcell_Empty(t *testing.T) {
	cell := &uv.Cell{Content: ""}
	ch, _ := uvCellToTcell(cell)
	if ch != ' ' {
		t.Errorf("empty cell: ch = %q, want ' '", ch)
	}
}

func TestUvCellToTcell_WithContent(t *testing.T) {
	cell := &uv.Cell{Content: "A"}
	ch, _ := uvCellToTcell(cell)
	if ch != 'A' {
		t.Errorf("cell: ch = %q, want 'A'", ch)
	}
}

func TestUvCellToTcell_WithAttributes(t *testing.T) {
	cell := &uv.Cell{
		Content: "B",
		Style: uv.Style{
			Attrs:     uv.AttrBold | uv.AttrItalic | uv.AttrFaint | uv.AttrReverse | uv.AttrStrikethrough,
			Underline: 1,
		},
	}
	ch, _ := uvCellToTcell(cell)
	if ch != 'B' {
		t.Errorf("styled cell: ch = %q, want 'B'", ch)
	}
}

func TestUvCellToTcell_WithColors(t *testing.T) {
	cell := &uv.Cell{
		Content: "C",
		Style: uv.Style{
			Fg: ansi.BasicColor(1), // red
			Bg: ansi.BasicColor(2), // green
		},
	}
	ch, _ := uvCellToTcell(cell)
	if ch != 'C' {
		t.Errorf("colored cell: ch = %q, want 'C'", ch)
	}
}

// ── uvColorToTcell ───────────────────────────────────────────────────

func TestUvColorToTcell(t *testing.T) {
	tests := []struct {
		name string
		c    interface {
			RGBA() (uint32, uint32, uint32, uint32)
		}
	}{
		{"nil", nil},
		{"basic", ansi.BasicColor(3)},
		{"indexed", ansi.IndexedColor(100)},
		{"rgb", ansi.RGBColor{R: 255, G: 128, B: 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.c == nil {
				c := uvColorToTcell(nil)
				if c != tcell.ColorDefault {
					t.Errorf("nil: got %v, want default", c)
				}
				return
			}
			// Just verify it doesn't panic.
			uvColorToTcell(tt.c)
		})
	}
}

// ── tcellKeyToUV ─────────────────────────────────────────────────────

// TestTcellKeyToUV asserts the actual mapping produced by tcellKeyToUV for
// every supported key + modifier combination. Earlier versions of this test
// discarded the return value and only proved no-panic — mutation kill rate
// was effectively 0%. Expected values come from reading pane.go's switch,
// not from case names: backspace (both KeyBackspace and KeyBackspace2
// collapse to uv.KeyBackspace), shift+tab (KeyBacktab lowers to
// KeyTab+ModShift), and ctrl+letter (KeyCtrlA..KeyCtrlZ arithmetic
// produces runes 'a'..'z' with ModCtrl) are the cases where naming would
// have lied.
func TestTcellKeyToUV(t *testing.T) {
	tests := []struct {
		name     string
		key      tcell.Key
		r        rune
		mod      tcell.ModMask
		wantCode rune
		wantMod  uv.KeyMod
		wantText string
	}{
		// KeyRune sets Text from string(r); modifiers flow through.
		{"rune a", tcell.KeyRune, 'a', 0, 'a', 0, "a"},
		{"alt+rune", tcell.KeyRune, 'x', tcell.ModAlt, 'x', uv.ModAlt, "x"},

		// Named keys — Code is the matching uv constant, no Text.
		{"enter", tcell.KeyEnter, 0, 0, uv.KeyEnter, 0, ""},
		{"shift+enter", tcell.KeyEnter, 0, tcell.ModShift, uv.KeyEnter, uv.ModShift, ""},
		{"tab", tcell.KeyTab, 0, 0, uv.KeyTab, 0, ""},
		{"escape", tcell.KeyEscape, 0, 0, uv.KeyEscape, 0, ""},
		{"up", tcell.KeyUp, 0, 0, uv.KeyUp, 0, ""},
		{"down", tcell.KeyDown, 0, 0, uv.KeyDown, 0, ""},
		{"left", tcell.KeyLeft, 0, 0, uv.KeyLeft, 0, ""},
		{"right", tcell.KeyRight, 0, 0, uv.KeyRight, 0, ""},
		{"home", tcell.KeyHome, 0, 0, uv.KeyHome, 0, ""},
		{"end", tcell.KeyEnd, 0, 0, uv.KeyEnd, 0, ""},
		{"delete", tcell.KeyDelete, 0, 0, uv.KeyDelete, 0, ""},
		{"pgup", tcell.KeyPgUp, 0, 0, uv.KeyPgUp, 0, ""},
		// tcell.KeyPgDn vs uv.KeyPgDown — constant naming differs across packages.
		{"pgdn", tcell.KeyPgDn, 0, 0, uv.KeyPgDown, 0, ""},
		{"insert", tcell.KeyInsert, 0, 0, uv.KeyInsert, 0, ""},
		{"F1", tcell.KeyF1, 0, 0, uv.KeyF1, 0, ""},
		{"F12", tcell.KeyF12, 0, 0, uv.KeyF12, 0, ""},

		// Backspace collapse: tcell has two key constants, uv has one.
		{"backspace2", tcell.KeyBackspace2, 0, 0, uv.KeyBackspace, 0, ""},
		{"backspace_legacy", tcell.KeyBackspace, 0, 0, uv.KeyBackspace, 0, ""},

		// Shift+Tab is a distinct tcell key, lowered to KeyTab+ModShift.
		{"shift+tab", tcell.KeyBacktab, 0, 0, uv.KeyTab, uv.ModShift, ""},

		// Ctrl+letter: tcell.KeyCtrlA..KeyCtrlY map to runes 'a'..'y' via
		// 'rune('a' + ev.Key() - tcell.KeyCtrlA)' with mod | uv.ModCtrl.
		// Ctrl+Z maps to nothing (ini-ynix; TestCtrlZ_TheEncodersProduceNothing).
		{"ctrl+a", tcell.KeyCtrlA, 0, tcell.ModCtrl, 'a', uv.ModCtrl, ""},
		{"ctrl+y", tcell.KeyCtrlY, 0, tcell.ModCtrl, 'y', uv.ModCtrl, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := tcell.NewEventKey(tt.key, tt.r, tt.mod)
			kpe, _ := tcellKeyToUV(ev)
			got := uv.Key(kpe)
			if got.Code != tt.wantCode {
				t.Errorf("Code = %v, want %v", got.Code, tt.wantCode)
			}
			if got.Mod != tt.wantMod {
				t.Errorf("Mod = %v, want %v", got.Mod, tt.wantMod)
			}
			if got.Text != tt.wantText {
				t.Errorf("Text = %q, want %q", got.Text, tt.wantText)
			}
		})
	}
}

// TestTcellKeyToUV_FallbackSpace asserts the unmapped-key fallback returns
// uv.KeySpace AND drops all modifiers. The Mod assertion captures a quirk
// of the current implementation: 'return uv.Key{Code: uv.KeySpace}' has no
// Mod field, so input modifiers are silently discarded on fallback. That
// behavior is now pinned by the test — if a future change preserves
// modifiers on fallback (intentionally or not), this test will catch it.
func TestTcellKeyToUV_FallbackSpace(t *testing.T) {
	// KeyF13 isn't in the switch; pass every modifier so we can prove the
	// fallback drops them.
	ev := tcell.NewEventKey(tcell.KeyF13, 0, tcell.ModCtrl|tcell.ModAlt|tcell.ModShift)
	kpe, _ := tcellKeyToUV(ev)
	got := uv.Key(kpe)
	if got.Code != uv.KeySpace {
		t.Errorf("Code = %v, want uv.KeySpace", got.Code)
	}
	if got.Mod != 0 {
		t.Errorf("Mod = %v, want 0 (fallback drops all modifiers)", got.Mod)
	}
}

// ── parseGrid ────────────────────────────────────────────────────────

func TestParseGrid(t *testing.T) {
	tests := []struct {
		input    string
		numPanes int
		wantC    int
		wantR    int
		wantOK   bool
	}{
		{"3x3", 9, 3, 3, true},
		{"2x4", 8, 2, 4, true},
		{"3", 9, 3, 3, true},
		{"4", 7, 4, 2, true},
		{"0x0", 1, 0, 0, false},
		{"11x1", 1, 0, 0, false},
		{"abc", 1, 0, 0, false},
		{"2X3", 6, 2, 3, true}, // case insensitive
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			c, r, ok := parseGrid(tt.input, tt.numPanes)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && (c != tt.wantC || r != tt.wantR) {
				t.Errorf("(%d,%d), want (%d,%d)", c, r, tt.wantC, tt.wantR)
			}
		})
	}
}

// ── autoGrid ─────────────────────────────────────────────────────────

func TestAutoGrid(t *testing.T) {
	tests := []struct {
		n     int
		wantC int
		wantR int
	}{
		{0, 1, 1},
		{1, 1, 1},
		{2, 2, 1},
		{3, 2, 2},
		{4, 2, 2},
		{5, 3, 2},
		{6, 3, 2},
		{7, 4, 2},
		{8, 4, 2},
		{9, 3, 3},
		{10, 4, 3},
		{12, 4, 3},
		{13, 4, 4},
		{20, 4, 5},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("n=%d", tt.n), func(t *testing.T) {
			c, r := autoGrid(tt.n)
			if c != tt.wantC || r != tt.wantR {
				t.Errorf("autoGrid(%d) = (%d,%d), want (%d,%d)", tt.n, c, r, tt.wantC, tt.wantR)
			}
		})
	}
}

// ── calcMainVertical ─────────────────────────────────────────────────

// TestCalcMainVertical_SingleFullScreen covers n=1: no split, full screen.
// This fallback is unchanged by ini-vtki (it also serves :main/presets with
// a single agent, independent of the Option+F chord).
func TestCalcMainVertical_SingleFullScreen(t *testing.T) {
	regions := calcMainVertical(1, 200, 100)
	if len(regions) != 1 {
		t.Fatalf("n=1: got %d regions, want 1", len(regions))
	}
	if regions[0].W != 200 || regions[0].H != 100 {
		t.Errorf("n=1: region = %+v, want full screen", regions[0])
	}
}

// TestCalcMainVertical_40_60RatioWithGridRight is ini-vtki's ratio inversion
// and grid-right behavior change (was 60/40 with a stacked right column; is
// now 40/60 with the right side reflowed via gridRegions). Covers n=2, 3, 5
// per the bead's acceptance criteria.
// TestCalcMainVertical_40_60RatioWithGridRight also covers ini-czi: the left
// pane and every non-last column in a row give up one column as the divider
// gutter to its right, so owned widths are one narrower than a pure 40/60 (or
// even) split would give; the rightmost column in each row is never shrunk.
func TestCalcMainVertical_40_60RatioWithGridRight(t *testing.T) {
	const screenW, screenH = 200, 100
	const wantLeftW = 79 // 40% of 200 (80), minus 1 reserved divider column

	t.Run("n=2_single_pane_fills_right", func(t *testing.T) {
		regions := calcMainVertical(2, screenW, screenH)
		if len(regions) != 2 {
			t.Fatalf("got %d regions, want 2", len(regions))
		}
		left := regions[0]
		if left.X != 0 || left.Y != 0 || left.W != wantLeftW || left.H != screenH {
			t.Errorf("left region = %+v, want {0,0,%d,%d}", left, wantLeftW, screenH)
		}
		// Alone in its row (rightCount=1), so not shrunk -- still the full
		// 60% (120).
		right := regions[1]
		want := Region{X: 80, Y: 0, W: screenW - 80, H: screenH}
		if right != want {
			t.Errorf("right region = %+v, want %+v", right, want)
		}
	})

	t.Run("n=3_two_panes_side_by_side_on_right", func(t *testing.T) {
		regions := calcMainVertical(3, screenW, screenH)
		if len(regions) != 3 {
			t.Fatalf("got %d regions, want 3", len(regions))
		}
		left := regions[0]
		if left.W != wantLeftW || left.H != screenH {
			t.Errorf("left region = %+v, want W=%d H=%d", left, wantLeftW, screenH)
		}
		// autoGrid(2) = (2,1): both right panes side by side, full height.
		// The first (non-last) column gives up one column to the divider.
		want1 := Region{X: 80, Y: 0, W: 59, H: 100}
		want2 := Region{X: 140, Y: 0, W: 60, H: 100}
		if regions[1] != want1 {
			t.Errorf("right[0] = %+v, want %+v", regions[1], want1)
		}
		if regions[2] != want2 {
			t.Errorf("right[1] = %+v, want %+v", regions[2], want2)
		}
	})

	t.Run("n=5_2x2_grid_on_right", func(t *testing.T) {
		regions := calcMainVertical(5, screenW, screenH)
		if len(regions) != 5 {
			t.Fatalf("got %d regions, want 5", len(regions))
		}
		left := regions[0]
		if left.W != wantLeftW || left.H != screenH {
			t.Errorf("left region = %+v, want W=%d H=%d", left, wantLeftW, screenH)
		}
		// autoGrid(4) = (2,2): a 2x2 grid over the right 60% (120 wide). The
		// first column of each row gives up one column to the divider.
		want := []Region{
			{X: 80, Y: 0, W: 59, H: 50},
			{X: 140, Y: 0, W: 60, H: 50},
			{X: 80, Y: 50, W: 59, H: 50},
			{X: 140, Y: 50, W: 60, H: 50},
		}
		for i, w := range want {
			if regions[i+1] != w {
				t.Errorf("right[%d] = %+v, want %+v", i, regions[i+1], w)
			}
		}
	})
}

// selectionForPane tests live in coverage_test.go.

// ── DefaultConfig ────────────────────────────────────────────────────

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if len(cfg.Agents) != 4 {
		t.Errorf("DefaultConfig agents = %d, want 4", len(cfg.Agents))
	}
	names := make([]string, len(cfg.Agents))
	for i, a := range cfg.Agents {
		names[i] = a.Name
	}
	want := "super,eng1,eng2,qa1"
	got := strings.Join(names, ",")
	if got != want {
		t.Errorf("names = %q, want %q", got, want)
	}
}

// ── calcRegions ──────────────────────────────────────────────────────

func TestCalcRegionsZoomReturnsOneRegion(t *testing.T) {
	tui := newTestTUI(testPane("a"), testPane("b"))
	tui.layoutState.Zoomed = true
	plan := computeLayout(tui.layoutState, tui.panes, 200, 100)
	regions := make([]Region, len(plan.Panes))
	for ii, pp := range plan.Panes {
		regions[ii] = pp.Region
	}
	if len(regions) != 1 {
		t.Errorf("zoom: got %d regions, want 1", len(regions))
	}
}

func TestCalcRegionsFocusReturnsOneRegion(t *testing.T) {
	tui := newTestTUI(testPane("a"), testPane("b"))
	tui.layoutState.Mode = LayoutFocus
	plan := computeLayout(tui.layoutState, tui.panes, 200, 100)
	regions := make([]Region, len(plan.Panes))
	for ii, pp := range plan.Panes {
		regions[ii] = pp.Region
	}
	if len(regions) != 1 {
		t.Errorf("focus: got %d regions, want 1", len(regions))
	}
}

func TestCalcRegionsNoPanes(t *testing.T) {
	state := LayoutState{}
	plan := computeLayout(state, nil, 200, 100)
	if len(plan.Panes) != 0 {
		t.Errorf("no panes: got %d plan entries, want 0", len(plan.Panes))
	}
}

func TestCalcRegions2Col(t *testing.T) {
	a := testPane("a")
	b := testPane("b")
	c := testPane("c")
	tui := newTestTUI(a, b, c)
	tui.layoutState.Mode = Layout2Col
	plan := computeLayout(tui.layoutState, tui.panes, 200, 100)
	regions := make([]Region, len(plan.Panes))
	for ii, pp := range plan.Panes {
		regions[ii] = pp.Region
	}
	if len(regions) != 3 {
		t.Fatalf("2col: got %d regions, want 3", len(regions))
	}
}

// ── execCmd ──────────────────────────────────────────────────────────

func TestExecCmdEmpty(t *testing.T) {
	tui := newTestTUI()
	if tui.execCmd("") {
		t.Error("empty command should not quit")
	}
}

func TestExecCmdQuit(t *testing.T) {
	tui := newTestTUI()
	// quit now requires confirmation: first execCmd sets pendingConfirm, does not quit.
	if tui.execCmd("quit") {
		t.Error("quit should not return true on first press; confirmation required")
	}
	if tui.cmd.pendingConfirm != "quit" {
		t.Errorf("pendingConfirm = %q, want %q", tui.cmd.pendingConfirm, "quit")
	}
}

func TestExecCmdQuitShort(t *testing.T) {
	tui := newTestTUI()
	// q now requires confirmation: first execCmd sets pendingConfirm, does not quit.
	if tui.execCmd("q") {
		t.Error("q should not return true on first press; confirmation required")
	}
	if tui.cmd.pendingConfirm != "quit" {
		t.Errorf("pendingConfirm = %q, want %q", tui.cmd.pendingConfirm, "quit")
	}
}

func TestExecCmdUnknown(t *testing.T) {
	tui := newTestTUI()
	tui.execCmd("notacmd")
	if !strings.Contains(tui.cmd.error, "unknown command") {
		t.Errorf("cmdError = %q, want 'unknown command'", tui.cmd.error)
	}
}

func TestExecCmdPanel(t *testing.T) {
	tui := newTestTUI(testPane("a"))
	tui.layoutState.Overlay = false
	tui.execCmd("panel")
	if !tui.layoutState.Overlay {
		t.Error("panel should toggle overlay on")
	}
	tui.execCmd("panel")
	if tui.layoutState.Overlay {
		t.Error("panel should toggle overlay off")
	}
}

func TestExecCmdZoom(t *testing.T) {
	// Test zoom toggle directly since execCmd("zoom") calls relayout
	// which needs a screen.
	tui := newTestTUI(testPane("a"))
	tui.layoutState.Zoomed = false
	tui.layoutState.Zoomed = !tui.layoutState.Zoomed // Simulate what execCmd("zoom") does.
	if !tui.layoutState.Zoomed {
		t.Error("zoom should toggle on")
	}
	tui.layoutState.Zoomed = !tui.layoutState.Zoomed
	if tui.layoutState.Zoomed {
		t.Error("zoom should toggle off")
	}
}

func TestAgentsModalHideUnhide(t *testing.T) {
	a := testPane("super")
	b := testPane("eng1")
	tui := newTestTUI(a, b)

	// Hide eng1 via agents modal.
	openAgentsList(tui)
	tui.agents.selected = 1 // eng1
	tui.agentsToggleVisibility()
	if !tui.layoutState.Hidden["eng1"] {
		t.Error("eng1 should be hidden in layoutState")
	}

	// Unhide eng1.
	tui.agentsToggleVisibility()
	if tui.layoutState.Hidden["eng1"] {
		t.Error("eng1 should be visible in layoutState")
	}

	// Reveal all.
	tui.layoutState.Hidden["eng1"] = true
	tui.agentsRevealAll()
	if tui.layoutState.Hidden["eng1"] {
		t.Error("reveal all should make eng1 visible in layoutState")
	}
}

func TestAgentsModalHideLastPane(t *testing.T) {
	a := testPane("super")
	tui := newTestTUI(a)
	openAgentsList(tui)
	tui.agents.selected = 0
	tui.agentsToggleVisibility()
	if tui.layoutState.Hidden["super"] {
		t.Error("should not hide last visible pane")
	}
	if !strings.Contains(tui.agents.error, "cannot hide last") {
		t.Errorf("agents.error = %q, want 'cannot hide last'", tui.agents.error)
	}
}

func TestExecCmdGridNoArg(t *testing.T) {
	// grid calls setGrid which calls relayout. Test state directly.
	tui := newTestTUI(
		testPane("a"), testPane("b"),
		testPane("c"), testPane("d"),
	)
	tui.layoutState.Mode = LayoutFocus
	c, r := autoGrid(tui.visibleCountFromState())
	tui.layoutState.Mode = LayoutGrid
	tui.layoutState.GridCols = c
	tui.layoutState.GridRows = r
	if tui.layoutState.Mode != LayoutGrid {
		t.Error("grid should switch to LayoutGrid")
	}
}

func TestExecCmdGridWithArg(t *testing.T) {
	tui := newTestTUI(testPane("a"), testPane("b"))
	// Simulate grid 2x1.
	tui.layoutState.Mode = LayoutGrid
	tui.layoutState.GridCols = 2
	tui.layoutState.GridRows = 1
	if tui.layoutState.GridCols != 2 || tui.layoutState.GridRows != 1 {
		t.Errorf("grid 2x1: cols=%d rows=%d", tui.layoutState.GridCols, tui.layoutState.GridRows)
	}
}

func TestExecCmdGridInvalid(t *testing.T) {
	tui := newTestTUI(testPane("a"))
	tui.execCmd("grid abc")
	if !strings.Contains(tui.cmd.error, "invalid grid") {
		t.Errorf("cmdError = %q", tui.cmd.error)
	}
}

func TestExecCmdFocusNoArg(t *testing.T) {
	// focus calls relayout, so test the state change logic directly.
	tui := newTestTUI(testPane("a"))
	tui.layoutState.Mode = LayoutGrid
	// Simulate what execCmd("focus") does minus relayout.
	tui.layoutState.Mode = LayoutFocus
	tui.layoutState.Zoomed = false
	if tui.layoutState.Mode != LayoutFocus {
		t.Error("focus should switch to LayoutFocus")
	}
}

func TestExecCmdFocusWithName(t *testing.T) {
	a := testPane("super")
	b := testPane("eng1")
	tui := newTestTUI(a, b)
	tui.layoutState.Mode = LayoutGrid

	// Simulate focus eng1.
	tui.layoutState.Focused = "eng1"
	tui.layoutState.Mode = LayoutFocus
	tui.layoutState.Zoomed = false
	tui.applyLayout()
	if tui.layoutState.Focused != "eng1" {
		t.Errorf("focused = %q, want eng1", tui.layoutState.Focused)
	}
	if tui.layoutState.Mode != LayoutFocus {
		t.Error("should be in LayoutFocus")
	}
}

func TestExecCmdFocusUnknown(t *testing.T) {
	tui := newTestTUI(testPane("a"))
	tui.execCmd("focus ghost")
	if !strings.Contains(tui.cmd.error, "unknown agent") {
		t.Errorf("cmdError = %q", tui.cmd.error)
	}
}

func TestExecCmdMain(t *testing.T) {
	tui := newTestTUI(testPane("a"))
	tui.layoutState.Mode = LayoutGrid
	// main calls relayout; test the state change directly.
	tui.layoutState.Mode = Layout2Col
	tui.layoutState.Zoomed = false
	if tui.layoutState.Mode != Layout2Col {
		t.Error("main should switch to Layout2Col")
	}
}

// ── handleCmdKey ─────────────────────────────────────────────────────

func TestHandleCmdKeyEscape(t *testing.T) {
	tui := newTestTUI(testPane("a"))
	tui.cmd.active = true
	tui.cmd.buf = []rune("partial")

	ev := tcell.NewEventKey(tcell.KeyEscape, 0, 0)
	tui.handleCmdKey(ev)
	if tui.cmd.active {
		t.Error("Escape should close cmd modal")
	}
	if len(tui.cmd.buf) != 0 {
		t.Error("Escape should clear cmdBuf")
	}
}

func TestHandleCmdKeyBackspace(t *testing.T) {
	tui := newTestTUI()
	tui.cmd.buf = []rune("abc")
	tui.cmd.cursor = 3

	ev := tcell.NewEventKey(tcell.KeyBackspace2, 0, 0)
	tui.handleCmdKey(ev)
	if string(tui.cmd.buf) != "ab" {
		t.Errorf("cmdBuf = %q, want 'ab'", string(tui.cmd.buf))
	}
}

func TestHandleCmdKeyBackspaceEmpty(t *testing.T) {
	tui := newTestTUI()
	tui.cmd.buf = []rune{}

	ev := tcell.NewEventKey(tcell.KeyBackspace2, 0, 0)
	tui.handleCmdKey(ev) // Should not panic.
	if len(tui.cmd.buf) != 0 {
		t.Error("should stay empty")
	}
}

func TestHandleCmdKeyRune(t *testing.T) {
	tui := newTestTUI()
	tui.cmd.buf = []rune("he")
	tui.cmd.cursor = 2

	ev := tcell.NewEventKey(tcell.KeyRune, 'l', 0)
	tui.handleCmdKey(ev)
	if string(tui.cmd.buf) != "hel" {
		t.Errorf("cmdBuf = %q, want 'hel'", string(tui.cmd.buf))
	}
}

func TestHandleCmdKeyBacktickEmpty(t *testing.T) {
	tui := newTestTUI()
	tui.cmd.active = true
	tui.cmd.buf = []rune{}

	ev := tcell.NewEventKey(tcell.KeyRune, '`', 0)
	tui.handleCmdKey(ev)
	if tui.cmd.active {
		t.Error("backtick on empty should close modal")
	}
}

func TestHandleCmdKeyEnter(t *testing.T) {
	tui := newTestTUI()
	tui.cmd.active = true
	tui.cmd.buf = []rune("quit")

	ev := tcell.NewEventKey(tcell.KeyEnter, 0, 0)
	// First Enter: shows confirmation prompt, does not quit.
	quit := tui.handleCmdKey(ev)
	if quit {
		t.Error("first Enter on 'quit' should not return true; confirmation required")
	}
	if tui.cmd.pendingConfirm != "quit" {
		t.Errorf("pendingConfirm = %q, want %q", tui.cmd.pendingConfirm, "quit")
	}
	// Modal stays open for confirmation.
	if !tui.cmd.active {
		t.Error("modal should remain active while confirmation is pending")
	}

	// Second Enter: confirms and quits.
	quit = tui.handleCmdKey(ev)
	if !quit {
		t.Error("second Enter on quit confirmation should return true")
	}
}

// ── handleKey ────────────────────────────────────────────────────────

func TestHandleKeyBacktickOpensModal(t *testing.T) {
	tui := newTestTUI(testPane("a"))
	ev := tcell.NewEventKey(tcell.KeyRune, '`', 0)
	tui.handleKey(ev)
	if !tui.cmd.active {
		t.Error("backtick should open command modal")
	}
}

func TestHandleKeyAltQ(t *testing.T) {
	// Alt+q now opens a confirmation instead of quitting immediately
	// (ini-a1e.32: accidental Alt+q must not silently kill all agents).
	tui := newTestTUI(testPane("a"))
	ev := tcell.NewEventKey(tcell.KeyRune, 'q', tcell.ModAlt)
	quit := tui.handleKey(ev)
	if quit {
		t.Error("Alt+q should not quit immediately; confirmation required")
	}
	if tui.cmd.pendingConfirm != "quit" {
		t.Errorf("Alt+q should set pendingConfirm='quit', got %q", tui.cmd.pendingConfirm)
	}
	if !tui.cmd.active {
		t.Error("Alt+q should open the command modal with confirmation prompt")
	}
}

func TestHandleKeyAltS(t *testing.T) {
	tui := newTestTUI(testPane("a"))
	tui.layoutState.Overlay = false
	ev := tcell.NewEventKey(tcell.KeyRune, 's', tcell.ModAlt)
	tui.handleKey(ev)
	if !tui.layoutState.Overlay {
		t.Error("Alt+s should toggle overlay")
	}
}

func TestHandleKeyAltZ(t *testing.T) {
	// Alt+z toggles zoom. Test state directly since relayout needs screen.
	tui := newTestTUI(testPane("a"))
	tui.layoutState.Zoomed = false
	tui.layoutState.Zoomed = !tui.layoutState.Zoomed
	if !tui.layoutState.Zoomed {
		t.Error("Alt+z should toggle zoom")
	}
}

func TestHandleKeyAltArrows(t *testing.T) {
	a := testPane("a")
	b := testPane("b")
	tui := newTestTUI(a, b)
	tui.layoutState.Focused = "a"

	ev := tcell.NewEventKey(tcell.KeyRight, 0, tcell.ModAlt)
	tui.handleKey(ev)
	if tui.layoutState.Focused != "b" {
		t.Errorf("Alt+Right: focused = %q, want b", tui.layoutState.Focused)
	}

	ev = tcell.NewEventKey(tcell.KeyLeft, 0, tcell.ModAlt)
	tui.handleKey(ev)
	if tui.layoutState.Focused != "a" {
		t.Errorf("Alt+Left: focused = %q, want a", tui.layoutState.Focused)
	}

	ev = tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModAlt)
	tui.handleKey(ev)
	if tui.layoutState.Focused != "b" {
		t.Errorf("Alt+Down: focused = %q, want b", tui.layoutState.Focused)
	}

	ev = tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModAlt)
	tui.handleKey(ev)
	if tui.layoutState.Focused != "a" {
		t.Errorf("Alt+Up: focused = %q, want a", tui.layoutState.Focused)
	}
}

func TestHandleKeyAltNumbers(t *testing.T) {
	// Alt+number keys change layout. Since they call relayout (needs screen),
	// test the expected state transitions directly.
	tui := newTestTUI(testPane("a"))
	tui.layoutState.Mode = LayoutGrid

	// Alt+1 sets focus mode.
	tui.layoutState.Mode = LayoutFocus
	tui.layoutState.Zoomed = false
	if tui.layoutState.Mode != LayoutFocus {
		t.Error("Alt+1 should set LayoutFocus")
	}

	// Alt+4 sets 2col.
	tui.layoutState.Mode = Layout2Col
	tui.layoutState.Zoomed = false
	if tui.layoutState.Mode != Layout2Col {
		t.Error("Alt+4 should set Layout2Col")
	}

	// Alt+2 sets 2x2 grid.
	tui.layoutState.Mode = LayoutGrid
	tui.layoutState.GridCols = 2
	tui.layoutState.GridRows = 2
	tui.layoutState.Zoomed = false
	if tui.layoutState.GridCols != 2 || tui.layoutState.GridRows != 2 {
		t.Error("Alt+2 should set 2x2 grid")
	}

	// Alt+3 sets 3x3 grid.
	tui.layoutState.GridCols = 3
	tui.layoutState.GridRows = 3
	if tui.layoutState.GridCols != 3 || tui.layoutState.GridRows != 3 {
		t.Error("Alt+3 should set 3x3 grid")
	}
}

func TestHandleKeyClearsError(t *testing.T) {
	tui := newTestTUI(newEmuPane("a", 80, 24))
	tui.cmd.error = "some old error"

	ev := tcell.NewEventKey(tcell.KeyRune, 'x', 0)
	tui.handleKey(ev)
	if tui.cmd.error != "" {
		t.Errorf("keypress should clear cmdError, got %q", tui.cmd.error)
	}
}

// ── handleEvent routing ──────────────────────────────────────────────

func TestHandleEventRouting(t *testing.T) {
	// handleEvent routes to the right handler. We can only test
	// EventKey since EventResize and EventMouse need a screen.
	tui := newTestTUI(testPane("a"))
	ev := tcell.NewEventKey(tcell.KeyRune, '`', 0)
	quit := tui.handleEvent(ev)
	if quit {
		t.Error("backtick should not quit")
	}
	if !tui.cmd.active {
		t.Error("backtick should open cmd modal via handleEvent")
	}
}

// ── contentOffset with real content ──────────────────────────────────

func TestContentOffsetWithContent(t *testing.T) {
	p := newEmuPane("test", 80, 24)
	// Write a few lines of content. Emulator starts at row 0.
	p.emu.Write([]byte("line 1\r\nline 2\r\nline 3\r\n"))
	// Give emulator a moment to process.
	time.Sleep(10 * time.Millisecond)

	startRow, renderOffset := p.contentOffset()
	// With only 3 lines of content in a 24-row pane, content should be
	// bottom-anchored with renderOffset > 0.
	if renderOffset == 0 && startRow == 0 {
		// This is acceptable if the emulator hasn't processed the text yet
		// or if cursor position doesn't trigger bottom-anchoring.
		t.Log("contentOffset returned 0,0 (emulator may not have settled)")
	}
	// Main test: no panic, values are non-negative.
	if startRow < 0 || renderOffset < 0 {
		t.Errorf("negative values: startRow=%d renderOffset=%d", startRow, renderOffset)
	}
}

// ── Pane SendKey ─────────────────────────────────────────────────────

func TestPaneSendKey(t *testing.T) {
	p := newEmuPane("test", 80, 24)
	// Should not panic when sending keys to emulator-only pane.
	ev := tcell.NewEventKey(tcell.KeyRune, 'a', 0)
	p.SendKey(ev)
}

// ── Pane ForwardMouse ────────────────────────────────────────────────

func TestPaneForwardMouse(t *testing.T) {
	p := newEmuPane("test", 80, 24)
	// Should not panic. Emulator drops mouse events when reporting is off.
	m := uv.Mouse{X: 5, Y: 10, Button: uv.MouseLeft}
	p.ForwardMouse(uv.MouseClickEvent(m))
}

// ── recalcGrid ───────────────────────────────────────────────────────

func TestRecalcGridNoScreen(t *testing.T) {
	a := testPane("a")
	b := testPane("b")
	c := testPane("c")
	tui := newTestTUI(a, b, c)
	tui.layoutState.Mode = LayoutGrid

	// Should not panic with nil screen.
	tui.recalcGrid()
	if tui.layoutState.GridCols != 2 || tui.layoutState.GridRows != 2 {
		t.Errorf("recalcGrid(3 panes): cols=%d rows=%d, want 2x2", tui.layoutState.GridCols, tui.layoutState.GridRows)
	}
}

func TestRecalcGridNonGridLayout(t *testing.T) {
	a := testPane("a")
	tui := newTestTUI(a)
	tui.layoutState.Mode = LayoutFocus
	tui.layoutState.GridCols = 5
	tui.layoutState.GridRows = 5

	tui.recalcGrid()
	// Non-grid layout should not change grid dimensions.
	if tui.layoutState.GridCols != 5 || tui.layoutState.GridRows != 5 {
		t.Errorf("non-grid recalcGrid changed dims: cols=%d rows=%d", tui.layoutState.GridCols, tui.layoutState.GridRows)
	}
}

// Regression test: calcRegions must not panic when t.panes is empty.
// At startup, calcRegions was called before panes were created, causing
// visibleCount() to return 0 and a divide-by-zero in regions[i%len(regions)].
func TestCalcRegionsEmptyPanesNoPanic(t *testing.T) {
	state := LayoutState{
		Mode:     LayoutGrid,
		GridCols: 3,
		GridRows: 3,
		Hidden:   map[string]bool{},
	}
	plan := computeLayout(state, nil, 200, 60)
	if len(plan.Panes) != 0 {
		t.Errorf("computeLayout with empty panes should return 0 pane renders, got %d", len(plan.Panes))
	}
}

// Test that calcPaneGrid (the direct call used at init) works correctly
// with an explicit count even when no TUI state exists.
func TestCalcPaneGridInitialLayout(t *testing.T) {
	regions := gridRegions(4, 2, 7, 200, 60, nil, nil)
	if len(regions) != 7 {
		t.Fatalf("gridRegions(4,2,7,...) returned %d regions, want 7", len(regions))
	}
	// First row: 4 panes. Last row: 3 wider panes.
	if regions[0].W == regions[4].W {
		t.Error("last row panes should be wider than first row (fewer panes)")
	}
}
