package tui

import (
	"github.com/nmelo/initech/internal/rignumbers"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

// ini-fed0: the rig panel's title row and agents box. Every clock here is a
// fixed instant; nothing waits.

var panelNow = time.Date(2026, 11, 5, 10, 10, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return panelNow.Add(-d) }

func TestPanelTitle_CountsEachAlarmWithItsIDs(t *testing.T) {
	beads := []panelBead{
		{ID: "ini-n1", Status: "waiting_on_nelson"},
		{ID: "ini-b1", Status: "blocked"},
		{ID: "ini-s1", Status: "in_progress", LastMoved: ago(25 * time.Minute)},
		{ID: "ini-f1", Status: "in_progress", LastMoved: ago(5 * time.Minute)},
		{ID: "ini-c1", Status: "closed", LastMoved: ago(3 * time.Hour)},
	}
	agents := []panelAgent{
		{Name: "eng4", Alive: true, State: StateWaitingInput},
		{Name: "pm", Alive: true, State: StateRunning},
		{Name: "qa3", Alive: true, Suspended: true, State: StateSuspended},
		{Name: "eng9", Alive: false, State: StateDead},
	}
	title := panelTitleOf(beads, agents, panelNow, rignumbers.NoMoveAfter)
	got := map[string]string{}
	for _, a := range title.Alarms {
		got[a.Label] = strings.Join(a.Names, ",")
	}
	want := map[string]string{"on Nelson": "ini-n1", "blocked": "ini-b1", "stale 20m": "ini-s1", "prompts": "eng4"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if title.Awake != 2 || title.Suspended != 1 {
		t.Fatalf("awake %d suspended %d, want 2 and 1 (the dead one is neither)", title.Awake, title.Suspended)
	}
	line, spans := panelTitleText(title, 0)
	if !strings.HasPrefix(line, "on Nelson 1 ini-n1 · blocked 1 ini-b1 · stale 20m 1 ini-s1 · prompts 1 eng4 · 2 awake · 1 suspended") {
		t.Fatalf("title %q", line)
	}
	if k := spanAt(spans, strings.Index(line, "prompts")); k != "yellow" {
		t.Errorf("prompts is %q, want yellow", k)
	}
	if k := spanAt(spans, 0); k != "red" {
		t.Errorf("a non-zero alarm is %q, want red", k)
	}
}

func spanAt(spans []panelSpan, at int) string {
	for _, s := range spans {
		if at >= s.from && at < s.to {
			return s.kind
		}
	}
	return ""
}

// TestPanelTitle_AZeroIsDimAndTheFoldDropsIDs: nothing to say is said quietly,
// and a narrow screen keeps the counts.
func TestPanelTitle_AZeroIsDimAndTheFoldDropsIDs(t *testing.T) {
	title := panelTitleOf([]panelBead{{ID: "ini-b1", Status: "blocked"}}, nil, panelNow, rignumbers.NoMoveAfter)
	line, spans := panelTitleText(title, 0)
	if k := spanAt(spans, 0); k != "dim" {
		t.Errorf("on Nelson 0 is %q, want dim", k)
	}
	folded, _ := panelTitleText(title, 1)
	if strings.Contains(folded, "ini-b1") || !strings.Contains(folded, "blocked 1") || !strings.Contains(line, "ini-b1") {
		t.Fatalf("full %q folded %q", line, folded)
	}
}

func TestPanelAge(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second: "0m", 2 * time.Minute: "2m", 26 * time.Minute: "26m",
		64 * time.Minute: "1h04m", 138 * time.Minute: "2h18m",
	} {
		if got := panelAge(ago(d), panelNow); got != want {
			t.Errorf("%s -> %q, want %q", d, got, want)
		}
	}
	if panelAge(time.Time{}, panelNow) != "" {
		t.Error("an unknown start printed a time")
	}
}

// TestPanelColumns_AwakeOnlyInOrderAndTheAttentionRule: suspended and dead
// agents are no rows; a prompt, or a bead held quiet 20 minutes, goes right.
func TestPanelBeadCell(t *testing.T) {
	if got := panelBeadCell(panelAgent{Bead: "ini-p1x", BeadStatus: "in_progress"}); got != "▶ ini-p1x" {
		t.Fatalf("got %q", got)
	}
	if got := panelBeadCell(panelAgent{Bead: "ini-p1x", BeadStatus: "waiting_for_release"}); got != "◆ ini-p1x" {
		t.Fatalf("waiting_for_release got %q, want ◆ ini-p1x", got)
	}
	if got := panelBeadCell(panelAgent{}); got != "—" {
		t.Fatalf("no bead got %q", got)
	}
}

// renderPanelCapture draws the panel for agents and beads on a w x 40 screen
// and returns its rows, so a test reads what the operator would.
func renderPanelCapture(t *testing.T, w int, agents []panelAgent, beads []panelBead, moved ...movedBead) []string {
	t.Helper()
	return renderPanelCaptureRows(t, w, panelDefaultRows, agents, beads, moved...)
}

// renderPanelCaptureRows is renderPanelCapture with the boxes rows tall.
func renderPanelCaptureRows(t *testing.T, w, boxRows int, agents []panelAgent, beads []panelBead, moved ...movedBead) []string {
	t.Helper()
	tui := newTestTUI()
	tui.panelMoved = moved
	tui.projectName = "initech"
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(scr.Fini)
	scr.SetSize(w, 40)
	tui.screen = scr
	tui.planTop = 1 + 1 + boxRows + 1
	tui.drawRigPanel(panelNow, agents, beads)
	tui.renderProjectBadge() // Render draws it over row 0 after the panel.
	scr.Show()
	cells, cw, _ := scr.GetContents()
	var rows []string
	for y := 0; y < tui.planTop; y++ {
		var b strings.Builder
		for x := 0; x < cw; x++ {
			c := cells[y*cw+x]
			if len(c.Runes) > 0 {
				b.WriteRune(c.Runes[0])
			} else {
				b.WriteRune(' ')
			}
		}
		rows = append(rows, strings.TrimRight(b.String(), " "))
	}
	return rows
}

var panelQuiet = []panelAgent{
	{Name: "super", Alive: true, State: StateBackground, Since: ago(26 * time.Minute)},
	{Name: "pm", Alive: true, State: StateRunning, Since: ago(2 * time.Minute), Bead: "ini-p1x", BeadStatus: "in_progress"},
	{Name: "eng1", Alive: true, State: StateIdle, Since: ago(64 * time.Minute)},
	{Name: "eng4", Alive: true, State: StateBackground, Since: ago(11 * time.Minute), Bead: "ini-nxyf", BeadStatus: "in_progress"},
	{Name: "qa1", Alive: true, Suspended: true, State: StateSuspended},
}

// TestRigPanel_TheQuietCaptureAt120 is m1-quiet's title row and agents box,
// with the quiet counts in the header and the working agents longest first.
func TestRigPanel_TheQuietCaptureAt120(t *testing.T) {
	rows := renderPanelCapture(t, 120, panelQuiet, nil)
	t.Logf("\n%s", strings.Join(rows, "\n"))
	if !strings.HasPrefix(rows[0], " initech") || !strings.HasSuffix(rows[0], "on Nelson 0 · blocked 0 · stale 20m 0 · prompts 0 · 4 awake · 1 idle · 1 suspended") {
		t.Fatalf("title row %q", rows[0])
	}
	if !strings.Contains(rows[1], "agents · 3 working · 0 holding") || !strings.Contains(rows[1], "moved 30m") {
		t.Fatalf("box labels %q", rows[1])
	}
	want := []string{"○ super  background  26m  —", "○ eng4   background  11m  ▶ ini-nxyf", "● pm     running      2m  ▶ ini-p1x"}
	for i, w := range want {
		if !strings.Contains(rows[2+i], w) {
			t.Errorf("row %d = %q, want %q in it", i, rows[2+i], w)
		}
	}
	for _, r := range rows {
		if rowOf([]string{"", r}, "qa1") > 0 || rowOf([]string{"", r}, "eng1") > 0 || strings.Contains(r, "needs attention") {
			t.Fatalf("an idle or suspended agent drawn by name, or the old label: %q", r)
		}
	}
}

// TestRigPanel_AnAgentAtAPromptWithABeadIsInSectionTwo is m3-trouble's agents
// box: the working agent first, the one at its prompt under it, marked.
func TestRigPanel_AnAgentAtAPromptWithABeadIsInSectionTwo(t *testing.T) {
	agents := []panelAgent{
		{Name: "super", Alive: true, State: StateRunning, Since: ago(time.Minute)},
		{Name: "eng4", Alive: true, State: StateWaitingInput, Since: ago(41 * time.Minute), Bead: "h.76.2", BeadStatus: "in_progress"},
	}
	rows := renderPanelCapture(t, 120, agents, nil)
	t.Logf("\n%s", strings.Join(rows, "\n"))
	if rowOf(rows, "super") != 2 || rowOf(rows, "eng4") != 3 || !strings.Contains(rows[3], "prompt") || !strings.Contains(rows[3], "h.76.2") {
		t.Fatalf("super working first, eng4 at its prompt under it:\n%s", strings.Join(rows, "\n"))
	}
	if !strings.Contains(rows[0], "prompts 1 eng4") || !strings.Contains(rows[1], "1 working · 1 holding") {
		t.Fatalf("title %q, box %q", rows[0], rows[1])
	}
}

// TestRigPanel_NarrowFoldsTheTitleAndKeepsTheBeadIDs is the fold at 60: the
// title row loses its ids; the agents box loses its counts, the bead titles
// and the time column, never a bead id while its row is shown.
func TestRigPanel_NarrowFoldsTheTitleAndKeepsTheBeadIDs(t *testing.T) {
	agents := append([]panelAgent(nil), panelQuiet...)
	rows := renderPanelCapture(t, 60, agents, []panelBead{{ID: "ini-b1", Status: "blocked"}})
	t.Logf("\n%s", strings.Join(rows, "\n"))
	if strings.Contains(rows[0], "ini-b1") || !strings.Contains(rows[0], "blocked 1") {
		t.Fatalf("narrow title %q: ids folded, counts kept", rows[0])
	}
	if !strings.Contains(rows[0], "on Nelson 0") || !strings.Contains(rows[0], "prompts 0") {
		t.Fatalf("narrow title %q: the alarms were cut", rows[0])
	}
	for _, id := range []string{"ini-p1x", "ini-nxyf"} {
		found := false
		for _, r := range rows[2:] {
			if strings.Contains(r, id) {
				found = true
			}
		}
		if !found {
			t.Fatalf("narrow agents box dropped the bead id %s:\n%s", id, strings.Join(rows, "\n"))
		}
	}
}

// TestRigPanel_At80TheIDsFoldAndEveryCountAndTheBeadColumnStay is the first
// fold step at 80 columns.
func TestRigPanel_At80TheIDsFoldAndEveryCountAndTheBeadColumnStay(t *testing.T) {
	rows := renderPanelCapture(t, 80, panelQuiet, []panelBead{{ID: "ini-b1", Status: "blocked"}})
	t.Logf("\n%s", strings.Join(rows, "\n"))
	// The badge and the bare line need 84 columns: the suspended count goes
	// whole, never cut mid-word.
	if strings.Contains(rows[0], "ini-b1") || !strings.HasSuffix(rows[0], "prompts 0 · 4 awake") || !strings.Contains(rows[0], "initech") {
		t.Fatalf("title %q: ids folded, the suspended count left out whole, the rest kept", rows[0])
	}
	if i := rowOf(rows, "pm"); i < 0 || !strings.Contains(rows[i], "▶ ini-p1x") {
		t.Fatalf("the bead column stays at 80:\n%s", strings.Join(rows, "\n"))
	}
}

// TestRigPanel_Window2SaysTheMovedBoxIsInWindow1 is AC5: a second window does
// not run the bead poll the moved box is read from, so it says where it is.
func TestRigPanel_Window2SaysTheMovedBoxIsInWindow1(t *testing.T) {
	for _, win := range []string{"", "window-2"} {
		tui := newTestTUI()
		tui.windowID = win
		scr := tcell.NewSimulationScreen("UTF-8")
		if err := scr.Init(); err != nil {
			t.Fatal(err)
		}
		scr.SetSize(120, 40)
		tui.screen = scr
		tui.planTop = 1 + 1 + panelDefaultRows + 1
		tui.drawRigPanel(panelNow, panelQuiet, nil)
		scr.Show()
		cells, cw, _ := scr.GetContents()
		var b strings.Builder
		for y := 0; y < tui.planTop; y++ {
			for x := 0; x < cw; x++ {
				if c := cells[y*cw+x]; len(c.Runes) > 0 {
					b.WriteRune(c.Runes[0])
				}
			}
			b.WriteRune('\n')
		}
		says := strings.Contains(b.String(), "moved 30m is in window 1")
		if win == "" && says {
			t.Error("window 1 says its own moved box is elsewhere")
		}
		if win == "window-2" && !says {
			t.Errorf("window 2 does not say the moved box is in window 1:\n%s", b.String())
		}
		scr.Fini()
	}
}

// TestRigPanel_TheTitleRowCountsHiddenAgents: the overlay's "N visible, M
// hidden" stays on the title row, which is how a second window shows that
// window 1 hid an agent (6M4's propagation check).
func TestRigPanel_TheTitleRowCountsHiddenAgents(t *testing.T) {
	tui, s := newTestTUIWithScreen("eng1", "eng2")
	tui.projectName = "initech"
	tui.layoutState.Overlay = true
	tui.layoutState.Hidden = map[string]bool{"eng1": true}
	tui.applyLayout()
	tui.renderRigPanel(panelNow)
	tui.renderProjectBadge()
	s.Show()
	rows := overlayScreenRows(s)
	if title := string(rows[0]); !strings.Contains(title, "1 visible, 1 hidden") {
		t.Fatalf("title row %q lacks 1 visible, 1 hidden", strings.TrimRight(title, " "))
	}
	tui.layoutState.Hidden = map[string]bool{}
	s.Clear()
	tui.renderRigPanel(panelNow)
	s.Show()
	if title := string(overlayScreenRows(s)[0]); strings.Contains(title, "hidden") {
		t.Fatalf("with nothing hidden the title row reads %q", strings.TrimRight(title, " "))
	}
}

// TestRigPanel_TheMovedBoxDrawsItsTree is AC1's capture: m2's shape at 120.
func TestRigPanel_TheMovedBoxDrawsItsTree(t *testing.T) {
	rows := renderPanelCaptureRows(t, 160, 12, panelQuiet, nil, busyBeads()...)
	t.Logf("\n%s", strings.Join(rows, "\n"))
	all := strings.Join(rows, "\n")
	for _, want := range []string{"▶ h.pnxg", "Today", "1/7", "◎ h.78", "Detections", "qa", "1m",
		"▶ h.76", "▶ h.76.1", "commit", "▶ h.71", "Release", "initech", "☾ h.dcz9"} {
		if !strings.Contains(all, want) {
			t.Errorf("the moved box lacks %q", want)
		}
	}
	for _, gone := range []string{"h.old", "h.arch", "h.71.4"} {
		if strings.Contains(all, gone) {
			t.Errorf("the moved box shows %s, closed or archived", gone)
		}
	}
	// h.76.1 sits two deeper than h.pnxg.
	var top, nested int
	runeAt := func(r, sub string) int {
		if i := strings.Index(r, sub); i >= 0 {
			return len([]rune(r[:i]))
		}
		return -1
	}
	for _, r := range rows {
		if i := runeAt(r, "▶ h.pnxg"); i >= 0 {
			top = i
		}
		if i := runeAt(r, "▶ h.76.1"); i >= 0 {
			nested = i
		}
	}
	if nested-top != 4 {
		t.Errorf("h.76.1 is indented %d past h.pnxg, want 4", nested-top)
	}
}
