package tui

import (
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/config"
)

// ini-k5he: what status and the app say of a Codex seat at a question. The one
// Codex draws over its input box shows in the cells alone, so each read of the
// screen notes it for itself: a read that used what another had noted would be
// one draw behind.
func TestCodexQuestion_StatusAndAppReadItInTheSameLook(t *testing.T) {
	typed := strings.Replace(codexOver(), "› Ask Codex to do anything", "› half a thought", 1)
	over := strings.Replace(codexOver(goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick)...), "› Ask Codex to do anything", "› half a thought", 1)
	quoted := strings.Replace(codexOver("Resume paused goal?", "", "› 1. Resume goal", "  2. Leave paused", "", "  enter select · esc back"), "› Ask Codex to do anything", "› half a thought", 1)
	tool := "› Say plum\n\n• Calling demo.repeat_word\n\n" + codexToolRows
	const text = `"half a thought"`
	steps := []struct{ name, screen, banner, draft string }{
		{"a text in the box", typed, bannerNone, text},
		{"a question over it", over, bannerPicker, ""},
		{"it goes", typed, bannerNone, text},
		{"it comes again", over, bannerPicker, ""},
		{"it is quoted in a reply", quoted, bannerNone, text},
		{"a tool asks to run", tool, bannerPermission, ""},
		{"it is answered", typed, bannerNone, text},
	}
	for _, way := range []string{"the list", "the app's question"} {
		t.Run(way, func(t *testing.T) {
			p := newEmuPane("eng1", 100, 40)
			defer p.emu.Close()
			p.agentType = config.AgentTypeCodex
			tu := newTestTUI(p)
			mark := ""
			for _, s := range steps {
				p.emu.Write([]byte("\x1b[2J\x1b[H"))
				lvxwPaint(p, strings.Split(s.screen, "\n"))
				p.markFrameChanged()
				if way == "the list" {
					got := draftList(t, tu, true)["eng1"]
					if string(got["draft"]) != s.draft || string(got["banner"]) != `"`+s.banner+`"` {
						t.Errorf("%s: banner %s, draft %s; want %s, %s", s.name, got["banner"], got["draft"], s.banner, s.draft)
					}
					continue
				}
				var answer map[string]PaneText
				answer, mark = askTexts(t, tu, mark)
				now, changed := answer["eng1"]
				switch draft := now.Draft; {
				case !changed:
					t.Errorf("%s: no change told", s.name)
				case s.draft == "" && draft != nil:
					t.Errorf("%s: the text under it is told: %q", s.name, *draft)
				case s.draft != "" && (draft == nil || `"`+*draft+`"` != s.draft):
					t.Errorf("%s: draft %v, want %s", s.name, draft, s.draft)
				}
			}
		})
	}
}

// Until it is clear whether a shape like a question is one, the box below it is
// not read: a person's text and the question's own words cannot be told apart.
func TestCodexQuestion_AnUnsettledShapeGivesNoText(t *testing.T) {
	p := newEmuPane("eng1", 100, 40)
	defer p.emu.Close()
	p.agentType = config.AgentTypeCodex
	lvxwPaint(p, strings.Split(strings.Replace(codexOver("    Resume paused goal?", "  › 1. Resume goal", "    2. Leave paused", "    enter select · esc back"), "› Ask Codex to do anything", "› half a thought", 1), "\n"))
	for _, hidden := range []bool{true, false} {
		p.cursorHidden.Store(hidden)
		got := draftList(t, newTestTUI(p), true)["eng1"]
		if want := map[bool]string{true: "", false: `"half a thought"`}[hidden]; string(got["draft"]) != want {
			t.Errorf("cursor hidden %v: draft %s, want %s", hidden, got["draft"], want)
		}
	}
}
