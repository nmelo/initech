package tui

import (
	"fmt"
	"net"
	"strings"
	"testing"
)

// ini-lzbu, super's ask: a keystroke request, printed or logged, and every
// reply and error, never carries the pane key it came with. Redacted at the
// source (IPCRequest's String), not by clearing a test's environment.

const lzbuSecret = "lzbu0000secretkey0000fixture"

func TestKeystrokeRequest_NeverPrintsItsPaneKey(t *testing.T) {
	req := IPCRequest{Action: "keystroke", Target: "eng3", Keys: []string{"enter"}, PaneKey: lzbuSecret}
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, v := range []any{req, &req, []IPCRequest{req}} {
			out := fmt.Sprintf(f, v)
			if strings.Contains(out, lzbuSecret) {
				t.Errorf("%s of %T printed the key: %s", f, v, out)
			}
			// The positive twin: the rest of the request still prints.
			if !strings.Contains(out, "eng3") {
				t.Errorf("%s of %T lost the target: %s", f, v, out)
			}
		}
	}
	if req.PaneKey != lzbuSecret {
		t.Error("printing changed the request")
	}
}

// The handler's log lines and its reply carry no key: a refused caller and
// a delivered key, each with a key on the request.
func TestKeystrokeHandler_LogsAndRepliesCarryNoPaneKey(t *testing.T) {
	logs := captureLogs(t)
	p, _, _ := dndPane(t, "a")
	tu := newTestTUI(p)
	for _, who := range []func(net.Conn, IPCRequest) (string, error){
		func(net.Conn, IPCRequest) (string, error) { return "", fmt.Errorf("not inside one of its panes") },
		keystrokeAsNamed,
	} {
		tu.keystrokeIdentify = who
		r := dndCall(t, func(c net.Conn) {
			dispatchIPC(tu, c, IPCRequest{Action: "keystroke", Target: "a", Keys: []string{"ctrl-c"}, PaneKey: lzbuSecret}, nil)
		})
		if strings.Contains(fmt.Sprint(r), lzbuSecret) || strings.Contains(r.Error, lzbuSecret) {
			t.Errorf("the reply carries the key: %+v", r)
		}
	}
	out := logs.String()
	if !strings.Contains(out, "keystroke") {
		t.Fatalf("no keystroke line was logged: %s", out)
	}
	if strings.Contains(out, lzbuSecret) {
		t.Errorf("the log carries the key:\n%s", out)
	}
}
