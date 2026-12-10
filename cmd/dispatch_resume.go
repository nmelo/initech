package cmd

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/nmelo/initech/internal/tui"
)

// resumeDispatchDelay is how long start, restart and add --bead wait for the
// agent to come up before sending its resume line. A variable so tests do
// not wait on the clock.
var resumeDispatchDelay = 3 * time.Second

// dispatchResume sends the resume line after start, restart or add --bead
// and reports it exactly as initech send reports a send (ini-rwci): the
// send's own line on out; delivered, steered, queued, held, deferred and
// unchecked pass; a message initech could not confirm, or one refused, fails
// the command after the agent has started.
func dispatchResume(out io.Writer, sockPath, agent, text string) error {
	time.Sleep(resumeDispatchDelay)
	call := func(req tui.IPCRequest) (*tui.IPCResponse, error) { return ipcCallSocket(sockPath, req) }
	_, err := deliverRequestVia(out, call, tui.IPCRequest{Action: "send", Target: agent, Text: text, Enter: true})
	var unconfirmed *unconfirmedSendError
	if err != nil && !errors.As(err, &unconfirmed) {
		return fmt.Errorf("could not dispatch the bead to %s: %w", agent, err)
	}
	return err
}
