package tui

import (
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Claude Code 2.1.346, Haiku, /model in a detached terminal. The rows above
// the dialog are blanked. At 40x16 the navigation footer is gone, at 12x20
// the heading wraps, and at 100x3 only the top border fits.
func modelPickerFixture(t *testing.T, name string) []string {
	t.Helper()
	return lvxwFixture(t, "claude_model_picker/"+name+".txt")
}

func TestClaudeModelPickerCaptures(t *testing.T) {
	for _, size := range strings.Fields(`
		40x16 80x30 120x40 200x50
		12x20 16x16 20x14 23x14 24x14 29x16 30x15 32x16 34x18 36x16
		37x16 38x16 39x16 40x20 49x16 54x16 55x10 56x16 60x20 73x16
		89x16 90x16 94x16 98x16 100x8 100x10 100x16 109x16 118x16 160x40
		more-12x20 more-20x14 more-29x16 more-40x9 more-40x16 more-120x40 expanded-40x16 expanded-120x40`) {
		t.Run(size, func(t *testing.T) { checkModelPicker(t, size, "model picker") })
	}
	// The inline renderer uses the same rule as the input box. Use taller
	// terminals at narrow widths so the heading stays on screen.
	for _, size := range strings.Fields(`
		56x24 44x30 100x30 240x50 70x30 56x30 34x30 30x30 24x30
		12x60 16x60 20x42 23x42 29x48 32x48 36x48 37x48 38x48 39x48
		40x20 40x48 49x16 54x16 55x30 56x16 60x20 73x16 80x30
		89x16 90x16 94x16 98x16 100x16 109x16 118x16 120x40 160x40 200x50
		more-12x60 more-20x42 more-29x16 more-40x27 more-40x16 more-120x40 expanded-40x16 expanded-120x40`) {
		name := "inline-" + size
		t.Run(name, func(t *testing.T) { checkModelPicker(t, name, "model picker") })
	}
}

func TestClaudeModelPickerClipped(t *testing.T) {
	for _, size := range []string{"12x4", "12x5", "100x3", "100x4", "100x6", "24x6", "40x5", "40x8", "55x6"} {
		t.Run(size, func(t *testing.T) { checkModelPicker(t, size, "unreadable") })
	}
}

func modelPickerSize(t *testing.T, name string) (int, int) {
	t.Helper()
	var cols, height int
	if _, err := fmt.Sscanf(name[strings.LastIndex(name, "-")+1:], "%dx%d", &cols, &height); err != nil {
		t.Fatal(err)
	}
	return cols, height
}

// Exercise both screen reads. Maintenance determines activity, while the
// detailed list for status --json and the app reads the banner independently.
func checkModelPicker(t *testing.T, name, want string) {
	t.Helper()
	cols, height := modelPickerSize(t, name)
	tu, p := x7f3Pane(cols, height)
	defer p.emu.Close()
	x7f3Tick(tu, p, modelPickerFixture(t, name), time.Unix(100, 0))
	maintainPaneFrame(p)
	reply := i35wIPC(t, func(c net.Conn) {
		defer c.Close()
		dispatchIPC(tu, c, IPCRequest{Action: "list", Detail: true}, nil)
	})
	if !reply.OK {
		t.Fatal(reply.Error)
	}
	info := l6omByName(t, reply.Data)[p.Name()]
	if string(info["activity"]) != `"waiting"` || string(info["banner"]) != `"`+want+`"` {
		t.Errorf("activity=%s banner=%s, want waiting with %q", info["activity"], info["banner"], want)
	}
	if waiting, preview := x7f3Waiting(p); !waiting || preview != want || p.WaitingTierOf() != WaitingTierListOnly {
		t.Errorf("waiting=%v preview=%q tier=%v, want silent wait for %q", waiting, preview, p.WaitingTierOf(), want)
	}
	if !paneHasModal(p) {
		t.Error("send would type into the picker")
	}
}

func TestClaudeModelPickerControls(t *testing.T) {
	border := strings.Repeat("▔", 120)
	plain := strings.Repeat("─", 120)
	option := "  ❯ 5.  Haiku 5.5"
	quoted := modelPickerFixture(t, "after-esc")
	// A transcript quoting the picker down to its selected option, right
	// against the input box (the older permission prompt layout).
	copy(quoted[len(quoted)-9:], []string{"⏺ The pane showed", border, "  Select model", option})
	// A verbatim quotation also contains the generic “to navigate” hint.
	quote := func(name string) []string {
		rows := modelPickerFixture(t, name)
		return slices.Concat(rows[len(composerAtRest):], composerAtRest)
	}
	for name, rows := range map[string][]string{
		"empty":                      nil,
		"idle":                       modelPickerFixture(t, "idle"),
		"quote above input":          quoted,
		"full quote above input":     quote("120x40"),
		"more quote above input":     quote("more-120x40"),
		"expanded quote above input": quote("expanded-120x40"),
		"inline quote above input":   quote("inline-120x40"),
		"plain rule at bottom":       append(make([]string, 39), plain),
		"inline other heading":       {plain, "  Select model details", option},
		"inline short separator":     {"───", "  Select model", option},
		"inline no cursor":           {plain, "  Select model", "    5. Haiku"},
		"inline cursor above":        {option, plain, "  Select model"},
		"inline other dialog below":  {plain, "  Select model", plain, "  Another list", option},
		"unframed words":             {"  Select model", option},
		"other heading":              {border, "  Select model details", option},
		"no cursor":                  {border, "  Select model", "    5. Haiku"},
		"cursor above":               {option, border, "  Select model", "  Your pick"},
		"cursor in prose":            {border, "  Select model", "  ❯ I saw a model"},
		"other dialog below":         {border, "  Select model", border, "  Another list", option},
	} {
		t.Run(name, func(t *testing.T) {
			tu, p := x7f3Pane(120, 40)
			defer p.emu.Close()
			x7f3Tick(tu, p, rows, time.Unix(100, 0))
			if p.Activity() != StateIdle || paneHasModal(p) || bannerKind(screenOf(p.emu), false) != bannerNone {
				t.Errorf("activity=%v modal=%v banner=%q, want idle without a dialog", p.Activity(), paneHasModal(p), bannerKind(screenOf(p.emu), false))
			}
		})
	}
	// In the older layout an actual question can follow the quotation,
	// with its own answer immediately above the input box.
	full := modelPickerFixture(t, "120x40")
	if !screenShowsModal(slices.Concat(full[len(full)-1:], composerAtRest)) {
		t.Error("the hint alone should still trigger the generic dialog guard")
	}
	for _, prompt := range [][]string{
		{"Do you want to proceed?", "❯ 1. Yes", "  2. No", "Esc to cancel"},
		{"Pick a color", "❯ 1. Blue", "↑/↓ to navigate · enter to select · esc to cancel"},
	} {
		if !screenShowsModal(slices.Concat(full, prompt, composerAtRest)) {
			t.Errorf("a quoted picker hid the live prompt %q below it", prompt[0])
		}
	}
}

func TestClaudeModelPickerEscClearsWait(t *testing.T) {
	tu, p := x7f3Pane(120, 40)
	defer p.emu.Close()
	now := time.Unix(100, 0)
	x7f3Tick(tu, p, modelPickerFixture(t, "120x40"), now)
	if p.Activity() != StateWaitingInput {
		t.Fatal("picker did not raise a wait")
	}
	x7f3Tick(tu, p, modelPickerFixture(t, "after-esc"), now.Add(time.Second))
	if p.Activity() != StateIdle || paneHasModal(p) || bannerKind(screenOf(p.emu), false) != bannerNone {
		t.Error("picker still holds the pane after Esc")
	}
}

func TestClaudeModelPickerSend(t *testing.T) {
	for _, name := range []string{"40x16", "40x8", "inline-56x24"} {
		t.Run(name, func(t *testing.T) {
			cols, height := modelPickerSize(t, name)
			sendBubble(t, func(t *testing.T) {
				f := &pkinFake{body: "status please", after: "❯ ", takes: func(int) bool { return true }}
				p, _ := pkinSendRigSized(t, f, cols, height)
				p.startupSettled = true
				book, _ := fakeBook(p, time.Now())
				lvxwPaint(p, modelPickerFixture(t, name))
				before := screenOf(p.emu)
				reply := v69Send(t, newTestTUI(p), p.Name(), f.body, true)
				// The IPC line counts messages ahead, sampled before enqueue.
				words, id := SplitReceipt(reply.Data)
				if !reply.OK || reply.Delivery != DeliveryDeferred || words != "deferred to eng2 — modal open, 0 queued" || id == "" {
					t.Fatalf("send reply %+v, want dialog deferral and receipt", reply)
				}
				if v := keystrokePane(p, "enter", sendOrigin{From: "eng1"}); v.Outcome != DeliveryNotDelivered || v.Reason != keystrokeDialogReason {
					t.Errorf("agent Enter reached picker: %+v", v)
				}
				p.drainModalQueue()
				synctest.Wait()
				if typed, _, _ := f.stream(); typed != "" || !slices.Equal(before, screenOf(p.emu)) {
					t.Fatalf("picker changed or received bytes %q", typed)
				}
				if p.QueuedMessageCount() != 1 || book.state(p.Name(), id).State != ReceiptHeld {
					t.Fatal("message did not stay held under its receipt")
				}

				// Esc restores the input box. Run the read loop's drain synchronously.
				f.paint("❯ ")
				p.drainModalQueue()
				p.drainModalQueue()
				synctest.Wait()
				if typed, _, _ := f.stream(); strings.Count(typed, f.body) != 1 || f.enters.Load() != 1 {
					t.Fatalf("after Esc got %q and %d Enters, want one delivery", typed, f.enters.Load())
				}
				if p.QueuedMessageCount() != 0 || book.state(p.Name(), id).State != ReceiptTyped {
					t.Fatal("after Esc the queue should be empty and the original receipt typed")
				}
			})
		})
	}
}

// A short tile can grow while the picker is still open. The existing silent
// row should pick up the now readable name without waiting for another open.
func TestClaudeModelPickerResize(t *testing.T) {
	tu, p := x7f3Pane(40, 8)
	defer p.emu.Close()
	now := time.Unix(100, 0)
	for i, h := range []int{8, 16, 8} {
		p.emu.Resize(40, h)
		x7f3Tick(tu, p, modelPickerFixture(t, fmt.Sprintf("40x%d", h)), now.Add(time.Duration(i)*time.Second))
		want := "unreadable"
		if h == 16 {
			want = "model picker"
		}
		if waiting, preview := x7f3Waiting(p); !waiting || preview != want {
			t.Errorf("at height %d waiting=%v preview=%q, want %q", h, waiting, preview, want)
		}
	}
}

func TestClaudeModelPickerFooterCorpus(t *testing.T) {
	for _, name := range gavCorpusNames(t) {
		rows, _ := corpusFooter(t, name)
		if screenShowsModal(rows) || bannerKind(rows, false) != bannerNone || silentClaudeDialogPreview(rows) != "" {
			t.Errorf("%s: ordinary footer read as a dialog", name)
		}
	}
}
