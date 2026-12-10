package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/tui"
)

// ini-rwci AC7: start, restart and add with --bead, and clear, report the
// message they send as initech send does. An unconfirmed message fails the
// command with send's line; held, deferred and delivered pass. Before, the
// first three printed "Dispatched" over any OK reply.
func TestAC7_CommandsThatSendReportTheMessageLikeSend(t *testing.T) {
	skipWindows(t)
	old := resumeDispatchDelay
	resumeDispatchDelay = 0
	t.Cleanup(func() { resumeDispatchDelay = old })
	reset := func() { startBead, restartBead, addBead = "", "", "" }
	t.Cleanup(reset)

	for _, c := range []struct {
		name string
		args []string
	}{
		{"start", []string{"start", "eng1", "--bead", "ini-x"}},
		{"restart", []string{"restart", "eng1", "--bead", "ini-x"}},
		{"add", []string{"add", "eng1", "--bead", "ini-x"}},
		{"clear", []string{"clear", "eng1"}},
	} {
		for _, v := range []struct {
			name string
			send tui.IPCResponse
			fail bool
			line string
		}{
			{"unconfirmed", tui.IPCResponse{OK: true, Delivery: tui.DeliveryUnconfirmed, Data: "may or may not have arrived"}, true, "could not confirm delivery to eng1: may or may not have arrived"},
			{"held", tui.IPCResponse{OK: true, Delivery: tui.DeliveryHeld, Data: "held: eng1 is in do-not-disturb"}, false, "held: eng1 is in do-not-disturb"},
			{"deferred", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDeferred, Data: "deferred"}, false, "deferred"},
			{"delivered", tui.IPCResponse{OK: true, Delivery: tui.DeliveryDelivered}, false, ""},
		} {
			t.Run(c.name+"/"+v.name, func(t *testing.T) {
				reset()
				sock := i35wActionIPC(t, map[string]tui.IPCResponse{
					"start": {OK: true}, "restart": {OK: true}, "add": {OK: true}, "send": v.send,
				})
				t.Setenv("INITECH_SOCKET", sock)
				out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
				rootCmd.SetOut(out)
				rootCmd.SetErr(errOut)
				rootCmd.SetArgs(c.args)
				err := rootCmd.Execute()
				rootCmd.SetArgs(nil)
				all := out.String() + errOut.String()
				// What a user sees (qa2): the one line, never the usage block
				// and never the error printed a second time.
				if strings.Contains(all, "Usage:") || strings.Contains(all, "Error:") {
					t.Errorf("the output holds the usage block or a second error line:\n%s", all)
				}
				if v.fail {
					// The line is the error itself, or printed before it (clear).
					if err == nil || !strings.Contains(err.Error()+all, v.line) {
						t.Fatalf("err = %v, want a failure with %q; output %q", err, v.line, all)
					}
					return
				}
				if err != nil {
					t.Fatalf("err = %v; output %q", err, all)
				}
				if !strings.Contains(all, v.line) {
					t.Errorf("output %q, want %q", all, v.line)
				}
			})
		}
	}
}
