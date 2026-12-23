package cmd

import (
	"bytes"
	"errors"
	"io"
	"strings"

	"github.com/nmelo/initech/internal/appserve"
	"github.com/nmelo/initech/internal/tui"
)

// The app service types into panes through the commands' own code: initech
// keystroke's for a key, against the rig's socket, as the operator. The
// verdict and the words are what the command decided and printed, captured,
// never rebuilt; the dev-build guard applies, since the call is
// ipcCallSocket's.

// errNoCall is the caller a refusal check runs with: a key outside the table
// is refused before any call, so reaching it is a defect.
var errNoCall = errors.New("app-serve: a key check reached the TUI")

func noCall(tui.IPCRequest) (*tui.IPCResponse, error) { return nil, errNoCall }

// rigCaller is the IPC round trip to one rig's TUI.
func rigCaller(r appserve.Rig) ipcCaller {
	return func(req tui.IPCRequest) (*tui.IPCResponse, error) { return ipcCallSocket(r.Socket, req) }
}

// KeyRefusal is initech keystroke's own refusal line for a key outside its
// table, and false; "" and true for a key it takes. Nothing is called.
func (b *appBackend) KeyRefusal(pane, key string) (string, bool) {
	if tui.OperatorKeystroke([]string{key}) {
		return "", true
	}
	err := keystrokeVia(io.Discard, noCall, pane, "", []string{key}, false, tui.OperatorSender)
	if err == nil {
		err = errNoCall // the command took a key its table lacks: say so, never guess its line
	}
	return err.Error(), false
}

// Key presses key in pane of rig r as initech keystroke does, as the
// operator: delivered with the line it prints, or not delivered with the
// line it fails with.
func (b *appBackend) Key(r appserve.Rig, pane, key string) appserve.Typed {
	var out bytes.Buffer
	if err := keystrokeVia(&out, rigCaller(r), pane, "", []string{key}, false, tui.OperatorSender); err != nil {
		return appserve.Typed{Verdict: tui.DeliveryNotDelivered, Words: err.Error()}
	}
	return appserve.Typed{Verdict: tui.DeliveryDelivered, Words: strings.TrimRight(out.String(), "\n")}
}

// Send types text into pane of rig r as initech send does, as the operator:
// the verdict the TUI reached and the line the command prints for it (its
// error's words when it fails). An older TUI's deferral, which carries no
// verdict word, reads deferred, as the command reads it.
func (b *appBackend) Send(r appserve.Rig, pane, text string, enter bool) appserve.Typed {
	var out bytes.Buffer
	verdict, err := deliverTextVia(&out, rigCaller(r), pane, "", text, enter, false, tui.OperatorSender)
	if err != nil {
		if verdict == "" {
			verdict = tui.DeliveryNotDelivered
		}
		return appserve.Typed{Verdict: verdict, Words: err.Error()}
	}
	if verdict == "" {
		verdict = tui.DeliveryDeferred
	}
	return appserve.Typed{Verdict: appVerdict(verdict), Words: strings.TrimRight(out.String(), "\n")}
}

// appVerdict is a send's verdict in the words the app knows. It shows any other
// as a question, though the agent did take these two: a message steered into a
// running task has arrived, and one in the agent's own queue goes in by itself.
func appVerdict(v string) string {
	switch v {
	case tui.DeliverySteered:
		return tui.DeliveryDelivered
	case tui.DeliveryQueued:
		return tui.DeliveryHeld
	}
	return v
}
