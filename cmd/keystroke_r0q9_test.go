package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nmelo/initech/internal/tui"
)

// ini-r0q.9: initech keystroke [host:]<agent> <key>.

// Exercise the command's real error printer and exit path, including flag
// parsing, which happens before Cobra calls Args or RunE.
func TestKeystrokeExecuteRefusesOnce(t *testing.T) {
	f := &r0q9TUI{resp: tui.IPCResponse{Delivery: tui.DeliveryNotDelivered, Error: "the sending pane changed"}}
	startR0q9TUI(t, f)
	t.Setenv("INITECH_AGENT", "")
	prevRefresh := refreshStableCopy
	refreshStableCopy = func() {}
	t.Cleanup(func() { refreshStableCopy = prevRefresh })
	defer rootCmd.SetArgs(nil)
	defer rootCmd.SetOut(rootCmd.OutOrStdout())
	defer rootCmd.SetErr(rootCmd.ErrOrStderr())
	var exit int
	defer stubExitRoot(t, func(code int) { exit = code })()
	for _, keys := range [][]string{{"--unknown"}, {"--bad\nflag"}, {}, {"down", "bad\nkey"}, {"down", "enter"}} {
		var out bytes.Buffer
		exit = 0
		rootCmd.SetOut(&out)
		rootCmd.SetArgs(append([]string{"keystroke", "seat"}, keys...))
		restore, stderr := captureStderr(t)
		rootCmd.SetErr(os.Stderr)
		Execute()
		restore()
		if exit != 1 || out.Len() != 0 || strings.Count(stderr.String(), "\n") != 1 || !strings.HasSuffix(stderr.String(), "\n") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", keys, exit, out.String(), stderr.String())
		}
	}
	if reqs := f.got(); len(reqs) != 1 || strings.Join(reqs[0].Keys, ",") != "down,enter" {
		t.Fatal("only the valid sequence should reach the socket")
	}
}

// r0q9TUI is a fake TUI that answers every request with resp and records it.
type r0q9TUI struct {
	resp tui.IPCResponse
	mu   sync.Mutex
	reqs []tui.IPCRequest
}

func (f *r0q9TUI) got() []tui.IPCRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tui.IPCRequest(nil), f.reqs...)
}

func startR0q9TUI(t *testing.T, f *r0q9TUI) {
	t.Helper()
	skipWindows(t)
	sock := filepath.Join("/tmp", fmt.Sprintf("initech-r0q9-%d-%d.sock", os.Getpid(), fakeIPCCounter.Add(1)))
	os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close(); os.Remove(sock) })
	t.Setenv("INITECH_SOCKET", sock)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var req tui.IPCRequest
			_ = json.NewDecoder(conn).Decode(&req)
			f.mu.Lock()
			f.reqs = append(f.reqs, req)
			f.mu.Unlock()
			data, _ := json.Marshal(f.resp)
			conn.Write(append(data, '\n'))
			conn.Close()
		}
	}()
}

var r0q9Delivered = tui.IPCResponse{OK: true, Delivery: tui.DeliveryDelivered}

// AC1: the key goes on the wire as the keystroke action, named by the sender
// as a send is; delivered prints its line, exit 0.
func TestKeystroke_DeliveredPrintsItsLine(t *testing.T) {
	t.Setenv(tui.PaneKeyEnv, "")
	for _, key := range []string{"enter", "esc", "ctrl-c", "y", "n"} {
		f := &r0q9TUI{resp: r0q9Delivered}
		startR0q9TUI(t, f)
		t.Setenv("INITECH_AGENT", "")
		var out bytes.Buffer
		if err := keystrokeAgent(&out, "a", "", []string{key}, false); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if out.String() != "key "+key+" delivered to a\n" {
			t.Errorf("%s: printed %q", key, out.String())
		}
		r := f.got()
		// Older windows read just Text and require the operator stamp.
		// A current window still resolves the pane before using the stamp.
		if len(r) != 1 || r[0].Action != "keystroke" || r[0].Target != "a" || r[0].Text != key || len(r[0].Keys) != 0 || r[0].From != tui.OperatorSender || r[0].Urgent {
			t.Errorf("%s: requests %+v", key, r)
		}
	}
	// Several keys in one call, one line naming them all.
	f0 := &r0q9TUI{resp: r0q9Delivered}
	startR0q9TUI(t, f0)
	var many bytes.Buffer
	if err := keystrokeAgent(&many, "a", "", []string{"down", "down", "enter"}, false); err != nil || many.String() != "keys down, down, enter delivered to a\n" {
		t.Errorf("three keys: %v, printed %q", err, many.String())
	}
	if r := f0.got(); len(r) != 1 || r[0].Text != "" || r[0].From != tui.OutsideSender || strings.Join(r[0].Keys, ",") != "down,down,enter" {
		t.Errorf("three keys: requests %+v", r)
	}
	// From inside a pane the sender is that agent; --urgent rides along.
	f := &r0q9TUI{resp: r0q9Delivered}
	startR0q9TUI(t, f)
	t.Setenv("INITECH_AGENT", "super")
	if err := keystrokeAgent(&bytes.Buffer{}, "a", "peer", []string{"esc"}, true); err != nil {
		t.Fatal(err)
	}
	if r := f.got(); len(r) != 1 || r[0].From != "super" || !r[0].Urgent || r[0].Host != "peer" {
		t.Errorf("requests %+v", r)
	}
}

// AC4, AC5: an unknown or empty key is refused before anything reaches the
// TUI, exit 1.
func TestKeystroke_AnUnknownKeyNeverLeavesTheCLI(t *testing.T) {
	for _, key := range []string{"", "Enter", "f1", "ctrl-d"} {
		f := &r0q9TUI{resp: r0q9Delivered}
		startR0q9TUI(t, f)
		err := keystrokeAgent(&bytes.Buffer{}, "a", "", []string{key}, false)
		if v69Exit(err) != 1 || err == nil || err.Error() != "not delivered to a: "+tui.KeystrokeUnknownReason(key) {
			t.Errorf("key %q: exit %d, %v", key, v69Exit(err), err)
		}
		if r := f.got(); len(r) != 0 {
			t.Errorf("key %q reached the TUI: %+v", key, r)
		}
	}
}

// AC4: the TUI's refusal is the not-delivered line, exit 1; an older TUI
// says so.
func TestKeystroke_NotDeliveredIsExitOne(t *testing.T) {
	for reason, want := range map[string]string{
		`pane "zz" not found`:                    `not delivered to a: pane "zz" not found`,
		"a is suspended; a key does not wake it": "not delivered to a: a is suspended; a key does not wake it",
		`unknown action "keystroke"`:             "not delivered to a: older initech running; restart it for keystroke",
	} {
		f := &r0q9TUI{resp: tui.IPCResponse{Error: reason, Delivery: tui.DeliveryNotDelivered}}
		startR0q9TUI(t, f)
		var out bytes.Buffer
		err := keystrokeAgent(&out, "a", "", []string{"y"}, false)
		if v69Exit(err) != 1 || err == nil || err.Error() != want || out.Len() != 0 {
			t.Errorf("%q: exit %d, %v, printed %q", reason, v69Exit(err), err, out.String())
		}
	}
	// An OK with no delivered verdict is not called delivered.
	f := &r0q9TUI{resp: tui.IPCResponse{OK: true}}
	startR0q9TUI(t, f)
	if err := keystrokeAgent(&bytes.Buffer{}, "a", "", []string{"y"}, false); v69Exit(err) != 1 {
		t.Errorf("an OK with no verdict: exit %d, %v", v69Exit(err), err)
	}
}

// --urgent rides from the flag to the wire.
func TestKeystroke_TheUrgentFlagReachesTheWire(t *testing.T) {
	f := &r0q9TUI{resp: r0q9Delivered}
	startR0q9TUI(t, f)
	t.Setenv("INITECH_AGENT", "super")
	if err := keystrokeCmd.Flags().Set("urgent", "true"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { keystrokeCmd.Flags().Set("urgent", "false") })
	if err := runKeystroke(keystrokeCmd, []string{"a", "esc"}); err != nil {
		t.Fatal(err)
	}
	if r := f.got(); len(r) != 1 || !r[0].Urgent || r[0].From != "super" {
		t.Errorf("requests %+v, want urgent from super", r)
	}
}

// The command takes the agent and one to eight keys.
func TestKeystroke_TakesTheAgentAndUpToEightKeys(t *testing.T) {
	nine := []string{"a", "y", "y", "y", "y", "y", "y", "y", "y", "y"}
	if keystrokeCmd.Args(keystrokeCmd, []string{"a"}) == nil || keystrokeCmd.Args(keystrokeCmd, nine) == nil {
		t.Error("keystroke accepts no key, or nine")
	}
	if keystrokeCmd.Args(keystrokeCmd, []string{"a", "y"}) != nil || keystrokeCmd.Args(keystrokeCmd, nine[:9]) != nil {
		t.Error("keystroke refuses one key, or eight")
	}
}

// The pane key goes on the wire with the keys (the TUI's proof of the
// caller's pane); a request never names it in a line the CLI prints.
func TestKeystroke_ThePaneKeyGoesOnTheWire(t *testing.T) {
	f := &r0q9TUI{resp: tui.IPCResponse{Error: "refused", Delivery: tui.DeliveryNotDelivered}}
	startR0q9TUI(t, f)
	t.Setenv(tui.PaneKeyEnv, "k-fixture-eng1")
	var out bytes.Buffer
	err := keystrokeAgent(&out, "a", "", []string{"enter"}, false)
	if r := f.got(); len(r) != 1 || r[0].PaneKey != "k-fixture-eng1" {
		t.Fatalf("requests %+v", r)
	}
	if err == nil || strings.Contains(err.Error()+out.String(), "k-fixture-eng1") {
		t.Errorf("the key is in a printed line: %v %q", err, out.String())
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v", f.got(), f.got(), f.got()), "k-fixture-eng1") {
		t.Error("a printed request carries the key")
	}
}

func TestKeystrokeCLIHasNoOperatorClaim(t *testing.T) {
	for _, a := range []string{"", "@operator", "super"} {
		t.Setenv("INITECH_AGENT", a)
		if stampSender(tui.IPCRequest{Action: "keystroke"}).From == tui.OperatorSender {
			t.Errorf("CLI can claim operator from %q", a)
		}
	}
}
func TestKeystrokeCLIOneLineAndNoKeyInErrors(t *testing.T) {
	t.Setenv(tui.PaneKeyEnv, "fixture-redact-42")
	for _, target := range []string{"eng1", "bad\nforged"} {
		err := keystrokeVia(&bytes.Buffer{}, func(req tui.IPCRequest) (*tui.IPCResponse, error) {
			if target != "eng1" {
				t.Error("bad target left the CLI")
			}
			return &tui.IPCResponse{Error: "failure\n" + req.PaneKey}, nil
		}, target, "", []string{"enter"}, false, "")
		if err == nil || v69Exit(err) != 1 || strings.ContainsAny(err.Error(), "\r\n") || strings.Contains(err.Error(), "fixture-redact-42") {
			t.Error("bad refusal or secret disclosed")
		}
	}
}
