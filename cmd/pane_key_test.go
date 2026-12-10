package cmd

import (
	"testing"

	"github.com/nmelo/initech/internal/tui"
)

// ini-x8qm: the CLI carries the pane key from its environment in the request
// body, and sends none when there is none.
func TestPaneKey_TheCLISendsTheKeyInTheBody(t *testing.T) {
	t.Setenv(tui.PaneKeyEnv, "k-eng1")
	if got := withPaneKey(tui.IPCRequest{Action: "strip"}); got.PaneKey != "k-eng1" {
		t.Errorf("pane key %q, want the environment's", got.PaneKey)
	}
	t.Setenv(tui.PaneKeyEnv, "")
	if got := withPaneKey(tui.IPCRequest{Action: "strip"}); got.PaneKey != "" {
		t.Errorf("no key in the environment sent %q", got.PaneKey)
	}
}
