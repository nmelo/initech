package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// The footer corpus (ini-2tec): every live footer shape captured, read in
// one table. A new footer report is turned into a test by adding its rows to
// testdata/footer_corpus (or naming an existing fixture) and a line here.
//
// Corpus files hold the input box and the rows under it; the loader puts one
// blank row above them for the transcript a real pane has there, and takes
// the pane's width from the box's bottom rule, which spans the pane.
//
// Sources: Claude Code 2.1.310 screens on Haiku (claude --model haiku), this
// rig's live Opus, Sonnet and Fable panes read with initech peek, and
// the chief of staff's pa pane (rows relayed on the bead). Account names are replaced by
// a placeholder of the same length.

func corpusFooter(t *testing.T, name string) ([]string, int) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "footer_corpus", name))
	if err != nil {
		t.Fatal(err)
	}
	rows := append([]string{""}, strings.Split(strings.TrimRight(string(b), "\n"), "\n")...)
	width := 0
	for _, r := range rows {
		if t := strings.TrimSpace(r); t != "" && strings.Trim(t, "─") == "" {
			width = max(width, utf8.RuneCountInString(t))
		}
	}
	return rows, width
}

func TestFooterCorpus_EveryCapturedShapeReadsWhatItShows(t *testing.T) {
	i, s := l6omInt, l6omStr
	zero := i(0)
	none := func(ctx *int, model, user *string) Footer { return Footer{ctx, zero, zero, zero, model, user} }
	cases := []struct {
		name string
		want Footer
	}{
		// The input box's top rule carries the session name (ini-2tec).
		{"cosrig_pa_w94.txt", none(i(73), s("Opus 5.5"), s("Second"))},
		{"haiku310_label_pa_w94.txt", none(i(0), s("Haiku 5.5"), s("Second"))},
		{"haiku310_label_accountant_w94.txt", none(i(0), s("Haiku 5.5"), s("Second"))},
		{"haiku310_label_pa_w40.txt", none(i(0), s("Haiku 5.5"), s("Second"))},
		// north's and eastrig's supers (rows relayed on the bead): a model
		// segment with a suffix, and background work on the mode line.
		{"north_1m_3shells_w118.txt", Footer{i(46), i(3), zero, zero, s("Opus 5.5 (1M context)"), s("Second")}},
		{"eastrig_1m_2monitors_w109.txt", Footer{i(46), zero, i(2), zero, s("Opus 5.5 (1M context)"), s("Second")}},
		// eastrig (54 columns) and north's other panes: no branch segment,
		// "0%", a two-word label, the 1M-context model cut and uncut.
		{"eastrig_opus_1shell_w54.txt", Footer{i(39), i(1), zero, zero, s("Opus 5.5"), s("Second")}},
		{"eastrig_fable_idle_w54.txt", none(i(46), s("Fable 5.1"), s("Second"))},
		{"eastrig_sonnet_nobranch_w54.txt", none(i(0), s("Sonnet 5.5"), s("Second"))},
		{"north_super_label_w118.txt", Footer{i(46), i(3), zero, zero, s("Opus 5.5 (1M context)"), s("Second")}},
		{"north_video_1m_cut_w89.txt", none(i(32), s("Opus 5.5 (1M context)"), s("Second"))},
		{"north_qa4_sonnet_nobranch_w90.txt", Footer{i(43), i(1), zero, zero, s("Sonnet 5.5"), s("Second")}},
		// Relayed footer rows below a reconstructed empty box. The north
		// report quotes only the mode row. Cmorig's narrow panes cut the
		// agent hint; eastrig's wider pane shows it in full.
		{"north_video_auto_monitor.txt", Footer{nil, zero, i(1), zero, nil, nil}},
		{"cmorig_eng1_bypass_agent.txt", Footer{i(49), nil, nil, zero, s("Fable 5.2"), s("Second")}},
		{"cmorig_pa_bypass_agent.txt", Footer{i(51), nil, nil, zero, s("Sonnet 5.5"), s("Second")}},
		{"eastrig_eng9_bypass_agent.txt", none(i(17), s("Opus 5.5"), s("Second"))},
		// This rig's live panes, about 58 and 75 columns, bypass mode.
		{"fleet_qa1.txt", none(i(42), s("Sonnet 5.5"), s("Second"))},
		{"fleet_super.txt", Footer{i(22), zero, i(1), zero, s("Opus 5.5"), s("Second")}},
		{"fleet_pm.txt", none(i(60), s("Fable 5.1"), s("Second"))},
		{"fleet_shipper.txt", none(i(36), s("Opus 5.5"), s("Second"))},
		{"fleet_eng1.txt", none(i(0), s("Opus 5.5"), s("Second"))},
		{"fleet_eng2.txt", none(i(54), s("Opus 5.5"), s("Second"))},
		{"fleet_eng4.txt", none(i(0), s("Opus 5.5"), s("Second"))},
		// eastrig eng6, a 32-column pane held "modal open" by a dialog latch
		// that never cleared (ini-gav); the mode line is cut after "· 1".
		{"eastrig_eng6_latched_w32.txt", Footer{i(60), nil, nil, zero, s("Opus 5.5"), s("Second2")}},
		// Claude Code 2.1.312 on Haiku, 36 columns (ini-gav): a background
		// shell, then two shells and a background subagent listed below.
		{"haiku312_bgshell_w36.txt", Footer{i(6), i(1), zero, zero, s("Haiku 5.5"), s("Other")}},
		{"haiku312_subagent_w36.txt", Footer{i(6), i(2), zero, i(1), s("Haiku 5.5"), s("Other")}},
		// 2.1.312, 49 columns, busy (ini-dmi): Claude's "paste again to
		// expand" hint in place of the mode line under a collapsed paste, so
		// no counts are shown; this fleet's busy super and pm.
		{"haiku312_busy_collapsed_w49.txt", Footer{i(7), nil, nil, nil, s("Haiku 5.5"), s("Second")}},
		{"fleet312_super_busy_w49.txt", Footer{i(61), zero, i(1), zero, s("Opus 5.5"), s("Other")}},
		{"fleet312_pm_busy_w49.txt", none(i(51), s("Fable 5.1"), s("Other"))},
		// 2.1.312, a session named "pa" at its prompt, the input box holding
		// a short, a 300-character and a two-line body at 32, 40 and 80
		// columns (ini-cnp).
		{"haiku312_label_short_w32.txt", none(i(5), s("Haiku 5.5"), s("Other"))},
		{"haiku312_label_long_w32.txt", none(i(0), s("Haiku 5.5"), s("Other"))},
		{"haiku312_label_two_w32.txt", none(i(5), s("Haiku 5.5"), s("Other"))},
		{"haiku312_label_short_w40.txt", none(i(5), s("Haiku 5.5"), s("Other"))},
		{"haiku312_label_long_w40.txt", none(i(0), s("Haiku 5.5"), s("Other"))},
		{"haiku312_label_two_w40.txt", none(i(5), s("Haiku 5.5"), s("Other"))},
		{"haiku312_label_short_w80.txt", none(i(5), s("Haiku 5.5"), s("Other"))},
		{"haiku312_label_long_w80.txt", none(i(0), s("Haiku 5.5"), s("Other"))},
		{"haiku312_label_two_w80.txt", none(i(5), s("Haiku 5.5"), s("Other"))},
		// 2.1.312 on Haiku, 32 and 80 columns: an empty box at rest, one line
		// and a two-line paste waiting unsent, and a turn running (ini-b5w).
		{"haiku312_state_idle_w32.txt", none(i(0), s("Haiku 5.5"), s("Acct"))},
		{"haiku312_state_idle_w80.txt", none(i(0), s("Haiku 5.5"), s("Acct"))},
		{"haiku312_state_pending1_w32.txt", none(i(0), s("Haiku 5.5"), s("Acct"))},
		{"haiku312_state_pending1_w80.txt", none(i(0), s("Haiku 5.5"), s("Acct"))},
		{"haiku312_state_pending2_w32.txt", none(i(4), s("Haiku 5.5"), s("Acct"))},
		{"haiku312_state_pending2_w80.txt", none(i(4), s("Haiku 5.5"), s("Acct"))},
		{"haiku312_state_running_w32.txt", none(i(5), s("Haiku 5.5"), s("Acct"))},
		{"haiku312_state_running_w80.txt", none(i(5), s("Haiku 5.5"), s("Acct"))},
		// 2.1.312, bypass mode, the input box back after the rm safety prompt
		// blocked itself (ini-82c.1).
		{"haiku312_rm_guard_autodenied_w80.txt", none(i(7), s("Haiku 5.5"), s("Second"))},
		{"haiku312_rm_guard_autodenied_w32.txt", none(i(7), s("Haiku 5.5"), s("Second"))},
		// 2.1.316 on Haiku, one session at 120 and 29 columns (ini-484): the
		// shape Claude cuts a full grid's panes to. Led by the branch, the
		// cut falls inside the account name, so only the model reads; the
		// transcript gives the context (session_context.go). Without the
		// branch the cut falls after the percent, which reads.
		// Claude Code on Haiku, bypass mode, after the rm safety prompt
		// blocked itself (ini-6if): the box and footer are back. The open
		// prompt's screens are not at rest, so they live in testdata/ beside
		// haiku312_rm_guard_prompt_*, not in this corpus.
		{"haiku6if_prompt_rm_after_w100.txt", none(i(7), s("Haiku 5.5"), s("Personal"))},
		{"haiku316_branch_w120.txt", none(i(7), s("Haiku 5.5"), s("Second"))},
		{"haiku316_branch_cut_w29.txt", none(nil, s("Haiku 5.5"), nil)},
		{"haiku316_cut_w29.txt", none(i(7), s("Haiku 5.5"), s("Second"))},
	}
	for _, c := range cases {
		rows, width := corpusFooter(t, c.name)
		l6omSame(t, c.name, parseFooter(rows, width), c.want)
		checkDraftFooter(t, c.name, rows, width)
		checkJobFooter(t, c.name, rows, width, c.want)
	}
}

// The whole-screen fixtures from earlier reports stay in the corpus: wide and
// narrow, with and without the branch, cut after and inside the percent, the
// mode line whole, at the edge, cut, and with work.
func TestFooterCorpus_TheEarlierScreensStillRead(t *testing.T) {
	i, s := l6omInt, l6omStr
	zero := i(0)
	h, p, sec := s("Haiku 5.5"), s("Personal"), s("Second")
	cases := []struct {
		file  string
		width int
		want  Footer
	}{
		{"haiku310_footer_idle.txt", 160, Footer{zero, zero, zero, zero, h, p}},
		{"haiku310_footer_shell.txt", 160, Footer{i(8), i(1), zero, zero, h, p}},
		{"haiku310_footer_shell_monitor.txt", 160, Footer{i(8), i(1), i(1), zero, h, p}},
		{"haiku310_footer_bgagent.txt", 160, Footer{i(9), i(1), i(1), i(1), h, p}},
		{"haiku310_footer_narrow40.txt", 40, Footer{i(8), i(1), zero, zero, h, p}},
		{"haiku310_footer_bgagent_narrow40.txt", 40, Footer{i(9), i(1), nil, i(1), h, p}},
		{"haiku310_branch_idle.txt", 160, Footer{zero, zero, zero, zero, h, sec}},
		{"haiku310_branch_shell.txt", 160, Footer{i(5), i(1), zero, zero, h, sec}},
		{"haiku310_branch_idle_w40.txt", 40, Footer{zero, zero, zero, zero, h, sec}},
		{"haiku310_branch_shell_w40.txt", 40, Footer{i(5), i(1), zero, zero, h, sec}},
		{"haiku310_branch_idle_w39.txt", 39, Footer{zero, zero, zero, zero, h, sec}},
		{"haiku310_branch_idle_w38.txt", 38, Footer{zero, zero, zero, zero, h, sec}},
		{"haiku310_branch_idle_w37.txt", 37, Footer{zero, zero, zero, zero, h, sec}},
		{"haiku310_branch_idle_w36.txt", 36, Footer{nil, zero, zero, zero, h, nil}},
		{"haiku310_branch_idle_w34.txt", 34, Footer{nil, zero, zero, zero, h, nil}},
		{"haiku310_branch_shell_w34.txt", 34, Footer{nil, i(1), zero, zero, h, nil}},
		{"haiku310_landing_shell.txt", 160, Footer{i(6), i(1), zero, zero, h, sec}},
		{"haiku310_compacted.txt", 160, Footer{i(0), zero, zero, zero, h, sec}},
	}
	for _, c := range cases {
		rows := lvxwFixture(t, c.file)
		l6omSame(t, c.file, parseFooter(rows, c.width), c.want)
		checkDraftFooter(t, c.file, rows, c.width)
		checkJobFooter(t, c.file, rows, c.width, c.want)
	}
}

// A rule with a label is the input box only as its TOP rule, with the label
// short and at the end; a rule with other text, or text across it, is not.
func TestFooterCorpus_OnlyAShortEndLabelMakesARule(t *testing.T) {
	foot := []string{"  ⎇ main │ Opus 5.5 │ Work │ 12% │ 1%", "  ⏸ manual mode on"}
	frame := func(top string) []string {
		return append([]string{"", top, "❯ ", strings.Repeat("─", 60)}, foot...)
	}
	read := frame(strings.Repeat("─", 54) + " pa ─")
	if f := parseFooter(read, 60); l6omShow(f.ContextPercent) != "12" {
		t.Errorf("labelled top rule: context %s, want 12", l6omShow(f.ContextPercent))
	}
	for _, top := range []string{
		strings.Repeat("─", 20) + " some words in the middle " + strings.Repeat("─", 14),
		strings.Repeat("─", 54) + " pa │",
		"── " + strings.Repeat("x", 50) + " ─",
		// A short rule before a long label is text, not a rule.
		strings.Repeat("─", 8) + " " + strings.Repeat("x", 35) + " ─",
	} {
		if f := parseFooter(frame(top), 60); f.ContextPercent != nil {
			t.Errorf("%q read as the box's rule", top)
		}
	}
	// The bottom rule is never labelled.
	rows := []string{"", strings.Repeat("─", 60), "❯ ", strings.Repeat("─", 54) + " pa ─", foot[0], foot[1]}
	if f := parseFooter(rows, 60); f.ContextPercent != nil {
		t.Error("a labelled bottom rule read as the box")
	}
}
