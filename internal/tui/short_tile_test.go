package tui

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gdamore/tcell/v2"
)

func TestShortTilePTYAtSpawnAndResize(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix PTY")
	}
	p, err := NewPane(PaneConfig{Name: "seat", Command: []string{"/bin/cat"}}, 1, 53)
	if err != nil {
		t.Fatal(err)
	}
	p.Start()
	t.Cleanup(p.Close)
	check := func(stage string, cols, rows int) {
		t.Helper()
		c, r := ptySize(t, p)
		ec, er := p.emuSize()
		if c != cols || r != rows || ec != cols || er != rows {
			t.Errorf("%s: PTY %dx%d, emulator %dx%d, want %dx%d", stage, c, r, ec, er, cols, rows)
		}
	}
	check("spawn", 53, 40)
	p.Resize(5, 54)
	check("resize", 54, 40)
	p.Resize(6, 55)
	check("six rows, normal buffer", 55, 40)
	p.emu.Write([]byte("\x1b[?1049h"))
	p.Resize(1, 56)
	check("fullscreen", 56, 40)
	p.Resize(6, 57)
	check("six rows, fullscreen", 57, 40)
	p.Resize(9, 53)
	check("crowded fullscreen", 53, 40)
	p.Resize(10, 54)
	check("regular fullscreen", 54, 10)
	p.ResizeExact(7, 21)
	check("crowded headless owner", 21, 40)
	p.ResizeExact(1, 58)
	check("headless owner", 58, 40)
}

func TestShortTileHiddenWakeKeepsTerminalWidthAndHeight(t *testing.T) {
	for _, kind := range []string{"codex", "agy"} {
		t.Run(kind, func(t *testing.T) {
			p := NewParkedPane(PaneConfig{Name: "seat", AgentType: kind}, 1, 47)
			if c, r := p.emuSize(); c != 47 || r != 40 {
				t.Errorf("parked size to inherit on wake: %dx%d, want 47x40", c, r)
			}
			// No drawn region. Fullscreen entry used to turn this into 1x1
			// even when the child had started with a usable terminal.
			p.emu.Write([]byte("\x1b[?1049h"))
			p.checkAltScreenTransition()
			if c, r := p.emuSize(); c != 47 || r != 40 {
				t.Errorf("hidden fullscreen size: %dx%d, want 47x40", c, r)
			}
		})
	}
}

func TestShortTileShowsAndCopiesTheLastDrawnRow(t *testing.T) {
	for _, outer := range []int{1, 2, 3, 8, 9} {
		for _, fullscreen := range []bool{false, true} {
			p := newAltScreenTestPane(47, 40)
			p.visible = true
			p.region = Region{W: 47, H: outer}
			if fullscreen {
				p.emu.Write([]byte("\x1b[?1049h"))
			}
			p.emu.Write([]byte("history\x1b[39;1Hprompt\x1b[40;1Hstatus"))
			ui, screen := simTUI(t, 47, 12, p)
			p.Render(screen, false, false, 1, Selection{})
			y := 0
			if outer >= 3 {
				y = outer - 2
			}
			screen.Show()
			if got := screenRows(t, screen)[y]; got != "status" {
				t.Errorf("outer %d fullscreen %v: drawn %q, want status", outer, fullscreen, got)
			}
			ui.layoutState.Focused = agentKey(p)
			ui.plan.Panes = []PaneRender{{Pane: p, Region: p.region}}
			ui.handleMouse(tcell.NewEventMouse(0, y, tcell.Button1, 0))
			ui.handleMouse(tcell.NewEventMouse(5, y, tcell.Button1, 0))
			if got := ui.extractSelectionText(); got != "status" {
				t.Errorf("outer %d fullscreen %v: copied %q", outer, fullscreen, got)
			}
			if got := peekReadBlocking(p, 50); got.rows != 40 || !strings.Contains(got.text, "history") || !strings.Contains(got.text, "status") {
				t.Errorf("peek missed terminal rows: %+v", got)
			}
		}
	}
}

func TestShortTileLongSendToAwakeSeatWithBeadIsConfirmed(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		nma5Window(t, 300*time.Millisecond)
		body := strings.Repeat("one line of work ", 8)
		f := &pkinFake{body: body, after: "❯ ", takes: func(int) bool { return true }}
		ui, p := v69Rig(t, f)
		p.SetBead("task-17", "Work")
		p.region = Region{W: 120, H: 3}
		p.Resize(1, 120)
		f.paint("❯ ")
		if resp := v69Send(t, ui, p.Name(), body, true); !resp.OK || resp.Delivery != DeliveryDelivered || f.enters.Load() != 1 {
			t.Fatalf("reply %+v, enters %d", resp, f.enters.Load())
		}
	})
}

func TestShortTileAddReportsPlacedAndUnplacedSeats(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix PTY")
	}
	for _, mode := range []LayoutMode{LayoutGrid, LayoutFocus} {
		ui, _ := simTUI(t, 100, 5, testPane("owner"))
		ui.layoutState.Mode = mode
		ui.layoutState.Focused = "owner"
		dir := t.TempDir()
		ui.paneConfigBuilder = func(name string) (PaneConfig, error) {
			return PaneConfig{Name: name, Dir: dir, Command: []string{"/bin/cat"}}, nil
		}
		resp := i35wIPC(t, func(c net.Conn) { ui.handleIPCAdd(c, IPCRequest{Target: "eng2"}) })
		p := ui.findPaneByName("eng2")
		if p == nil {
			t.Fatalf("add: %+v", resp)
		}
		t.Cleanup(p.Close)
		tile := "1-row tile"
		if mode == LayoutFocus {
			tile = "no visible tile"
		}
		if !resp.OK || !strings.Contains(resp.Data, tile) || !strings.Contains(resp.Data, "40 rows") {
			t.Errorf("%v add: %+v", mode, resp)
		}
		c, r := ptySize(t, p.(*Pane))
		if r != 40 || c <= 1 || (mode == LayoutFocus && c != 80) {
			t.Errorf("%v added PTY: %dx%d", mode, c, r)
		}
	}
}

func TestShortTileSizingPreservesSavedLayout(t *testing.T) {
	p := newAltScreenTestPane(47, 40)
	p.visible = true
	ui, screen := simTUI(t, 47, 12, p)
	ui.projectRoot = t.TempDir()
	ui.applyLayout()
	ui.saveLayoutIfConfigured()
	path := layoutPathFor(t, ui)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(123456, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	screen.SetSize(47, 5)
	ui.applyLayout()
	if _, r := p.emuSize(); r != 40 {
		t.Errorf("short terminal has %d rows", r)
	}
	screen.SetSize(47, 10)
	ui.applyLayout()
	info, err := os.Stat(path)
	if err != nil || !info.ModTime().Equal(stamp) {
		t.Fatalf("sizing rewrote the saved layout: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatalf("sizing changed layout: %v, %q -> %q", err, before, after)
	}
}

func TestShortTileWakeInheritsTheChildsActualSize(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses stty on a Unix PTY")
	}
	for _, kind := range []string{"codex", "agy"} {
		t.Run(kind, func(t *testing.T) {
			cmd := []string{"/bin/sh", "-c", `printf '\033[?1049h'; stty size; exec cat`}
			if kind == "codex" {
				// A Codex seat starts only with its identity guard, which needs
				// a codex executable to follow (ini-pzla): the same child, named
				// codex, answering the guard's --version check.
				stand := filepath.Join(t.TempDir(), "codex")
				body := "#!/bin/sh\nfor a in \"$@\"; do [ \"$a\" = --version ] && { echo 'codex-cli 0.0.0'; exit 0; }; done\nprintf '\\033[?1049h'; stty size; exec cat\n"
				if err := os.WriteFile(stand, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
				cmd = []string{stand}
			}
			cfg := PaneConfig{Name: "seat", AgentType: kind, Command: cmd}
			p := NewParkedPane(cfg, 1, 7)
			// The last resize came from a viewer. The owner's old rectangle
			// no longer governs the child once the owner hides this seat.
			p.region = Region{W: 30, H: 12}
			p.Resize(1, 7)
			p.SetBead("work-17", "Work")
			ui := newTestTUI(p)
			ui.layoutState.Hidden[p.Name()] = true
			if err := ui.resumePane(p, "test"); err != nil {
				t.Fatal(err)
			}
			child := ui.panes[0].(*Pane)
			t.Cleanup(child.Close)
			if child == p || !child.IsAlive() || child.BeadID() != "work-17" {
				t.Fatalf("wake lost the working seat")
			}
			if c, r := ptySize(t, child); c != 7 || r != 40 {
				t.Fatalf("child PTY is %dx%d", c, r)
			}
			if got := peekReadBlocking(child, 40); !got.alt || !strings.Contains(got.text, "40 7") {
				t.Fatalf("fullscreen child's stty output: %+v", got)
			}
		})
	}
}

func TestShortTileInlineScrollAndCopyFollowThePromptInBothWindows(t *testing.T) {
	for _, viewer := range []bool{false, true} {
		p := newAltScreenTestPane(47, 40)
		p.visible = true
		ui, screen := simTUI(t, 47, 5, p)
		var pane PaneView = p
		r := Region{W: 47, H: 2}
		p.region = r
		if viewer {
			rp := NewRemotePane("seat", "peer", nil, nil, 47, 1)
			rp.region = r
			pane = rp
		}
		ui.panes = []PaneView{pane}
		ui.layoutState.Focused = agentKey(pane)
		ui.plan.Panes = []PaneRender{{Pane: pane, Region: r}}
		pane.Emulator().Write([]byte("older\r\nhistory\r\nprompt\r\nstatus"))
		for i, want := range []string{"status", "prompt", "status"} {
			switch i {
			case 1:
				pane.ScrollUp(1)
			case 2:
				pane.ScrollDown(1)
			}
			pane.Render(screen, false, false, 1, Selection{})
			screen.Show()
			if got := screenRows(t, screen)[0]; got != want {
				t.Errorf("viewer %v offset step %d drew %q, want %q", viewer, i, got, want)
			}
			ui.sel.active = false
			ui.handleMouse(tcell.NewEventMouse(0, 0, tcell.Button1, 0))
			ui.handleMouse(tcell.NewEventMouse(len(want)-1, 0, tcell.Button1, 0))
			if got := ui.extractSelectionText(); got != want {
				t.Errorf("viewer %v offset step %d copied %q, want %q", viewer, i, got, want)
			}
		}
	}
}

// fixedSizePTY accepts resize requests but keeps reporting its actual size.
// This reproduces the case in which an emulator alone would claim success.
type fixedSizePTY struct {
	*spawnPty
	cols, rows int
	err        error
}

func (p fixedSizePTY) Size() (int, int, error) { return p.cols, p.rows, p.err }

func TestShortTileAddRefusesAnUnusableTerminalBeforeSaving(t *testing.T) {
	for _, test := range []struct {
		name          string
		width, height int
		readErr       error
	}{
		{"height", 50, 1, nil},
		{"width", 1, 40, nil},
		{"unreadable", 50, 40, os.ErrClosed},
	} {
		t.Run(test.name, func(t *testing.T) {
			ui, _ := simTUI(t, 100, 5, testPane("owner"))
			ui.projectRoot = t.TempDir()
			ui.applyLayout()
			ui.saveLayoutIfConfigured()
			path := layoutPathFor(t, ui)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			ui.paneConfigBuilder = func(name string) (PaneConfig, error) {
				return PaneConfig{Name: name, Dir: ui.projectRoot}, nil
			}
			var child *Pane
			ui.paneSpawner = func(cfg PaneConfig, rows, cols int) (*Pane, error) {
				child = newEmuPane(cfg.Name, cols, rows)
				child.ptmx = fixedSizePTY{newSpawnPty(t), test.width, test.height, test.readErr}
				return child, nil
			}
			resp := i35wIPC(t, func(c net.Conn) { ui.handleIPCAdd(c, IPCRequest{Target: "eng2"}) })
			if resp.OK || !strings.Contains(resp.Error, "terminal") || len(ui.panes) != 1 || child == nil || child.IsAlive() {
				t.Fatalf("add %+v, %d seats left, child %v", resp, len(ui.panes), child != nil)
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != string(before) {
				t.Fatalf("refused add changed saved layout: %v", err)
			}
		})
	}
}

func TestShortTileViewerReassertsItsSizeOnWake(t *testing.T) {
	rp := NewRemotePane("seat", "peer", nil, nil, 80, 24)
	ui := newTestTUI()
	ui.panes = []PaneView{rp}
	wake := func() {
		ui.applyAgentStatus("seat", nil, "", "", WaitingState{}, true)
		ui.applyAgentStatus("seat", nil, "", "", WaitingState{}, false)
	}
	wake()
	if rp.emu.Width() != 80 || rp.emu.Height() != 24 {
		t.Fatal("a viewer without a tile claimed the owner's size")
	}
	rp.region = Region{W: 53, H: 3}
	wake()
	if rp.resizeTimer != nil {
		defer rp.resizeTimer.Stop()
	}
	if rp.emu.Width() != 53 || rp.emu.Height() != 40 || rp.pendingRows != 1 || rp.pendingCols != 53 {
		t.Fatalf("viewer draws %dx%d and requests %dx%d", rp.emu.Width(), rp.emu.Height(), rp.pendingCols, rp.pendingRows)
	}
}

func TestShortTileOffscreenAndBack(t *testing.T) {
	p := NewParkedPane(PaneConfig{Name: "seat"}, 6, 49)
	ui, _ := simTUI(t, 49, 10, p)
	check := func(stage string, w int) {
		t.Helper()
		if c, r := p.emuSize(); c != w || r != 40 {
			t.Errorf("%s: got %dx%d, want %dx40", stage, c, r, w)
		}
	}
	ui.applyLayout()
	check("drawn", 49)
	ui.layoutState.Hidden = map[string]bool{"seat": true}
	p.setStrip([]string{"one item"})
	ui.applyLayout()
	if len(ui.plan.Panes) != 0 {
		t.Fatal("a hidden pane took a grid slot")
	}
	check("hidden", 80)
	p.emu.Write([]byte("\x1b[?1049h"))
	p.checkAltScreenTransition()
	check("hidden fullscreen", 80)
	p.emu.Write([]byte("\x1b[?1049l"))
	p.checkAltScreenTransition()
	check("hidden inline", 80)
	if rows, _, _ := p.stripRequest(); rows != 0 {
		t.Errorf("hidden pane still reserves a strip in %d rows", rows)
	}
	delete(ui.layoutState.Hidden, "seat")
	ui.applyLayout()
	check("same tile after showing", 49)
}

func TestShortTileCrowdedSend(t *testing.T) {
	for _, rows := range []int{6, 7} {
		t.Run("claude", func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				body := strings.Repeat("work item ", 60)
				f := &pkinFake{body: body, after: "❯ ", takes: func(int) bool { return true }}
				p, _ := pkinSendRigSized(t, f, 49, 40)
				p.ResizeExact(rows, 49)
				f.paint("❯ ")
				app := &TUI{panes: []PaneView{p}}
				v := v69Send(t, app, p.name, body, true)
				if v.Delivery != DeliveryDelivered || f.enters.Load() != 1 {
					t.Fatalf("%d visible rows: %+v, %d Enters", rows, v, f.enters.Load())
				}
			})
		})
		for _, tc := range []struct {
			family, prefix, glyph string
			cols                  int
		}{
			{"codex", "local-codex-0170-w40-", "› ", 40},
			{"generic", "local-agy-1512-w33-", "> ", 33},
			{"opencode", "local-opencode-w47-", "", 47},
		} {
			t.Run(tc.family, func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					idle := agentCapture(t, tc.prefix+"idle")
					app, p, f, _ := narrowRig(t, tc.family, idle, tc.cols)
					p.ResizeExact(rows, tc.cols)
					f.paint(idle)
					body := "fix tests"
					if tc.family == "opencode" {
						body = "[from agent] a short test line, typed and not sent"
						f.shows = agentCapture(t, tc.prefix+"short")
						f.after = agentCapture(t, tc.prefix+"working")
						f.key = func(key string) {
							if key == body {
								f.paint(f.shows)
							}
						}
					} else {
						f.shows = agentCapture(t, tc.prefix+"draft")
						f.after = tc.glyph + body + "\n\n" + idle
					}
					v := v69Send(t, app, p.name, body, true)
					if c, r := p.emuSize(); c != tc.cols || r != 40 || v.Delivery != DeliveryDelivered || f.enters.Load() != 1 {
						t.Fatalf("%d visible rows, %dx%d: %+v, %d Enters", rows, c, r, v, f.enters.Load())
					}
				})
			})
		}
	}
}

func TestShortTileEnter(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		const body = "one withheld message"
		for _, draft := range []string{"", body + " edited", body} {
			p, child, _, _ := withheldKeyRig(t, body)
			p.ResizeExact(6, 80)
			rule := strings.Repeat("─", 80)
			// A fullscreen program clips at the bottom instead of scrolling
			// its own lower border into view.
			rows := []string{"✻ Done.", "", "", "", rule, "❯ " + draft, rule, "  ⏵⏵ bypass permissions on", ""}
			_, h := p.emuSize()
			lvxwPaint(p, rows[:min(len(rows), h)])
			v := keystrokePane(p, "enter", lzbuSuper)
			synctest.Wait()
			want, enters := DeliveryNotDelivered, int32(0)
			if draft == body {
				want, enters = DeliveryDelivered, 1
			}
			if v.Outcome != want || child.enters.Load() != enters {
				t.Fatalf("draft %q: %+v, %d Enters", draft, v, child.enters.Load())
			}
		}
	})
}

// A pane that cannot take its resize on hide will never reach Pane.Render.
func TestShortTileHiddenResizeRetriesWithoutDrawing(t *testing.T) {
	p := NewParkedPane(PaneConfig{Name: "seat"}, 7, 21)
	ui, _ := simTUI(t, 49, 10, p)
	ui.layoutState.Hidden = map[string]bool{"seat": true}
	// Start with an unchanged outer screen so only the frame retry runs.
	ui.lastW, ui.lastH = ui.screen.Size()
	p.pendingResize = &[2]int{}
	ui.renderFrame()
	if c, r := p.emuSize(); p.pendingResize != nil || c != 80 || r != 40 {
		t.Fatalf("pending hidden resize at %dx%d, pending=%v", c, r, p.pendingResize)
	}
}

func TestShortTileViewerShowsLastInlineRow(t *testing.T) {
	rp := NewRemotePane("seat", "peer", nil, nil, 49, 9)
	rp.region = Region{W: 49, H: 11}
	if _, h := rp.region.TerminalSize(); h != 9 || rp.emu.Height() != 40 {
		t.Fatalf("viewer tile %d, terminal %d", h, rp.emu.Height())
	}
	rp.emu.Write([]byte(strings.Repeat("older\r\n", 12) + "prompt"))
	_, s := simTUI(t, 49, 11)
	rp.Render(s, false, false, 1, Selection{})
	s.Show()
	if got := screenRows(t, s)[9]; got != "prompt" {
		t.Fatalf("last visible row %q, want prompt", got)
	}
}
