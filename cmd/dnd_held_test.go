package cmd

import (
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/tui"
)

// zq8fRun runs initech dnd list or clear inside agent's pane against a window that
// answers resp, with every dnd flag as at a fresh start.
func zq8fRun(t *testing.T, agent string, resp tui.IPCResponse, args ...string) (stdout, stderr string, err error, got []tui.IPCRequest) {
	t.Helper()
	reset := func() {
		dndThrough = ""
		for _, f := range []string{"agent", "for", "until-off", "through"} {
			dndCmd.Flags().Lookup(f).Changed = false
		}
	}
	reset()
	t.Cleanup(reset)
	return x432cRunAs(t, agent, resp, append([]string{"dnd"}, args...)...)
}

func TestDNDHeld_WhatTheCommandAsks(t *testing.T) {
	for _, tc := range []struct {
		args         []string
		action, text string
		items        string
	}{
		{[]string{"list"}, "dnd_list", "", ""},
		{[]string{"clear", "R1", "R2"}, "dnd_clear", "", "R1,R2"},
		{[]string{"clear", "--through", "R3"}, "dnd_clear", "through", "R3"},
	} {
		stdout, _, err, got := zq8fRun(t, "eng2", tui.IPCResponse{OK: true, Data: "the window's words"}, tc.args...)
		if err != nil || stdout != "the window's words\n" || len(got) != 1 {
			t.Fatalf("%v: %q, %v, %+v", tc.args, stdout, err, got)
		}
		if r := got[0]; r.Action != tc.action || r.Text != tc.text || strings.Join(r.Items, ",") != tc.items || r.Target != "eng2" || r.From != "eng2" {
			t.Errorf("%v asks %+v", tc.args, r)
		}
	}
}

func TestDNDHeld_WhatTheCommandRefusesByItself(t *testing.T) {
	const name = "name what to clear: --through <receipt>, or receipts from initech dnd list"
	for _, tc := range []struct {
		agent, want string
		args        []string
	}{
		{"eng2", name, []string{"clear"}},
		{"eng2", name, []string{"clear", "R1", "--through", "R2"}},
		{"eng2", name, []string{"clear", "--through", ""}},
		{"eng2", "--agent goes with dnd on and off only", []string{"list", "--agent", "eng1"}},
		{"eng2", "--agent goes with dnd on and off only", []string{"clear", "R1", "--agent", "eng1"}},
		{"eng2", "--for goes with dnd on", []string{"clear", "R1", "--for", "3m"}},
		{"eng2", "--until-off goes with dnd on", []string{"list", "--until-off"}},
		{"eng2", "--through goes with dnd clear", []string{"list", "--through", "R1"}},
		{"eng2", "--through goes with dnd clear", []string{"off", "--through", "R1"}},
		{"eng2", `dnd list takes no more words, not "all"`, []string{"list", "all"}},
		{"eng2", `dnd off takes no more words, not "R1"`, []string{"off", "R1"}},
		{"", "dnd list works on your own pane: run it inside one (INITECH_AGENT is not set)", []string{"list"}},
	} {
		_, _, err, got := zq8fRun(t, tc.agent, tui.IPCResponse{OK: true}, tc.args...)
		if err == nil || err.Error() != tc.want || v69Exit(err) != 1 || len(got) != 0 {
			t.Errorf("%v: %v (exit %d), asked %+v, want %q", tc.args, err, v69Exit(err), got, tc.want)
		}
	}
}

// The window's refusal is exit 1, an older window exit 2 with what a restart does.
func TestDNDHeld_ExitStatus(t *testing.T) {
	stdout, _, err, _ := zq8fRun(t, "eng2", tui.IPCResponse{Error: "nothing cleared: no message R1 is held for eng2"}, "clear", "R1")
	if v69Exit(err) != 1 || err.Error() != "nothing cleared: no message R1 is held for eng2" || stdout != "" {
		t.Errorf("refused: %v, exit %d, %q", err, v69Exit(err), stdout)
	}
	for _, args := range [][]string{{"list"}, {"clear", "R1"}} {
		_, _, err, _ := zq8fRun(t, "eng2", tui.IPCResponse{Error: `unknown action "dnd_list"`}, args...)
		if v69Exit(err) != 2 || err.Error() != "older initech running; it knows dnd list and clear after a restart, and a restart types what is held" {
			t.Errorf("%v beside an older window: %v, exit %d", args, err, v69Exit(err))
		}
	}
}

// More than the 256 KB any other answer may have.
func TestDNDHeld_ALongListIsPrintedWhole(t *testing.T) {
	long := strings.Repeat("<Mend the fence>\n", 60000) + "To clear these 60000: x"
	stdout, _, err, _ := zq8fRun(t, "eng2", tui.IPCResponse{OK: true, Data: long}, "list")
	if err != nil || stdout != long+"\n" {
		t.Fatalf("%d of %d bytes, %v", len(stdout), len(long), err)
	}
}

func TestDNDHeld_ADevBuildDoesNotClearInALiveSession(t *testing.T) {
	if !deliveryEffectActions[tui.ActionDNDClear] || deliveryEffectActions[tui.ActionDNDList] {
		t.Fatal("clear changes a live session, list does not")
	}
}

func TestDNDHeld_TheHelpSaysWhatTheSenderLearns(t *testing.T) {
	for _, want := range []string{"The sender hears nothing: you clear by receipts from the list", "A restart of initech ends do-not-disturb and types what is still held", "500 messages or 1 MiB"} {
		if !strings.Contains(strings.Join(strings.Fields(dndCmd.Long), " "), want) {
			t.Errorf("the help does not say %q", want)
		}
	}
}
