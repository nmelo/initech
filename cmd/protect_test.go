package cmd

import (
	"errors"
	"testing"

	"github.com/nmelo/initech/internal/tui"
)

func protectRun(t *testing.T, resp tui.IPCResponse, args ...string) (string, error, []tui.IPCRequest) {
	t.Helper()
	reset := func() { protectOffFlag = false; protectCmd.Flags().Lookup("off").Changed = false }
	reset()
	t.Cleanup(reset)
	stdout, _, err, got := x432cRunAs(t, "eng2", resp, append([]string{"protect"}, args...)...)
	return stdout, err, got
}

func TestProtect_WhatTheCommandAsks(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want tui.IPCRequest
	}{
		{nil, tui.IPCRequest{Action: "protect_list"}},
		{[]string{"eng1"}, tui.IPCRequest{Action: "protect", Target: "eng1"}},
		{[]string{"eng1", "--off"}, tui.IPCRequest{Action: "protect", Target: "eng1", Text: "off"}},
		{[]string{"workbench:eng1"}, tui.IPCRequest{Action: "protect", Host: "workbench", Target: "eng1"}},
	} {
		out, err, got := protectRun(t, tui.IPCResponse{OK: true, Data: "the window's words"}, tc.args...)
		if err != nil || out != "the window's words\n" || len(got) != 1 {
			t.Fatalf("%v: %q, %v, %+v", tc.args, out, err, got)
		}
		if r := got[0]; r.Action != tc.want.Action || r.Target != tc.want.Target || r.Host != tc.want.Host || r.Text != tc.want.Text || r.From != "eng2" {
			t.Errorf("%v asks %+v", tc.args, r)
		}
	}
	if _, err, got := protectRun(t, tui.IPCResponse{OK: true}, "--off"); err == nil || len(got) != 0 {
		t.Errorf("--off without a name: %v, asked %+v", err, got)
	}
}

// Exit 2 beside an older window, 1 for a refusal.
func TestProtect_ExitCodes(t *testing.T) {
	_, err, _ := protectRun(t, tui.IPCResponse{Error: `unknown action "protect"`}, "eng1")
	var code exitCoder
	if !errors.As(err, &code) || code.ExitCode() != 2 || err.Error() != "older initech running; restart it for initech protect" {
		t.Errorf("older window: %v", err)
	}
	_, err, _ = protectRun(t, tui.IPCResponse{Error: `no agent named "eng99" in this session`}, "eng99")
	if err == nil || errors.As(err, &code) && code.ExitCode() != 1 || err.Error() != `no agent named "eng99" in this session` {
		t.Errorf("refusal: %v", err)
	}
}
