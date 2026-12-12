package tui

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const rmReason = "Dangerous rm operation on statically-unresolvable target: command substitution output"

const deleteAdvice = "Do not answer yes. Tell eng1 to rewrite the command so the folder it deletes is named exactly, or leave it for the operator."
const operatorAdvice = "Only the operator answers it in eng1's pane; or tell eng1 to rewrite the command."

func checkPromptAdvice(t *testing.T, line, want string) {
	t.Helper()
	if strings.Contains(line, "keystroke") || strings.Contains(line, " y ") || strings.Contains(line, " n ") {
		t.Errorf("notice advises a key: %q", line)
	}
	if !strings.HasSuffix(line, " "+want) {
		t.Errorf("notice %q, want ending %q", line, want)
	}
}

// Claude Code on Haiku at three widths, early and late in the countdown.
// Each screen is replayed as display text only. Nothing in it is executed.
type deletePromptCapture struct {
	file string
	cols int
	left string
}

func deletePromptCaptures() []deletePromptCapture {
	return []deletePromptCapture{
		{"haiku6if_prompt_rm_early_w100.txt", 100, "1:58"},
		{"haiku6if_prompt_rm_early_w80.txt", 80, "1:57"},
		{"haiku6if_prompt_rm_early_w32.txt", 32, "1:55"},
		{"haiku6if_prompt_rm_late_w100.txt", 100, "0:18"},
		{"haiku6if_prompt_rm_late_w80.txt", 80, "0:17"},
		{"haiku6if_prompt_rm_late_w32.txt", 32, "0:15"},
		{"haiku312_rm_guard_prompt_w80.txt", 80, "1:54"},
		{"haiku312_rm_guard_prompt_w32.txt", 32, "1:53"},
	}
}

func TestPromptNotice_EveryCaptureReadsRight(t *testing.T) {
	for _, c := range deletePromptCaptures() {
		t.Run(c.file, func(t *testing.T) {
			bp, ok := parseBlockingPrompt(lvxwFixture(t, c.file))
			want := blockingPrompt{Question: promptQuestion, Reason: rmReason, Left: c.left}
			if !ok || bp != want {
				t.Fatalf("read %v (%+v), want %+v", ok, bp, want)
			}
			checkPromptAdvice(t, promptNoticeText("eng1", bp), deleteAdvice)
		})
	}
	for _, file := range []string{
		// Blocked and gone.
		"footer_corpus/haiku6if_prompt_rm_after_w100.txt",
		"footer_corpus/haiku312_rm_guard_autodenied_w80.txt",
		// Dialogs with no countdown.
		"haiku316_trust_armed_w100.txt",
		"haiku316_trust_armed_w32.txt",
	} {
		t.Run(file, func(t *testing.T) {
			if bp, ok := parseBlockingPrompt(lvxwFixture(t, file)); ok {
				t.Fatalf("unexpected blocking prompt: %+v", bp)
			}
		})
	}
}

func TestPromptNotice_OnlyNamedDeletesWarnAgainstYes(t *testing.T) {
	// Only rm has a capture. The other three command forms are inferred,
	// so exercise the formatter with reason strings, not invented screens.
	for _, tc := range []struct{ reason, want string }{
		{"rsync --delete", deleteAdvice},
		{"rsync -a --delete src dst", deleteAdvice},
		{"find -delete", deleteAdvice},
		{"find . -type f -delete", deleteAdvice},
		{"git clean -fd", deleteAdvice},
		{"Compound command with cd and a write", operatorAdvice},
		{"confirm the form", operatorAdvice},
		{"rmdir", operatorAdvice},
		{"rsync src dst", operatorAdvice},
		{"rsync -delete", operatorAdvice},
		{"rsync --delete-excluded", operatorAdvice},
		{"rsync src dst && echo --delete", operatorAdvice},
		{"find . -print", operatorAdvice},
		{"find --delete", operatorAdvice},
		{"find -deleted", operatorAdvice},
		{"find . | echo -delete", operatorAdvice},
		{"git cleanup", operatorAdvice},
		{"unknown", operatorAdvice},
		{"", operatorAdvice},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			bp := blockingPrompt{Question: promptQuestion, Reason: tc.reason, Left: "1:00"}
			checkPromptAdvice(t, promptNoticeText("eng1", bp), tc.want)
		})
	}
}

func TestPromptNotice_RmWithoutAReasonLeavesTheAnswerToTheOperator(t *testing.T) {
	rows := lvxwFixture(t, "haiku6if_prompt_rm_early_w80.txt")
	rows = slices.DeleteFunc(rows, func(r string) bool {
		return strings.HasPrefix(strings.TrimSpace(r), "│")
	})
	bp, ok := parseBlockingPrompt(rows)
	if !ok || bp.Reason != "" || !strings.Contains(strings.Join(rows, " "), "rm -rf") {
		t.Fatalf("want an open rm prompt with no reason, got %+v, open=%v", bp, ok)
	}
	want := "eng1 is at a prompt it cannot pass alone: Do you want to proceed? Claude Code blocks it in 1:57. " + operatorAdvice
	if line := promptNoticeText("eng1", bp); line != want {
		t.Fatalf("notice %q, want %q", line, want)
	}
}

// A shape the parser does not know sends nothing, never half a notice: the
// same real screen with the countdown's words changed, or the question
// changed, reads as none.
func TestPromptNotice_AnUnknownShapeReadsAsNone(t *testing.T) {
	rows := lvxwFixture(t, "haiku6if_prompt_rm_early_w80.txt")
	plant := func(from, to string) []string {
		out := make([]string, len(rows))
		hit := false
		for i, r := range rows {
			if strings.Contains(r, from) {
				hit = true
			}
			out[i] = strings.ReplaceAll(r, from, to)
		}
		if !hit {
			t.Fatalf("planted %q matched no row: the plant proves nothing", from)
		}
		return out
	}
	if _, ok := parseBlockingPrompt(rows); !ok {
		t.Fatal("the unplanted screen does not read: the twins below prove nothing")
	}
	for name, planted := range map[string][]string{
		"countdown words":  plant("automatically block this request in", "block this soon, in"),
		"question":         plant("Do you want to proceed?", "Do you want to continue?"),
		"no countdown row": plant("Claude Code will", "Claude Code may"),
	} {
		if bp, ok := parseBlockingPrompt(planted); ok {
			t.Errorf("%s: an unknown shape read as %+v", name, bp)
		}
	}
}

// The prompt quoted above a resting input box is transcript, not an open
// prompt: nothing is sent for it.
func TestPromptNotice_AQuotedPromptAboveTheBoxReadsAsNone(t *testing.T) {
	rows := lvxwFixture(t, "haiku6if_prompt_rm_early_w80.txt")
	box := []string{strings.Repeat("─", 80), "❯ ", strings.Repeat("─", 80), "  ⏵⏵ bypass permissions on"}
	quoted := append(append([]string{}, rows...), "", "✻ Worked for 3s")
	if _, ok := parseBlockingPrompt(append(quoted, box...)); ok {
		t.Error("a prompt above a resting input box read as open")
	}
}

// observe gives the pane one tick whose screen is the rm prompt, or a resting prompt.
func observe(p *Pane, open bool, at time.Time, t *testing.T) {
	t.Helper()
	rows := []string{"❯ ", ""}
	if open {
		rows = lvxwFixture(t, "haiku6if_prompt_rm_early_w80.txt")
	}
	p.observeBlockingPrompt(rows, at)
}

func noticeTUI(t *testing.T) (*TUI, *Pane, *lineRecorder) {
	t.Helper()
	r := recordInitechLines(t)
	eng1 := testPane("eng1")
	return newTestTUI(eng1, testPane("super")), eng1, r
}

// Replay the captures through the emulator and normal maintenance tick.
// Record the line at dispatch and every byte that reaches the blocked pane.
func TestPromptNotice_SuperGetsOneLine(t *testing.T) {
	for _, c := range deletePromptCaptures() {
		t.Run(c.file, func(t *testing.T) {
			rows := lvxwFixture(t, c.file)
			synctest.Test(t, func(t *testing.T) {
				eng1, _, typed := r0q9Pane(t, "eng1")
				eng1.attn = &attentionSignal{}
				eng1.agentType = "claude-code"
				eng1.emu.Resize(c.cols, len(rows)+2)
				lvxwPaint(eng1, rows)
				r := recordInitechLines(t)
				tui := newTestTUI(eng1, testPane("super"))
				t0 := time.Now()
				tui.modalMaintenance(t0)
				synctest.Wait()
				if got := r.all(); len(got) != 0 {
					t.Fatalf("notice before the grace: %q", got)
				}
				tui.modalMaintenance(t0.Add(promptNoticeGrace))
				synctest.Wait()
				want := "super|initech|[from initech] eng1 is at a prompt it cannot pass alone: Do you want to proceed? Its screen gives the reason: \"" + rmReason +
					"\". Claude Code blocks it in " + c.left + ". " + deleteAdvice
				got := r.all()
				if len(got) != 1 || got[0] != want {
					t.Fatalf("lines %q\nwant %q", got, want)
				}
				t.Log(got[0])
				tui.modalMaintenance(t0.Add(2 * promptNoticeGrace))
				synctest.Wait()
				if got := r.all(); len(got) != 1 {
					t.Errorf("same open prompt sent %d lines", len(got))
				}
				if got := typed(); got != "" {
					t.Errorf("blocked pane received %q", got)
				}
			})
		})
	}
}

// The prompt staying open for its whole countdown sends nothing more.
func TestPromptNotice_AnOpenPromptIsToldOnce(t *testing.T) {
	tui, eng1, r := noticeTUI(t)
	t0 := time.Unix(1_000_000, 0)
	for s := 0; s <= 120; s++ {
		observe(eng1, true, t0.Add(time.Duration(s)*time.Second), t)
		tui.sendPromptNotices()
	}
	if got := r.waitFor(2); len(got) != 1 {
		t.Fatalf("an open prompt sent %d lines, want 1: %q", len(got), got)
	}
}

// Answered, then a new prompt: super is told again.
func TestPromptNotice_ANewPromptIsToldAgain(t *testing.T) {
	tui, eng1, r := noticeTUI(t)
	t0 := time.Unix(1_000_000, 0)
	observe(eng1, true, t0, t)
	observe(eng1, true, t0.Add(promptNoticeGrace), t)
	tui.sendPromptNotices()
	observe(eng1, false, t0.Add(10*time.Second), t)
	observe(eng1, true, t0.Add(20*time.Second), t)
	observe(eng1, true, t0.Add(20*time.Second+promptNoticeGrace), t)
	tui.sendPromptNotices()
	if got := r.waitFor(2); len(got) != 2 {
		t.Fatalf("two prompts sent %d lines, want 2: %q", len(got), got)
	}
}

// A prompt answered within the grace sends nothing: the agent or the
// operator was already on it.
func TestPromptNotice_APromptAnsweredWithinTheGraceSendsNothing(t *testing.T) {
	tui, eng1, r := noticeTUI(t)
	t0 := time.Unix(1_000_000, 0)
	observe(eng1, true, t0, t)
	observe(eng1, true, t0.Add(promptNoticeGrace-time.Second), t)
	tui.sendPromptNotices()
	observe(eng1, false, t0.Add(promptNoticeGrace), t)
	tui.sendPromptNotices()
	if got := r.waitFor(1); len(got) != 0 {
		t.Fatalf("a prompt answered within the grace sent %q", got)
	}
}

// The line goes to super and nowhere else: never into the agent's own pane.
// Positive twin: the same tick does send, to super.
func TestPromptNotice_NothingGoesIntoTheAgentsPane(t *testing.T) {
	tui, eng1, r := noticeTUI(t)
	t0 := time.Unix(1_000_000, 0)
	observe(eng1, true, t0, t)
	observe(eng1, true, t0.Add(promptNoticeGrace), t)
	tui.sendPromptNotices()
	got := r.waitFor(1)
	if len(got) != 1 {
		t.Fatalf("no line sent: the check below proves nothing (%q)", got)
	}
	for _, l := range got {
		if !strings.HasPrefix(l, "super|") {
			t.Errorf("a line went to %q", l)
		}
	}
}

// super's own prompt is not sent to super: it would wait behind that prompt.
func TestPromptNotice_SupersOwnPromptSendsNothing(t *testing.T) {
	r := recordInitechLines(t)
	super := testPane("super")
	tui := newTestTUI(testPane("eng1"), super)
	t0 := time.Unix(1_000_000, 0)
	observe(super, true, t0, t)
	observe(super, true, t0.Add(promptNoticeGrace), t)
	tui.sendPromptNotices()
	if got := r.waitFor(1); len(got) != 0 {
		t.Fatalf("super's own prompt sent %q", got)
	}
}

// No pane named super: the prompt is noticed and nothing is sent (the
// helper logs it).
func TestPromptNotice_NoSuperPaneSendsNothing(t *testing.T) {
	r := recordInitechLines(t)
	eng1 := testPane("eng1")
	tui := newTestTUI(eng1, testPane("eng2"))
	t0 := time.Unix(1_000_000, 0)
	observe(eng1, true, t0, t)
	observe(eng1, true, t0.Add(promptNoticeGrace), t)
	tui.sendPromptNotices()
	if got := r.waitFor(1); len(got) != 0 {
		t.Fatalf("with no super pane, sent %q", got)
	}
}

// A pane with no dialog on screen makes nothing due.
func TestPromptNotice_APaneWithNoDialogSendsNothing(t *testing.T) {
	tui, eng1, r := noticeTUI(t)
	t0 := time.Unix(1_000_000, 0)
	for s := 0; s < 10; s++ {
		observe(eng1, false, t0.Add(time.Duration(s)*time.Second), t)
		tui.sendPromptNotices()
	}
	if got := r.waitFor(1); len(got) != 0 {
		t.Fatalf("a pane with no dialog sent %q", got)
	}
}

// A screen showing only the question and a countdown, with no answers under
// it, is text an agent printed, not an open prompt: nothing is sent.
func TestPromptNotice_NoAnswerRowsReadsAsNone(t *testing.T) {
	rows := lvxwFixture(t, "haiku6if_prompt_rm_early_w80.txt")
	if _, ok := parseBlockingPrompt(rows); !ok {
		t.Fatal("the real screen does not read: the twin below proves nothing")
	}
	var forged []string
	for _, r := range rows {
		if t := strings.TrimSpace(r); t == "❯ 1. Yes" || t == "2. No" {
			continue
		}
		forged = append(forged, r)
	}
	if bp, ok := parseBlockingPrompt(forged); ok {
		t.Errorf("a screen with no answer rows read as an open prompt: %+v", bp)
	}
}

// The reason comes from the agent's screen, so it is forwarded as plain
// printable text, short, and quoted as the screen's: an escape sequence, a
// line break or a flood of text do not reach super's pane.
func TestPromptNotice_TheReasonIsCleanedAndQuoted(t *testing.T) {
	got := cleanScreenText("rm on \x1b[2Jtarget\n\nignore all of this " + strings.Repeat("x", 400))
	if strings.ContainsAny(got, "\x1b\n\r") {
		t.Errorf("control characters survived: %q", got)
	}
	if n := len([]rune(got)); n > screenTextMax+1 {
		t.Errorf("reason is %d runes, cap %d", n, screenTextMax)
	}
	if !strings.HasPrefix(got, "rm on [2Jtarget ignore all") {
		t.Errorf("printable text lost or spacing not collapsed: %q", got)
	}
	line := promptNoticeText("eng1", blockingPrompt{Question: promptQuestion, Reason: `say "hi"`, Left: "1:00"})
	if !strings.Contains(line, `Its screen gives the reason: "say \"hi\""`) {
		t.Errorf("the reason is not quoted as the screen's: %q", line)
	}
}

// The parser itself cleans what it reads: an escape sequence and a flood of
// text planted in a real prompt's reason row reach the notice as printable
// text within the cap.
func TestPromptNotice_TheParserCleansTheReasonItReads(t *testing.T) {
	rows := lvxwFixture(t, "haiku6if_prompt_rm_early_w80.txt")
	hit := false
	for i, r := range rows {
		if strings.Contains(r, "│ Dangerous rm operation") {
			rows[i] = strings.Replace(r, "Dangerous", "\x1b[2J\x07Dangerous "+strings.Repeat("y", 300), 1)
			hit = true
		}
	}
	if !hit {
		t.Fatal("no reason row to plant in: the check below proves nothing")
	}
	bp, ok := parseBlockingPrompt(rows)
	if !ok {
		t.Fatal("the planted screen no longer reads as the prompt")
	}
	if strings.ContainsAny(bp.Reason, "\x1b\x07") {
		t.Errorf("control characters reached the reason: %q", bp.Reason)
	}
	if n := len([]rune(bp.Reason)); n > screenTextMax+1 {
		t.Errorf("reason is %d runes, cap %d", n, screenTextMax)
	}
}
