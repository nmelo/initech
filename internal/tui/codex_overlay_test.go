package tui

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Codex draws a question over a live input box ("Resume paused goal?"), so
// the box below it looks free while every key goes to the question. The
// screens here are made-up text in the shapes measured on Codex 0.177.3 at
// 80, 40 and 24 columns.

const (
	overlayFill = "\x1b[48;2;30;30;30m"
	overlayPick = "\x1b[48;2;99;168;248m"
	turnFill    = "\x1b[48;2;40;40;40m"
	reversed    = "\x1b[7m"
	plainCell   = "\x1b[0m"
)

// cellRow is one row: text with a fill from column on, for width columns.
func cellRow(at, width int, left, fill, text string) string {
	return fmt.Sprintf("%-*s%s%-*s%s", at, left, fill, width, text, plainCell)
}

// goalOverlay is the question over the conversation: its rows start at
// column at, the cursor row on option picked with the mark pick.
func goalOverlay(at, width, picked int, title, pick string) []string {
	rows := []string{
		cellRow(at, width, "", overlayFill, "  "+title),
		cellRow(at, width, "xx", overlayFill, "  Goal: Paint the shed"),
		cellRow(at, width, "", overlayFill, ""),
	}
	for i, option := range []string{"1. Resume goal", "2. Leave paused"} {
		fill, cursor := overlayFill, "  "
		if i+1 == picked {
			fill, cursor = pick, "› "
		}
		rows = append(rows, cellRow(at, width, "", fill, cursor+option))
	}
	return append(rows, "", strings.Repeat(" ", at+2)+"enter select · esc back", "")
}

func typedInto(f *pkinFake) string {
	all, _, _ := f.stream()
	return all
}

const codexBoxRows = "› Ask Codex to do anything\n\n  main · 3% used\n  ? for shortcuts"

func codexOver(above ...string) string {
	return strings.Join(append(append([]string{"• Earlier reply", ""}, above...), "", codexBoxRows), "\n")
}

// overlayRig is a Codex pane at screen; a paste shows in the box and an
// Enter puts it above as a turn.
func overlayRig(t *testing.T, screen, body string) (*Pane, *pkinFake) {
	t.Helper()
	_, p, f := agentCaptureRig(t, "codex", screen)
	f.shows = strings.Replace(codexOver(), "› Ask Codex to do anything", "› "+body, 1)
	f.after = codexOver("› "+body, "", "• Working (0s • esc to interrupt)")
	return p, f
}

func TestCodexOverlay_AQuestionOverTheBoxHoldsTheMessage(t *testing.T) {
	for name, tc := range map[string]struct {
		rows []string
		want string
	}{
		"80 columns, first option":   {goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick), "(resume goal)"},
		"40 columns, second option":  {goalOverlay(2, 37, 2, "Resume paused goal?", overlayPick), "(resume goal)"},
		"24 columns, wrapped title":  {append([]string{cellRow(2, 21, "", overlayFill, "  Resume paused")}, goalOverlay(2, 21, 1, "goal?", overlayPick)...), "(resume goal)"},
		"no colours, reversed row":   {goalOverlay(4, 72, 1, "Resume paused goal?", reversed), "(resume goal)"},
		"a question not in the list": {goalOverlay(4, 72, 1, "Paint it green?", overlayPick), "is at a dialog,"},
		"below its own quotation": {append([]string{"  Resume paused goal?", "  › 1. Resume goal", "    2. Leave paused", "    enter select · esc back", ""},
			goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick)...), "(resume goal)"},
	} {
		t.Run(name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				const body = "Mend the fence"
				p, f := overlayRig(t, codexOver(tc.rows...), body)
				v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "owner"})
				if v.Outcome != DeliveryHeld || !strings.Contains(v.Reason, tc.want) || !strings.Contains(v.Reason, "nothing typed") {
					t.Fatalf("answer %+v, want held naming %q", v, tc.want)
				}
				if got := typedInto(f); got != "" {
					t.Fatalf("typed into the question: %q", got)
				}
				f.paint(codexOver())
				p.drainAgentQueue()
				if n := strings.Count(typedInto(f), body); n != 1 || f.enters.Load() != 1 {
					t.Fatalf("after it closed: typed %d times, %d Enters", n, f.enters.Load())
				}
			})
		})
	}
}

// Agents read captures of these very screens, and a dispatch can quote one.
// Codex paints a user's turn edge to edge, a reply not at all.
func TestCodexOverlay_AQuotedQuestionHoldsNothing(t *testing.T) {
	quote := []string{"Resume paused goal?", "", "› 1. Resume goal", "  2. Leave paused", "", "  enter select · esc back"}
	fill := func(indent string) []string {
		var rows []string
		for _, r := range quote {
			rows = append(rows, cellRow(0, 220, "", turnFill, indent+r))
		}
		return rows
	}
	for name, rows := range map[string][]string{
		"in a reply":                   quote,
		"in a reply, indented":         {"    Resume paused goal?", "  › 1. Resume goal", "    2. Leave paused", "    enter select · esc back"},
		"in a user's turn":             fill("  "),
		"in a painted code block":      {"  " + overlayPick + "› 1. Resume goal" + plainCell, "    2. Leave paused"},
		"a user's turn that is a list": {cellRow(0, 220, "", turnFill, "› 1. Resume goal"), cellRow(0, 220, "", turnFill, "  2. Leave paused"), cellRow(0, 220, "", turnFill, "  enter select · esc back")},
	} {
		t.Run(name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				const body = "Mend the fence"
				p, f := overlayRig(t, codexOver(rows...), body)
				v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "owner"})
				if v.Outcome != DeliveryDelivered || f.enters.Load() != 1 {
					t.Fatalf("answer %+v, %d Enters; a quotation holds nothing", v, f.enters.Load())
				}
			})
		})
	}
}

// With no mark on the row at all the shape is not proof. A question hides
// the terminal cursor, a live box shows it.
func TestCodexOverlay_AnUnmarkedQuestionIsKnownByItsHiddenCursor(t *testing.T) {
	for _, hidden := range []bool{true, false} {
		sendBubble(t, func(t *testing.T) {
			const body = "Mend the fence"
			p, f := overlayRig(t, codexOver(goalOverlay(4, 72, 1, "Resume paused goal?", "")...), body)
			p.watchCursor()
			mode := "\x1b[?25h"
			if hidden {
				mode = "\x1b[?25l"
			}
			p.emu.Write([]byte("\x1b[?25h\x1b[?25l" + mode))
			v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "owner"})
			if hidden && (v.Outcome != DeliveryHeld || typedInto(f) != "") {
				t.Errorf("hidden cursor: %+v, typed %q", v, typedInto(f))
			}
			if !hidden && v.Outcome != DeliveryDelivered {
				t.Errorf("visible cursor: %+v", v)
			}
		})
	}
}

// A working Codex shows its questions in place of the box. A quotation above
// the box of one never holds its mail, whatever the cursor does.
func TestCodexOverlay_AWorkingSeatWithAQuotedQuestionHoldsNothing(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		quote := goalOverlay(4, 72, 1, "Resume paused goal?", "")
		p, _ := overlayRig(t, codexOver(append(quote, "", "• Working (5s • esc to interrupt)")...), "x")
		p.watchCursor()
		p.emu.Write([]byte("\x1b[?25l"))
		for range 3 {
			if f := p.readAgentFrame(); !f.busy || f.dialog || !f.box {
				t.Fatalf("a working seat reads busy=%v dialog=%v box=%v", f.busy, f.dialog, f.box)
			}
			if p.codexQuestionOpen() {
				t.Fatal("a question is reported on a working seat")
			}
			time.Sleep(overlayHiddenFor)
		}
	})
}

// A live box hides the cursor for a moment while it is drawn. A quotation above
// it must not turn that moment into a question.
func TestCodexOverlay_ACursorHiddenForAMomentHoldsNothing(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "Mend the fence"
		p, f := overlayRig(t, codexOver(goalOverlay(4, 72, 1, "Resume paused goal?", "")...), body)
		p.watchCursor()
		p.emu.Write([]byte("\x1b[?25l"))
		go func() {
			time.Sleep(overlayHiddenFor / 2)
			p.emu.Write([]byte("\x1b[?25h"))
		}()
		v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "owner"})
		if v.Outcome != DeliveryDelivered || f.enters.Load() != 1 {
			t.Fatalf("answer %+v, %d Enters", v, f.enters.Load())
		}
	})
}

// Every reader of a Codex screen sees the question, not the box below it.
func TestCodexOverlay_EveryReaderSeesTheQuestion(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, _ := overlayRig(t, codexOver(goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick)...), "x")
		if s := keystrokeClassify(p); s.kind != kindDialog {
			t.Errorf("keystroke reads %q", s.kind)
		}
		p.updateActivity()
		if got := p.Activity(); got != StateWaitingInput {
			t.Errorf("activity %v", got)
		}
		info := PaneInfo{Alive: true}
		fillPaneDetail(&info, p)
		if info.Draft != nil || info.Banner != bannerPicker {
			t.Errorf("status draft %v banner %q", info.Draft, info.Banner)
		}
		if p.readAgentFrame().free() {
			t.Error("the box reads free")
		}
		if p.isCodexReadyForSend() {
			t.Error("the pane reads ready for a message")
		}
	})
}

// A question that comes up after our text was read in the box never gets the
// Enter meant for the text.
func TestAgentEnter_IsNotPressedOnAScreenThatChanged(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "Mend the fence"
		p, f := overlayRig(t, codexOver(), body)
		f.pasted = func() { p.outputPending.Store(true) } // a chunk is read, not yet drawn
		go func() {
			time.Sleep(100 * time.Millisecond)
			f.paint(codexOver(goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick)...))
			p.writes.Add(1)
			p.outputPending.Store(false)
		}()
		v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "owner"})
		if n := f.enters.Load(); n != 0 {
			t.Fatalf("%d Enters went to the question; %+v", n, v)
		}
	})
}

// Codex moves dots around its idle screen several times a second. That only
// asks for another look: the Enter still goes in, once.
func TestAgentEnter_GoesInOnAScreenThatOnlyAnimates(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "Mend the fence"
		p, f := overlayRig(t, codexOver(), body)
		p.lastOutputTime = time.Now()
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				case <-time.After(35 * time.Millisecond):
				}
				p.outputPending.Store(true)
				p.mu.Lock()
				p.lastOutputTime = time.Now()
				p.mu.Unlock()
				time.Sleep(5 * time.Millisecond)
				p.writes.Add(1)
				p.outputPending.Store(false)
			}
		}()
		v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "owner"})
		close(stop)
		<-done
		if v.Outcome != DeliveryDelivered || f.enters.Load() != 1 {
			t.Fatalf("answer %+v, %d Enters", v, f.enters.Load())
		}
	})
}

// Letters replayed into the pane just before leave a gap in which Codex takes
// an Enter as one more letter. The guarded Enter waits it out by reading again.
func TestAgentEnter_WaitsOutTheGapAfterReplayedKeys(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "Mend the fence"
		p, f := overlayRig(t, codexOver(), body)
		gapEnds := time.Now().Add(replayCodexEnterGap)
		p.input.enterAfter = gapEnds
		v := p.SendTextVerdictFrom(body, true, sendOrigin{From: "owner"})
		if v.Outcome != DeliveryDelivered || f.enters.Load() != 1 {
			t.Fatalf("answer %+v, %d Enters", v, f.enters.Load())
		}
		if _, _, at := f.stream(); at.Before(gapEnds) {
			t.Fatalf("Enter went in %v before the gap ended", gapEnds.Sub(at))
		}
	})
}

// Rows alone cannot show a question over the box, so nothing outside
// agentFrameFrom may read a Codex screen from rows. The two readers named here
// say why they may.
func TestCodexOverlay_NoReaderGoesAroundTheQuestion(t *testing.T) {
	allowed := map[string]string{
		"agentFrameFrom":       "adds the question itself",
		"codexScreenSignature": "its caller asks codexQuestionOpen first",
		"grokStatus":           "Grok only",
		"read":                 "agentReader.read, the dispatcher",
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				raw := false
				switch f := call.Fun.(type) {
				case *ast.Ident:
					raw = f.Name == "readCodexFrame"
				case *ast.SelectorExpr:
					raw = f.Sel.Name == "read" && len(call.Args) == 1
				}
				if raw {
					seen[fn.Name.Name] = true
					if allowed[fn.Name.Name] == "" {
						t.Errorf("%s: %s reads a screen from rows alone; use agentFrameFrom", name, fn.Name.Name)
					}
				}
				return true
			})
		}
	}
	for name := range allowed {
		if !seen[name] {
			t.Errorf("%s no longer reads rows; take it off the list", name)
		}
	}
}

// The Enter belongs to one frame and one set of a person's keys.
func TestAgentEnter_BelongsToTheFrameThatWasRead(t *testing.T) {
	for name, tc := range map[string]struct {
		between func(p *Pane)
		want    enterResult
	}{
		"nothing happened":     {func(*Pane) {}, enterPressed},
		"the screen was drawn": {func(p *Pane) { p.writes.Add(1) }, enterStale},
		"output is on its way": {func(p *Pane) { p.outputPending.Store(true) }, enterStale},
		"a person typed":       {func(p *Pane) { p.operatorKeys.Add(1) }, enterFailed},
	} {
		t.Run(name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, f := overlayRig(t, codexOver(), "x")
				frame, keys := p.readAgentFrame(), p.operatorKeys.Load()
				tc.between(p)
				got := p.pressEnterOn(frame, keys)
				want := int32(0)
				if tc.want == enterPressed {
					want = 1
				}
				time.Sleep(10 * time.Millisecond) // the bubble's clock: the fake reads what was written
				if n := f.enters.Load(); got != tc.want || int32(n) != want {
					t.Fatalf("result %v, %d Enters; want %v, %d", got, n, tc.want, want)
				}
			})
		})
	}
}
