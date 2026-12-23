package tui

import (
	"strings"
	"testing"
)

// Codex asks before it runs an MCP server's tool, in place of the input box.
// Made-up names in the shape of Codex 0.177.3.
const codexToolRows = `  Allow the demo MCP server to run tool "repeat_word"?

  word: plum

  › 1. Allow                   Run the tool and continue
    2. Allow for this session  Run the tool and remember this choice
    3. Cancel                  Cancel this tool call

  enter to submit | esc to cancel`

func TestCodexToolQuestion_HoldsTheMessageAndIsNamed(t *testing.T) {
	const turn = "› Say plum\n\n• Calling demo.repeat_word\n\n"
	for name, tc := range map[string]struct{ screen, want string }{
		"below an earlier turn": {turn + codexToolRows, "at a dialog (tool approval)"},
		"key row wrapped":       {turn + strings.Replace(codexToolRows, " | esc to cancel", " |\n  esc to cancel", 1), "at a dialog (tool approval)"},
		"another question":      {turn + strings.Replace(codexToolRows, "MCP server to run tool", "helper to paint", 1), "at a dialog, 0 ahead, nothing typed"},
	} {
		t.Run(name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				_, p, f := agentCaptureRig(t, "codex", tc.screen)
				v := p.SendTextVerdictFrom("Mend the fence", true, sendOrigin{From: "owner"})
				if v.Outcome != DeliveryHeld || !strings.Contains(v.Reason, tc.want) || typedInto(f) != "" {
					t.Fatalf("answer %+v, typed %q", v, typedInto(f))
				}
			})
		})
	}
}

// A reply that quotes the question stands above a live box.
func TestCodexToolQuestion_AQuotationHoldsNothing(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, f := overlayRig(t, codexOver(strings.Split(codexToolRows, "\n")...), "Mend the fence")
		v := p.SendTextVerdictFrom("Mend the fence", true, sendOrigin{From: "owner"})
		if v.Outcome != DeliveryDelivered || f.enters.Load() != 1 {
			t.Fatalf("answer %+v, %d Enters", v, f.enters.Load())
		}
	})
}
