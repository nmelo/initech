package tui

import (
	"testing"

	"github.com/nmelo/initech/internal/config"
)

// ini-rwci, interim: initech cannot yet read an OpenCode box, so a send to an
// OpenCode pane answers unconfirmed (exit 1 at the CLI), never unchecked
// (exit 0, read as delivered). A generic pane with no reader stays unchecked.
func TestRawSend_OpenCodeIsUnconfirmed_GenericStaysUnchecked(t *testing.T) {
	for _, tc := range []struct {
		agentType string
		want      string
	}{
		{config.AgentTypeOpenCode, DeliveryUnconfirmed},
		{config.AgentTypeGeneric, DeliveryUnchecked},
	} {
		t.Run(tc.agentType, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: "hello", takes: func(int) bool { return true }}
				p, _ := pkinSendRig(t, f)
				p.agentType, p.noBracketedPaste = tc.agentType, true
				v := pkinSend(p, "hello")
				if v.Outcome != tc.want {
					t.Fatalf("verdict %+v, want %s", v, tc.want)
				}
				if tc.want == DeliveryUnconfirmed && v.Reason != openCodeUncheckedReason {
					t.Errorf("reason %q, want %q", v.Reason, openCodeUncheckedReason)
				}
			})
		})
	}
}
