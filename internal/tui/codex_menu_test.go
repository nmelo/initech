package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// ini-pera: a menu Codex draws in place of its input box, and a quotation of
// one. testdata/codex_dialogs holds whole screens of a real seat of Codex
// 0.177.3 with their colours, at 120, 80 and 40 columns; the folder is made up.

func codexDialogScreen(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/codex_dialogs/" + name + ".ansi")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(raw), "\n")
}

// codexShowing is an idle Codex seat of cols by 40 with screen drawn on it.
func codexShowing(t *testing.T, cols int, screen string) *Pane {
	t.Helper()
	p := newEmuPane("eng1", cols, 40)
	t.Cleanup(func() { p.emu.Close() })
	p.agentType = config.AgentTypeCodex
	codexDraws(p, screen)
	return p
}

func codexDraws(p *Pane, screen string) {
	p.emu.Write([]byte("\x1b[0m\x1b[2J\x1b[H" + strings.ReplaceAll(screen, "\n", "\r\n") + "\x1b[0m"))
	p.markFrameChanged()
}

// codexSays is what the window, status and the app say of p after a tick.
func codexSays(t *testing.T, p *Pane) (state ActivityState, banner, draft, toApp string) {
	t.Helper()
	was, _, _ := p.WaitingInput()
	orig, at := paneClock, time.Now()
	defer func() { paneClock = orig }()
	paneClock = func() time.Time { return at }
	p.refreshTier2WaitingState()
	first, _, _ := p.WaitingInput()
	at = at.Add(codexUnreadAfter)
	p.refreshTier2WaitingState()
	p.updateActivity()
	if last, _, _ := p.WaitingInput(); first && !was && !last {
		t.Error("a wait that was none, for a tick")
	}
	tu := newTestTUI(p)
	got := draftList(t, tu, true)["eng1"]
	texts, _ := askTexts(t, tu, "")
	toApp = "none"
	if d := texts["eng1"].Draft; d != nil {
		toApp = *d
	}
	draft = string(got["draft"])
	if draft == "" {
		draft = "none"
	}
	return p.Activity(), strings.Trim(string(got["banner"]), `"`), strings.Trim(draft, `"`), toApp
}

func TestCodexMenu_ARealScreenReadsAsWhatItIs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cols   int
		state  ActivityState
		banner string
		draft  string
		dialog string
	}{
		{"hooks_w120", 120, StateWaitingInput, bannerTrust, "none", codexHooksReview},
		{"hooks_w80", 80, StateWaitingInput, bannerTrust, "none", codexHooksReview},
		{"hooks_w40", 40, StateWaitingInput, bannerTrust, "none", codexHooksReview},
		{"hooks_second_w120", 120, StateWaitingInput, bannerTrust, "none", codexHooksReview},
		// The list behind "Review hooks": the chosen row has no number.
		{"review_w120", 120, StateWaitingInput, bannerTrust, "none", codexHooksReview},
		{"review_w80", 80, StateWaitingInput, bannerTrust, "none", codexHooksReview},
		{"review_w40", 40, StateWaitingInput, bannerTrust, "none", codexHooksReview},
		{"approval_w120", 120, StateWaitingInput, bannerPermission, "none", codexApproval},
		{"approval_w80", 80, StateWaitingInput, bannerPermission, "none", codexApproval},
		{"approval_w40", 40, StateWaitingInput, bannerPermission, "none", codexApproval},
		{"trust_w120", 120, StateWaitingInput, bannerTrust, "none", agentFolderTrust},
		// An approval quoted in the task and in the reply to it.
		{"quoted_w120", 120, StateIdle, bannerNone, "", ""},
		{"quoted_w80", 80, StateIdle, bannerNone, "", ""},
		{"quoted_w40", 40, StateIdle, bannerNone, "", ""},
		{"refused", 120, StateIdle, bannerNone, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := codexShowing(t, tc.cols, codexDialogScreen(t, tc.name))
			state, banner, draft, toApp := codexSays(t, p)
			if state != tc.state || banner != tc.banner || draft != tc.draft || toApp != tc.draft {
				t.Errorf("state %v, banner %q, draft %q, to the app %q; want %v, %q, %q", state, banner, draft, toApp, tc.state, tc.banner, tc.draft)
			}
			if f := p.readAgentFrame(); f.dialogName != tc.dialog || f.dialog != (tc.dialog != "") {
				t.Errorf("dialog %v %q, want %q", f.dialog, f.dialogName, tc.dialog)
			}
		})
	}
}

// menuOf is a menu in place of the input box, width columns wide: the option
// picked is a block in the style pick.
func menuOf(width, picked int, title, keys, pick string, options ...string) string {
	rows := []string{cellRow(0, width, "", overlayFill, ""), cellRow(0, width, "", overlayFill, "  "+title), cellRow(0, width, "", overlayFill, "")}
	for i, option := range options {
		fill, cursor := overlayFill, "  "
		if pick == reversed {
			fill = plainCell
		}
		if i+1 == picked {
			fill, cursor = pick, "› "
		}
		for _, line := range strings.Split(option, "\n") {
			rows = append(rows, cellRow(0, width, "", fill, cursor+line))
			cursor = "     "
		}
	}
	return strings.Join(append(rows, cellRow(0, width, "", overlayFill, ""), "  "+keys), "\n")
}

// A menu is known by how it is painted, so one initech has no name for is a
// question too, and never a text someone typed.
func TestCodexMenu_OneWithoutANameIsAQuestion(t *testing.T) {
	options := []string{"1. Paint it green", "2. Paint the whole of it\ngreen and then red", "3. Leave it"}
	for _, cols := range []int{40, 80, 120} {
		for picked := 1; picked <= 3; picked++ {
			for name, pick := range map[string]string{"in colour": overlayPick, "without colours": reversed} {
				for _, keys := range []string{"enter confirm · esc skip it", "Press enter to paint", "words of another Codex"} {
					p := codexShowing(t, cols, "• Earlier reply\n\n"+menuOf(cols, picked, "Paint the shed?", keys, pick, options...))
					state, banner, draft, _ := codexSays(t, p)
					if state != StateWaitingInput || banner != bannerPicker || draft != "none" {
						t.Errorf("%d columns, option %d, %s, %q: state %v, banner %q, draft %q", cols, picked, name, keys, state, banner, draft)
					}
					if !p.codexQuestionOpen() {
						t.Errorf("%d columns, option %d, %s: counts as ready for a send", cols, picked, name)
					}
				}
			}
		}
	}
}

// A real menu under a quotation of one is the menu, and a quoted one above a
// box is none, whoever quotes it and whatever stands in the box.
func TestCodexMenu_AQuotationIsNone(t *testing.T) {
	quote := "Hooks need review\n\n› 1. Review hooks\n  2. Trust all and continue\n\n  enter confirm · esc skip"
	task := func(s string) string {
		var rows []string
		for _, r := range strings.Split("\n"+s+"\n", "\n") {
			rows = append(rows, cellRow(0, 80, "", turnFill, r))
		}
		return strings.Join(rows, "\n")
	}
	box := func(s string) string {
		var rows []string
		for _, r := range strings.Split("\n"+s+"\n", "\n") {
			rows = append(rows, cellRow(0, 80, "", overlayFill, r))
		}
		return strings.Join(rows, "\n") + "\n  main · 3% used\n  ? for shortcuts"
	}
	menu := menuOf(80, 1, "Hooks need review", "enter confirm · esc skip", overlayPick, "1. Review hooks", "2. Trust all and continue")
	for name, tc := range map[string]struct {
		screen, banner, draft string
		state                 ActivityState
	}{
		"in a task":                {task(quote) + "\n\n• Done.\n\n" + box("› Ask Codex to do anything"), bannerNone, "", StateIdle},
		"in a reply":               {"• " + quote + "\n\n" + box("› Ask Codex to do anything"), bannerNone, "", StateIdle},
		"above a text in the box":  {"• " + quote + "\n\n" + box("› half a thought"), bannerNone, "half a thought", StateIdle},
		"a numbered text":          {"• Done.\n\n" + box("› 1. buy plums\n  2. bake"), bannerNone, `1. buy plums\n2. bake`, StateIdle},
		"above the real one":       {"• " + quote + "\n\n" + menu, bannerTrust, "none", StateWaitingInput},
		"in a task, the real one":  {task(quote) + "\n\n" + menu, bannerTrust, "none", StateWaitingInput},
		"the real one's own words": {menu, bannerTrust, "none", StateWaitingInput},
	} {
		t.Run(name, func(t *testing.T) {
			p := codexShowing(t, 80, tc.screen)
			if state, banner, draft, _ := codexSays(t, p); state != tc.state || banner != tc.banner || draft != tc.draft {
				t.Errorf("state %v, banner %q, draft %q; want %v, %q, %q", state, banner, draft, tc.state, tc.banner, tc.draft)
			}
		})
	}
}

// A text in the box that ends with a menu's key row is that text, also in a tile
// too low for the status rows; as a message of ours it goes in.
func TestCodexMenu_ATextInTheBoxThatEndsLikeOne(t *testing.T) {
	const text = "1. mend the fence\n\nenter confirm · esc skip"
	box := func(cols int) string {
		rows := []string{cellRow(0, cols, "", overlayFill, "")}
		for i, r := range strings.Split(text, "\n") {
			rows = append(rows, cellRow(0, cols, "", overlayFill, strings.TrimRight(map[bool]string{true: "› ", false: "  "}[i == 0]+r, " ")))
		}
		return strings.Join(append(rows, cellRow(0, cols, "", overlayFill, "")), "\n")
	}
	p := codexShowing(t, 80, "• Done.\n\n"+box(80))
	if state, banner, draft, _ := codexSays(t, p); state != StateIdle || banner != bannerNone || draft != strings.ReplaceAll(text, "\n", `\n`) {
		t.Errorf("state %v, banner %q, draft %q", state, banner, draft)
	}
	sendBubble(t, func(t *testing.T) {
		_, p, f := agentCaptureRig(t, "codex", codexOver())
		f.shows = "• Earlier reply\n\n" + box(220)
		f.after = codexOver("› 1. mend the fence", "", "  enter confirm · esc skip", "", "• Working (0s • esc to interrupt)")
		if v := p.SendTextVerdictFrom(text, true, sendOrigin{From: "owner"}); v.Outcome != DeliveryDelivered || f.enters.Load() != 1 {
			t.Errorf("answer %+v, %d Enters", v, f.enters.Load())
		}
	})
}

// A user's turn is painted like the box. Above an approval whose chosen row does
// not start in the first column it is the lowest "› " row, and is no box: the
// approval's key row stands, and nothing is typed or entered.
func TestCodexMenu_AUsersTurnIsNoBoxOverAnApproval(t *testing.T) {
	screen := func(cols int) string {
		rows := []string{cellRow(0, cols, "", turnFill, ""), cellRow(0, cols, "", turnFill, "› Mend the fence"), cellRow(0, cols, "", turnFill, ""), "",
			cellRow(0, cols, "", overlayFill, "  Would you like to run the following command?"), cellRow(0, cols, "", overlayFill, "  $ touch new.txt"),
			cellRow(0, cols, "", overlayPick, "  › 1. Yes, proceed (y)"), cellRow(0, cols, "", overlayFill, "    2. No (esc)"), "",
			"  Press enter to confirm or esc to cancel"}
		return strings.Join(rows, "\n")
	}
	p := codexShowing(t, 80, screen(80))
	if state, banner, draft, _ := codexSays(t, p); state != StateWaitingInput || banner != bannerPermission || draft != "none" {
		t.Errorf("state %v, banner %q, draft %q", state, banner, draft)
	}
	sendBubble(t, func(t *testing.T) {
		_, p, f := agentCaptureRig(t, "codex", screen(220))
		v := p.SendTextVerdictFrom("Paint the gate", true, sendOrigin{From: "owner"})
		if v.Outcome != DeliveryHeld || !strings.Contains(v.Reason, "("+codexApproval+")") || typedInto(f) != "" || f.enters.Load() != 0 {
			t.Errorf("answer %+v, typed %q, %d Enters", v, typedInto(f), f.enters.Load())
		}
	})
}

// In a tile that shows only part of a menu, what is there of its paint counts.
func TestCodexMenu_InALowTile(t *testing.T) {
	// No name, no known words: the paint alone tells.
	menu := strings.Split(menuOf(80, 2, "Paint the shed?", "words of another Codex", overlayPick, "1. Paint it green", "2. Paint it red", "3. Leave it"), "\n")
	for name, rows := range map[string][]string{
		"from the cursor on":  menu[4:],
		"down to the cursor":  menu[1:5],
		"the cursor's middle": menu[3:6],
	} {
		p := newEmuPane("eng1", 80, len(rows))
		defer p.emu.Close()
		p.agentType = config.AgentTypeCodex
		codexDraws(p, strings.Join(rows, "\n"))
		if state, _, draft, _ := codexSays(t, p); state != StateWaitingInput || draft != "none" {
			t.Errorf("%s: state %v, draft %q", name, state, draft)
		}
	}
}

// A box right under a turn has another fill above it, and that alone makes no
// menu of it: with the status under it, and in a tile that ends there.
func TestCodexMenu_ABoxRightUnderATurnIsNone(t *testing.T) {
	turn, box := cellRow(0, 80, "", turnFill, "› Mend the fence"), cellRow(0, 80, "", overlayFill, "› half a thought")
	p := codexShowing(t, 80, strings.Join([]string{turn, box, "  main · 3% used", "  ? for shortcuts"}, "\n"))
	if state, banner, draft, _ := codexSays(t, p); state != StateIdle || banner != bannerNone || draft != "half a thought" {
		t.Errorf("state %v, banner %q, draft %q", state, banner, draft)
	}
	low := newEmuPane("eng1", 80, 2)
	defer low.emu.Close()
	low.agentType = config.AgentTypeCodex
	codexDraws(low, turn+"\n"+box)
	if f := low.readAgentFrame(); f.dialog {
		t.Errorf("in a tile of two rows it is a dialog: %+v", f)
	}
}

// A key row is whole rows from their start, wrapped or not. A sentence that ends
// with its words is none.
func TestCodexMenu_TheKeyRowIsWhole(t *testing.T) {
	const keys = "enter confirm · esc skip"
	for text, want := range map[string]bool{
		"  3. Go on\n\n  " + keys:                     true,
		"  3. Go on\n\n  enter confirm ·\n  esc skip": true,
		"  3. Go on\n  " + keys:                       true,
		"  3. Go on\n\n  then " + keys:                false,
		"  3. Go on\n\n  " + keys + " it":             false,
		"  " + keys + "\n\n  main":                    false,
		"":                                            false,
	} {
		if got := codexEndsWith(strings.Split(text, "\n"), keys); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

// A working seat whose timer a narrow pane cuts, and a shape not yet settled,
// quote a question without a wait, not even for a tick. A shape that settles as
// a question is one.
func TestCodexMenu_AQuoteInAFrameThatIsNotSettled(t *testing.T) {
	const quote = "• Hooks need review\n\n  › 1. Review hooks\n    2. Trust all\n\n    enter confirm · esc skip"
	p := codexShowing(t, 40, quote+"\n\n• Mending the fence and painting the g…\n\n"+codexBoxRows)
	if f := p.readAgentFrame(); !f.codexCut {
		t.Fatalf("the timer is not read as cut: %+v", f)
	}
	codexSays(t, p)
	if waiting, _, _ := p.WaitingInput(); waiting {
		t.Error("a cut timer under a quotation reads as a wait")
	}
	sendBubble(t, func(t *testing.T) {
		p := newEmuPane("eng1", 80, 40)
		defer p.emu.Close()
		p.agentType = config.AgentTypeCodex
		codexDraws(p, quote+"\n\n"+codexBoxRows)
		waits := func(when string, want bool) {
			t.Helper()
			p.refreshTier2WaitingState()
			if got, _, _ := p.WaitingInput(); got != want {
				t.Errorf("%s: waiting %v", when, got)
			}
		}
		p.cursorHidden.Store(true)
		waits("in the first look", false)
		p.cursorHidden.Store(false)
		waits("once the box is drawn", false)
		p.cursorHidden.Store(true)
		waits("hidden again", false)
		time.Sleep(overlayHiddenFor) // the bubble's clock
		waits("and hidden for good", true)
		p.cursorHidden.Store(false)
		waits("answered", false)
	})
}

// Codex's own help asks nothing: the seat is at a dialog and does not call the
// operator. Its update question does.
func TestCodexMenu_TheHelpCallsNobody(t *testing.T) {
	for file, want := range map[string]bool{"qa3-codex-shortcuts": false, "local-codex-update-menu": true} {
		p := codexShowing(t, 220, agentCapture(t, file))
		if state, _, _, _ := codexSays(t, p); state != StateWaitingInput {
			t.Errorf("%s: state %v", file, state)
		}
		if got, _, _ := p.WaitingInput(); got != want {
			t.Errorf("%s: calls the operator %v, want %v", file, got, want)
		}
	}
}

// The wait ends with the menu, and a screen the reader cannot tell keeps it: a
// false wait is better than a key into a question.
func TestCodexMenu_TheWaitFollowsTheReader(t *testing.T) {
	p := codexShowing(t, 120, codexDialogScreen(t, "hooks_w120"))
	for _, s := range []struct {
		name, screen string
		state        ActivityState
	}{
		{"the menu", codexDialogScreen(t, "hooks_w120"), StateWaitingInput},
		{"it is answered", codexDialogScreen(t, "refused"), StateIdle},
		{"an older Codex's, which the reader does not know", strings.Join(codexTrustDialog, "\n"), StateWaitingInput},
		{"a quotation", codexDialogScreen(t, "quoted_w120"), StateIdle},
	} {
		codexDraws(p, s.screen)
		if state, _, _, _ := codexSays(t, p); state != s.state {
			t.Errorf("%s: %v, want %v", s.name, state, s.state)
		}
	}
}

// The words of a screen the reader cannot tell count after two seconds on end, and
// a look that reads the box starts them anew.
func TestCodexMenu_TheWordsWaitTwoSeconds(t *testing.T) {
	orig, at := paneClock, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t.Cleanup(func() { paneClock = orig })
	paneClock = func() time.Time { return at }
	unknown, box := strings.Join(codexTrustDialog, "\n"), codexOver()
	p := codexShowing(t, 80, box)
	for i, s := range []struct {
		later  time.Duration
		screen string
		want   bool
	}{
		{0, unknown, false},
		{codexUnreadAfter - time.Millisecond, unknown, false},
		{time.Millisecond, box, false},
		{time.Second, unknown, false},
		{codexUnreadAfter - time.Millisecond, unknown, false},
		{time.Millisecond, unknown, true},
		{time.Millisecond, box, false},
	} {
		at = at.Add(s.later)
		codexDraws(p, s.screen)
		p.refreshTier2WaitingState()
		if got, _, _ := p.WaitingInput(); got != s.want {
			t.Errorf("look %d: waiting %v, want %v", i+1, got, s.want)
		}
	}
}

// Nothing is typed into the hooks menu, the sender hears its name, and no agent
// may answer it.
func TestCodexMenu_HoldsAMessageAndRefusesAnAgentsKey(t *testing.T) {
	for _, name := range []string{"hooks_w80", "hooks_w40", "hooks_second_w120", "review_w80", "approval_w40"} {
		sendBubble(t, func(t *testing.T) {
			_, p, f := agentCaptureRig(t, "codex", codexDialogScreen(t, name))
			v := p.SendTextVerdictFrom("Mend the fence", true, sendOrigin{From: "owner"})
			want := "(" + codexHooksReview + ")"
			if name == "approval_w40" {
				want = "(" + codexApproval + ")"
			}
			if v.Outcome != DeliveryHeld || !strings.Contains(v.Reason, want) || typedInto(f) != "" {
				t.Errorf("%s: answer %+v, typed %q", name, v, typedInto(f))
			}
			r := keystrokeClassify(p)
			if r.kind != kindDialog || (r.why == keystrokeAgentHooksReason) != (name != "approval_w40") {
				t.Errorf("%s: for a key the screen is %s, %q", name, r.kind, r.why)
			}
		})
	}
}
