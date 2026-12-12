package tui

import (
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/config"
)

// A Claude screen is unreadable to OpenCode (exit 2). A generic pane
// without a reader remains unchecked (exit 0).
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

// qa2's F3: the CLI ends every could-not-confirm line with "peek the pane",
// so the reason never carries it (red at 2ea0cad: it said it twice).
func TestOpenCodeReason_LeavesThePeekToTheLine(t *testing.T) {
	if strings.Contains(openCodeUncheckedReason, "peek") {
		t.Errorf("the reason names the peek the CLI adds: %q", openCodeUncheckedReason)
	}
}
