package tui

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nmelo/initech/internal/config"
)

// Haiku on Claude Code 2.1.346, 48x18. The two fixtures keep just the
// box, before and after scrolling. Leave room for the transcript above it.
func draftPane(t *testing.T, name string) *Pane {
	t.Helper()
	p := newEmuPane(name, 48, 18)
	t.Cleanup(func() { p.emu.Close() })
	p.noteSessionUsage([]JournalEntry{{Version: "2.1.346"}})
	lvxwPaint(p, append([]string{""}, lvxwFixture(t, "haiku346_box_w48.txt")...))
	return p
}

func draftList(t *testing.T, host IPCHost, detail bool) map[string]map[string]json.RawMessage {
	t.Helper()
	conn := &dispatchConn{}
	dispatchIPC(host, conn, IPCRequest{Action: "list", Detail: detail}, nil)
	resp := decodeDispatchResponse(t, conn)
	if !resp.OK {
		t.Fatal(resp.Error)
	}
	return l6omByName(t, resp.Data)
}

func TestDraftList(t *testing.T) {
	logs := captureLogs(t)
	LogDebug("test", "draft-log-control")
	p := draftPane(t, "local")
	tu := newTestTUI(p)
	remote := NewRemotePane("away", "peer", nil, nil, 48, 18)
	defer remote.emu.Close()
	lvxwPaint(&Pane{emu: remote.emu}, append([]string{""}, lvxwFixture(t, "haiku346_box_w48.txt")...))
	tu.panes = append(tu.panes, remote)
	got := draftList(t, tu, true)
	if string(got["local"]["draft"]) != `"hello"` {
		t.Errorf("local draft = %s, want hello", got["local"]["draft"])
	}
	if _, ok := got["away"]["banner"]; !ok || got["away"]["draft"] != nil {
		t.Error("a mirrored screen should have banner detail but no draft")
	}
	if _, ok := draftList(t, tu, false)["local"]["draft"]; ok {
		t.Error("draft sent without detail")
	}
	if out := logs.String(); !strings.Contains(out, "draft-log-control") || strings.Contains(out, "hello") {
		t.Error("debug capture missing or draft logged")
	}
}

// Whole Haiku 2.1.346 screens. After submission the long text is
// still visible above the working box, which has already cleared.
func TestDraftClaudeScreens(t *testing.T) {
	for _, size := range []string{"49", "85"} {
		for _, tc := range []struct{ state, want string }{
			{"idle", `""`},
			{"short", `"Draft for review only."`},
			{"long", ""},
			{"working", `""`},
		} {
			name := "claude346/" + tc.state + "_w" + size + ".txt"
			t.Run(name, func(t *testing.T) {
				rows, width := hkxnRows(t, name)
				p := newEmuPane("one", width, len(rows))
				defer p.emu.Close()
				p.noteSessionUsage([]JournalEntry{{Version: "2.1.346"}})
				lvxwPaint(p, rows)
				got := draftList(t, newTestTUI(p), true)["one"]
				if got == nil || string(got["draft"]) != tc.want {
					t.Errorf("draft = %s, want %q (empty means unread)", got["draft"], tc.want)
				}
			})
		}
	}
}

func TestDraftAllEmpty(t *testing.T) {
	a, b := draftPane(t, "one"), draftPane(t, "two")
	b.noteSessionUsage([]JournalEntry{{Version: "2.1.326"}})
	for _, p := range []*Pane{a, b} {
		lvxwPaint(p, []string{"", strings.Repeat("─", 48), "❯", strings.Repeat("─", 48)})
	}
	got := draftList(t, newTestTUI(a, b), true)
	for _, name := range []string{"one", "two"} {
		if string(got[name]["draft"]) != `""` {
			t.Errorf("%s empty draft = %s, want empty string", name, got[name]["draft"])
		}
	}
}

func TestDraftUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Pane)
	}{
		{"stopped", func(p *Pane) { p.alive = false }},
		{"suspended", func(p *Pane) { p.SetSuspended(true) }},
		{"latched", func(p *Pane) { p.latchDialogOpen("waiting for input") }},
		{"generic", func(p *Pane) { p.agentType = config.AgentTypeGeneric }},
		{"opencode", func(p *Pane) { p.agentType = config.AgentTypeOpenCode }},
		{"unknownVersion", func(p *Pane) { p.resetSessionUsage() }},
		{"unmeasuredVersion", func(p *Pane) { p.noteSessionUsage([]JournalEntry{{Version: "2.1.347"}}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := draftPane(t, "one")
			tc.change(p)
			// The daemon does not put its dialog latch in PaneInfo.
			got := draftList(t, &Daemon{panes: []*Pane{p}}, true)
			if got["one"] == nil || got["one"]["draft"] != nil {
				t.Errorf("want pane with unread draft, got %s", got["one"]["draft"])
			}
		})
	}
}

// Paint real terminal cells. A second cell in a wide glyph takes up a
// column in the status line but contributes no space to the message.
func TestDraftWideCharacters(t *testing.T) {
	const cols = 48
	rule := strings.Repeat("─", cols)
	for _, agent := range []struct{ name, kind, prompt, footer string }{
		{"Claude", config.AgentTypeClaudeCode, "❯\u00a0", "  Haiku 5.5 │ 日A │ 19%"},
		{"Codex", config.AgentTypeCodex, "› ", "  status"},
		{"agy", config.AgentTypeGeneric, "> ", "? for shortcuts"},
	} {
		for _, tc := range []struct{ name, want string }{
			{"mixed", "smile 🙂 and 日本 x"},
			{"double", "smile 🙂  and 日本  x"},
			{"wrapped", strings.Repeat("x", cols-4) + "日\nnext"},
		} {
			t.Run(agent.name+"/"+tc.name, func(t *testing.T) {
				p := newEmuPane("one", cols, 12)
				defer p.emu.Close()
				p.agentType = agent.kind
				if agent.kind == config.AgentTypeGeneric {
					p.cfg.Command = []string{"agy"}
				}
				p.noteSessionUsage([]JournalEntry{{Version: "2.1.346"}})
				box := agent.prompt + strings.ReplaceAll(tc.want, "\n", "\n  ")
				rows := append([]string{"", rule}, strings.Split(box, "\n")...)
				lvxwPaint(p, append(rows, rule, agent.footer))
				got := draftList(t, newTestTUI(p), true)["one"]
				want, _ := json.Marshal(tc.want)
				if string(got["draft"]) != string(want) {
					t.Errorf("draft = %s, want %s", got["draft"], want)
				}
				if agent.kind == config.AgentTypeClaudeCode {
					var account PaneAccount
					if err := json.Unmarshal(got["account"], &account); err != nil || account.User == nil ||
						*account.User != "日 A" || string(got["context_percent"]) != "19" || string(got["banner"]) != `"none"` {
						t.Errorf("column-based detail changed: %s", got)
					}
				}
			})
		}
	}
}

func TestDraftClaude(t *testing.T) {
	rule := strings.Repeat("─", 48)
	box := func(text string) []string {
		return append(append([]string{"", rule}, strings.Split("❯\u00a0"+text, "\n")...), rule)
	}
	for _, tc := range []struct {
		name string
		rows []string
		want string
	}{
		{"wrapped", box("  first  part\n  second\n\n    indented"), `"  first  part\nsecond\n\n  indented"`},
		{"blankFirst", box("\n  next"), `"\nnext"`},
		{"paste", box("[Pasted text #1 +5 lines]"), `"[Pasted text #1 +5 lines]"`},
		{"hint", box(queuedMessagesHint), `""`},
		{"numbered", box("1. Yes"), ""},
		{"modal", append(box("hello"), "Enter to confirm"), ""},
		{"banner", append(box("hello"), "❯ No, exit", "Yes, I trust this folder"), ""},
		{"dialog", lvxwFixture(t, "haiku310_write_prompt.txt"), ""},
		{"cut", []string{"", rule, "❯ hello"}, ""},
		{"footerDivider", append(box("hello"), rule), `"hello"`},
		{"footerPrompt", append(box("hello"), "  ❯ main │ Haiku"), `"hello"`},
		{"cutBelowHistory", append(box("history"), "", rule, "❯ current"), ""},
		{"namedCutBelowHistory", append(box("history"), "", "────── my-long-session ─", "❯ current"), ""},
		{"markedBelowHistory", append(box("history"), "", "─── ↑ 3 more ───────────", "  tail"), ""},
		{"space", []string{"", rule, "❯ hello", rule}, `"hello"`},
		{"scrolled", append([]string{""}, lvxwFixture(t, "haiku346_scrolled_box_w48.txt")...), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := draftPane(t, "one")
			lvxwPaint(p, tc.rows)
			got := draftList(t, newTestTUI(p), true)["one"]
			if got == nil || string(got["draft"]) != tc.want {
				t.Errorf("draft = %s, want %q (empty means unread)", got["draft"], tc.want)
			}
		})
	}
}

// Claude Code 2.1.346 clips its queued-message hint at column 32. Check
// the same frame through status, the maintenance tick and the delivery note.
func TestDraftClaudeHints(t *testing.T) {
	const clipped = "Press up to edit queued messa…"
	const real = "Press up to edit queued notes…"
	screen := strings.Join(lvxwFixture(t, "claude346/queued_w32.txt"), "\n")
	if strings.Count(screen, clipped) != 1 {
		t.Fatal("missing clipped hint in capture")
	}
	for _, tc := range []struct{ name, box, want string }{
		{"clipped", clipped, ""},
		{"ellipsis", real, real},
		{"continued", clipped + "\n  then save", clipped + "\nthen save"},
		{"wrapped", "Press up to edit queued\n  messages", ""},
		{"suggestion", `Try "explain this function in…`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := strings.Split(strings.Replace(screen, clipped, tc.box, 1), "\n")
			p := newEmuPane("one", 32, len(rows)+2)
			defer p.emu.Close()
			p.noteSessionUsage([]JournalEntry{{Version: "2.1.346"}})
			lvxwPaint(p, rows)
			p.observePendingInput(emuRowsBlocking(p.emu), 32)
			first, _, _ := strings.Cut(tc.want, "\n")
			if got := p.PendingInput(); got != first {
				t.Errorf("pending = %q, want %q", got, first)
			}
			note := ""
			if first != "" {
				note = LeftInBoxPrefix + strconv.Quote(first)
			}
			if got := leftInBoxNote(p); got != note {
				t.Errorf("note = %q, want %q", got, note)
			}
			got := draftList(t, newTestTUI(p), true)["one"]["draft"]
			want, _ := json.Marshal(tc.want)
			if string(got) != string(want) {
				t.Errorf("draft = %s, want %s", got, want)
			}
		})
	}
}

func TestDraftUnmarkedScroll(t *testing.T) {
	for _, tc := range []struct {
		file, version string
		width         int
	}{
		{"haiku310_narrow_long_box.txt", "2.1.310", 34},
		{"footer_corpus/haiku312_label_long_w32.txt", "2.1.312", 32},
		{"footer_corpus/haiku312_label_long_w40.txt", "2.1.312", 40},
	} {
		t.Run(filepath.Base(tc.file), func(t *testing.T) {
			rows := lvxwFixture(t, tc.file)
			p := newEmuPane("one", tc.width, len(rows)+2)
			defer p.emu.Close()
			lvxwPaint(p, rows)
			// These tails look like complete boxes, including their prompt.
			if _, ok := pendingInputText(emuRowsBlocking(p.emu), tc.width); !ok {
				t.Fatal("fixture did not show a tail")
			}
			p.noteSessionUsage([]JournalEntry{{Version: tc.version}})
			if got := draftList(t, newTestTUI(p), true)["one"]; got == nil || got["draft"] != nil {
				t.Errorf("expected pane without partial draft, got %s", got["draft"])
			}
		})
	}
}

// A short agy box can show the marker alone. The send reader reports
// draftHidden only when there is also a row to match below the marker.
func TestDraftAgyMarkerAlone(t *testing.T) {
	p := &Pane{agentType: config.AgentTypeGeneric}
	p.cfg.Command = []string{"agy"}
	rows := []string{"───────────────", "> ↑ 1 more line", "───────────────", "? for shortcuts"}
	if got := p.statusDraft(rows, 15); got != nil {
		t.Errorf("marker sent as draft: %q", *got)
	}
}

func TestDraftCodexRows(t *testing.T) {
	p := &Pane{agentType: config.AgentTypeCodex}
	rows := []string{"──────────────", "› first", "", "  next", "", "──────────────", "  custom status"}
	if got := p.statusDraft(rows, 14); got == nil || *got != "first\n\nnext\n" {
		t.Error("lost a displayed blank row from a complete Codex box")
	}
	rows = strings.Split(agentCapture(t, "codex-0177-scroll-2"), "\n")
	if got := p.statusDraft(rows, 38); got != nil {
		t.Error("read a scrolled Codex draft")
	}
}

func TestDraftAgentIndentation(t *testing.T) {
	for _, prompt := range []string{"›", ">"} {
		p := &Pane{agentType: config.AgentTypeCodex}
		if prompt == ">" {
			p.agentType = config.AgentTypeGeneric
			p.cfg.Command = []string{"agy"}
		}
		rows := []string{"───────────────", prompt + "   start", "      next", "───────────────", "? for shortcuts"}
		if got := p.statusDraft(rows, 15); got == nil || *got != "  start\n    next" {
			t.Errorf("lost indentation after %s prompt", prompt)
		}
	}
}

func TestDraftAgents(t *testing.T) {
	for _, tc := range []struct{ capture, want string }{
		{"local-codex-0170-w32-draft", `"fix tests"`},
		{"local-codex-0170-w26-idle", `""`},
		{"local-codex-0170-approval", ""},
		{"local-r6-agy-draft", `"Please remember the first marker.\nPlease remember the second marker."`},
		{"local-agy-1512-w33-idle", `""`},
		{"local-agy-1511-trust", ""},
		{"rig-agy-w48-scrolled-draft", ""},
	} {
		t.Run(tc.capture, func(t *testing.T) {
			rows := strings.Split(agentCapture(t, tc.capture), "\n")
			p := newEmuPane("one", 220, len(rows)+2)
			defer p.emu.Close()
			p.agentType = config.AgentTypeCodex
			if strings.Contains(tc.capture, "-agy") {
				p.agentType = config.AgentTypeGeneric
				p.cfg.Command = []string{"agy"}
			}
			lvxwPaint(p, rows)
			got := draftList(t, newTestTUI(p), true)["one"]
			if got == nil || string(got["draft"]) != tc.want {
				t.Errorf("draft = %s, want %q (empty means unread)", got["draft"], tc.want)
			}
		})
	}
}

// Check the layout independently of the version gate. The older captures
// still exercise box parsing, even though status withholds their drafts.
func checkDraftFooter(t *testing.T, file string, rows []string, width int) {
	t.Helper()
	first, _ := pendingInputText(rows, width)
	draft := claudeDraft(rows, width)
	if draft == nil {
		t.Errorf("%s: missed the input box", file)
		return
	}
	if line, _, _ := strings.Cut(*draft, "\n"); line != first {
		t.Errorf("%s: first row %q, pending input reads %q", file, line, first)
	}
}

func TestDraftScrolledCorpus(t *testing.T) {
	p := &Pane{claudeCodeVersion: "2.1.326"}
	for _, f := range hkxnFixtures {
		rows, width := hkxnRows(t, f.file)
		if got := p.statusDraft(rows, width); got != nil {
			t.Errorf("%s: returned the visible tail", f.file)
		}
	}
}

// The configured reader determines whether a box is present and what it
// holds. Across the captures status must agree, preserving row boundaries
// for text and withholding any box with rows hidden above it.
func TestDraftAgentCorpus(t *testing.T) {
	codexDraft := strings.Split(agentCapture(t, "local-codex-0170-w32-draft"), "\n")
	for _, pattern := range []string{"testdata/agent_send/*.txt", "testdata/codex/*/*.txt"} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: no captures (%v)", pattern, err)
		}
		for _, file := range files {
			t.Run(filepath.Base(file), func(t *testing.T) {
				rows := lvxwFixture(t, strings.TrimPrefix(filepath.ToSlash(file), "testdata/"))
				if strings.Contains(file, "-grok-") {
					// Grok reports context and banner but cannot identify
					// an unmarked partial draft. Exercise its list path.
					p := newEmuPane("one", 120, len(rows)+2)
					defer p.emu.Close()
					p.agentType = config.AgentTypeGeneric
					p.cfg.Command = []string{"grok"}
					lvxwPaint(p, rows)
					info := PaneInfo{Alive: true}
					fillPaneDetail(&info, p)
					if info.Draft != nil || info.Banner == "" {
						t.Error("expected Grok status without a draft")
					}
					return
				}
				p := &Pane{agentType: config.AgentTypeCodex}
				if strings.Contains(file, "-agy") {
					p.agentType = config.AgentTypeGeneric
					p.cfg.Command = []string{"agy"}
				}
				if strings.Contains(file, "-opencode-") {
					p.agentType = config.AgentTypeOpenCode
					// OpenCode can show a scrolled tail without a marker.
					// A Codex pane would also give nil on these rows, so
					// check the reader selection with a known Codex draft.
					if p.statusDraft(codexDraft, 32) != nil {
						t.Error("OpenCode pane exposed a Codex draft")
					}
					if p.statusDraft(rows, 0) != nil {
						t.Error("exposed an unverified OpenCode draft")
					}
					return
				}
				frame := p.agentReader().read(rows)
				got := p.statusDraft(rows, 0)
				if !frame.box || frame.dialog || frame.codexScrolled || frame.draftHidden > 0 {
					if got != nil {
						t.Error("read a missing or partial input box")
					}
					return
				}
				if got == nil {
					t.Fatal("complete box reported as unread")
				}
				if frame.draft == "" {
					if *got != "" {
						t.Errorf("empty box reported as %q", *got)
					}
				} else if !slices.Equal(strings.Split(*got, "\n"), frame.visibleRows) {
					t.Errorf("draft %q lost displayed rows %q", *got, frame.visibleRows)
				}
			})
		}
	}
}
