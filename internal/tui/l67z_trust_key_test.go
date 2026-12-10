package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// ini-l67z: an agent's key never answers the folder trust prompt of an
// Antigravity (agy) or Codex seat. The prompt is read by the seat's own frame
// reader, from real captures (agy 1.5.28 at three widths and with the cursor
// moved to No, agy 1.5.11 with no footer, Codex 0.170), whole, cut short and
// narrowed. The operator's key behaves as before.

var l67zAgents = []sendOrigin{{From: "super"}, {From: "super", Urgent: true}, {From: "eng1"}}

// l67zKeys is every key initech keystroke takes.
var l67zKeys = []string{"enter", "esc", "ctrl-c", "y", "n"}

// l67zFixture is a capture under testdata/agent_send.
func l67zFixture(t *testing.T, name string) []string {
	t.Helper()
	return lvxwFixture(t, "agent_send/"+name+".txt")
}

// l67zUpTo is rows through the first row containing want (the capture cut
// short at its bottom).
func l67zUpTo(t *testing.T, rows []string, want string) []string {
	t.Helper()
	i := slices.IndexFunc(rows, func(r string) bool { return strings.Contains(r, want) })
	if i < 0 {
		t.Fatalf("no row contains %q", want)
	}
	return rows[:i+1]
}

// l67zFrom is rows from the first row containing want (the capture cut short
// at its top, as in a short pane).
func l67zFrom(t *testing.T, rows []string, want string) []string {
	t.Helper()
	i := slices.IndexFunc(rows, func(r string) bool { return strings.Contains(r, want) })
	if i < 0 {
		t.Fatalf("no row contains %q", want)
	}
	return rows[i:]
}

type l67zShape struct {
	name string
	rows []string
}

// l67zAgyShapes is every agy trust prompt the guard must see.
func l67zAgyShapes(t *testing.T) []l67zShape {
	w60 := l67zFixture(t, "local-agy-1528-trust-w60")
	return []l67zShape{
		{"1528-w100", l67zFixture(t, "local-agy-1528-trust-w100")},
		{"1528-w60", w60},
		{"1528-w33 (narrowed)", l67zFixture(t, "local-agy-1528-trust-w33")},
		{"1528-cursor-on-no", l67zFixture(t, "local-agy-1528-trust-cursor-no-w60")},
		{"1511-no-footer", l67zFixture(t, "local-agy-1511-trust")},
		{"cut: top gone", l67zFrom(t, w60, "Yes, I trust this folder")},
		{"cut: footer gone", l67zUpTo(t, w60, "No, exit")},
		{"cut: options gone", l67zUpTo(t, w60, "Do you trust the contents")},
		{"cut: only the options", l67zUpTo(t, l67zFrom(t, w60, "Yes, I trust this folder"), "No, exit")},
	}
}

// l67zCodexShapes is every Codex trust prompt the guard must see.
func l67zCodexShapes(t *testing.T) []l67zShape {
	whole := l67zFixture(t, "local-codex-0170-folder-dialog")
	return []l67zShape{
		{"0170", whole},
		{"cut: footer gone", l67zUpTo(t, whole, "2. Back to Agent Command Center")},
	}
}

// l67zAt is a live pane of the given seat showing rows, and what reaches its
// PTY.
func l67zAt(t *testing.T, seat string, rows []string) (*Pane, func() string) {
	t.Helper()
	p, _, typed := dndPane(t, "a")
	switch seat {
	case "agy":
		p.agentType = config.AgentTypeGeneric
		p.cfg.Command = []string{"agy"}
	case "codex":
		p.agentType = config.AgentTypeCodex
	default:
		t.Fatalf("seat %q", seat)
	}
	r0q14Paint(t, p, rows)
	return p, typed
}

// AC2: every key from an agent, super and super --urgent included, is
// refused on every agy shape, one line, nothing typed.
func TestTrustKeyAgy_AnAgentsKeyIsRefusedOnEveryShape(t *testing.T) {
	for _, s := range l67zAgyShapes(t) {
		for _, key := range l67zKeys {
			for _, o := range l67zAgents {
				t.Run(s.name+"/"+key+"/"+o.From, func(t *testing.T) {
					p, typed := l67zAt(t, "agy", s.rows)
					r0q14Refused(t, p, typed, key, o, keystrokeAgentTrustReason)
				})
			}
		}
	}
}

// The scope add: the same on Codex's folder trust prompt.
func TestTrustKeyCodex_AnAgentsKeyIsRefusedOnEveryShape(t *testing.T) {
	for _, s := range l67zCodexShapes(t) {
		for _, key := range l67zKeys {
			for _, o := range l67zAgents {
				t.Run(s.name+"/"+key+"/"+o.From, func(t *testing.T) {
					p, typed := l67zAt(t, "codex", s.rows)
					r0q14Refused(t, p, typed, key, o, keystrokeAgentTrustReason)
				})
			}
		}
	}
}

// AC2: down and a digit, keys initech keystroke takes since ini-lzbu, are
// refused at agy's trust prompt like any other agent key, nothing typed.
func TestTrustKeyAgy_DownAndDigitsAreRefusedAtThePrompt(t *testing.T) {
	for _, key := range []string{"down", "1", "2"} {
		p, typed := l67zAt(t, "agy", l67zFixture(t, "local-agy-1528-trust-w100"))
		r0q14Refused(t, p, typed, key, sendOrigin{From: "super"}, keystrokeAgentTrustReason)
	}
}

// AC3: the operator's key on the same prompts goes in, as before.
func TestTrustKeyAgyCodex_TheOperatorsKeyGoesIn(t *testing.T) {
	for _, s := range l67zAgyShapes(t) {
		t.Run("agy/"+s.name, func(t *testing.T) {
			p, typed := l67zAt(t, "agy", s.rows)
			r0q14Delivered(t, p, typed, "enter", r0q14Operator)
		})
	}
	for _, s := range l67zCodexShapes(t) {
		t.Run("codex/"+s.name, func(t *testing.T) {
			p, typed := l67zAt(t, "codex", s.rows)
			r0q14Delivered(t, p, typed, "enter", r0q14Operator)
		})
	}
}

// AC4 of the bead's "every other screen": a seat at its plain prompt is read
// as its input box, and so is one whose transcript, above the box, quotes
// the trust prompt; never as the prompt. Since ini-lzbu (the CTO's ruling)
// an agent's Enter on a plain box goes in only on a send's own untaken
// text, so on these empty boxes it is refused with the empty-box words,
// which name the box, not the prompt.
func TestTrustKeyAgyCodex_AnAgentsKeyOutsideThePromptIsJudgedOnTheBox(t *testing.T) {
	agyIdle := l67zFixture(t, "local-agy-1512-w40-idle")
	box := slices.IndexFunc(agyIdle, agyRule)
	agyQuoted := slices.Concat(agyIdle[:box], []string{
		"Do you trust the contents of this project?",
		"> Yes, I trust this folder",
		"  No, exit",
		"  ↑/↓ Navigate · enter Confirm",
	}, agyIdle[box:])
	codexIdle := l67zFixture(t, "local-codex-0170-idle")
	prompt := slices.IndexFunc(codexIdle, func(r string) bool { return strings.HasPrefix(r, "›") })
	codexQuoted := slices.Concat(codexIdle[:prompt], []string{
		"› 1. Trust and continue",
		"  2. Back to Agent Command Center",
		"",
	}, codexIdle[prompt:])
	for _, c := range []struct {
		seat, name string
		rows       []string
	}{
		{"agy", "idle", agyIdle},
		{"agy", "transcript quotes the prompt", agyQuoted},
		{"codex", "idle", codexIdle},
		{"codex", "transcript quotes the prompt", codexQuoted},
	} {
		t.Run(c.seat+"/"+c.name, func(t *testing.T) {
			p, typed := l67zAt(t, c.seat, c.rows)
			r0q14Refused(t, p, typed, "enter", sendOrigin{From: "super"}, p.name+"'s input box is empty; Enter there would submit nothing an agent sent")
		})
	}
}

// AC4 (lead1's L3): an agy or Codex screen that cannot be read is refused
// for an agent, never read as "no dialog"; the operator's key keeps the
// existing path.
func TestTrustKeyAgyCodex_AnUnreadableScreenIsRefusedForAnAgent(t *testing.T) {
	old := keystrokeScreenBudget
	keystrokeScreenBudget = time.Millisecond
	t.Cleanup(func() { keystrokeScreenBudget = old })
	for _, seat := range []string{"agy", "codex"} {
		t.Run(seat, func(t *testing.T) {
			p, typed := l67zAt(t, seat, l67zFixture(t, "local-agy-1512-w40-idle"))
			p.renderMu.Lock()
			v := keystrokePane(p, "enter", sendOrigin{From: "super"})
			p.renderMu.Unlock()
			if want := keystrokeUnreadReason("a"); v.Outcome != DeliveryNotDelivered || v.Reason != want {
				t.Errorf("%q (%s), want not delivered: %s", v.Outcome, v.Reason, want)
			}
			if got := r0q9Typed(typed, ""); got != "" {
				t.Errorf("the PTY got %q, want nothing", got)
			}
			p.renderMu.Lock()
			v = keystrokePane(p, "enter", r0q14Operator)
			p.renderMu.Unlock()
			if v.Outcome != DeliveryDelivered {
				t.Errorf("operator: %q (%s), want delivered as before", v.Outcome, v.Reason)
			}
		})
	}
}

// The seat's own reader names the prompt, whole and cut short, so a send is
// held there too (the send path reads the same frame).
func TestTrustKeyAgyCodex_TheSeatsReaderNamesThePrompt(t *testing.T) {
	for _, s := range l67zAgyShapes(t) {
		if f := agyReader.read(s.rows); !f.dialog || f.dialogName != agentFolderTrust {
			t.Errorf("agy %s: dialog=%v %q, want %q", s.name, f.dialog, f.dialogName, agentFolderTrust)
		}
	}
	for _, s := range l67zCodexShapes(t) {
		if f := codexReader.read(s.rows); !f.dialog || f.dialogName != agentFolderTrust {
			t.Errorf("codex %s: dialog=%v %q, want %q", s.name, f.dialog, f.dialogName, agentFolderTrust)
		}
	}
}
