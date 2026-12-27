package tui

import (
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/nmelo/initech/internal/config"
)

type agentReader uint8

const (
	noAgentReader agentReader = iota
	codexReader
	agyReader
	grokReader
)

// Select the program from the launch configuration. Pane names and transcript
// text are user controlled and do not identify the executable.
func (p *Pane) agentReader() agentReader {
	switch p.agentType {
	case config.AgentTypeCodex:
		return codexReader
	case config.AgentTypeGeneric:
		if config.IsGrokCommand(p.cfg.Command) {
			return grokReader
		}
		if len(p.cfg.Command) > 0 {
			switch filepath.Base(p.cfg.Command[0]) {
			case "agy", "agy.exe":
				return agyReader
			}
		}
	}
	return noAgentReader
}

// agentFolderTrust is the dialog name a seat's reader gives its folder trust
// prompt: an agent's key is never delivered there (keystrokeAgentTrust).
const agentFolderTrust = "folder trust"

// codexShortcuts is Codex's own help, which the operator opens and which asks
// nothing.
const codexShortcuts = "shortcuts"

// codexHooksReview is Codex's question whether hooks that are new or changed
// may run, which they do outside its sandbox: the question itself, and the list
// behind its "Review hooks".
const codexHooksReview = "hooks review"

type agentFrame struct {
	screen        []string // the whole screen, for a Claude box only (boxText.frame)
	box           bool
	draft         string
	draftRows     []string
	visibleRows   []string // draft without the prompt and padding, preserving indentation
	paddedRows    []string // right padding distinguishes a wrap from a break in the draft
	codexScrolled bool     // ↑ at the right edge of Codex’s prompt row
	draftHidden   int      // hidden rows: agy's count, or a lower bound of one for Grok's scroll thumb
	queued        []string
	nextTool      bool // Codex will submit these items at its next tool call.
	busy, dialog  bool
	dialogName    string
	overlay       bool   // a question, or the unsettled shape of one, is drawn over a live input box
	writes        uint64 // the screen writes this frame was read at (readAgentFrame)
	// menuFilter is the text in agy's input box above its open slash menu,
	// the text the menu filters on ("" when no menu is open).
	menuFilter string
	native     int
	transcript []string

	background        int  // Codex's terminals still running behind the turn
	codexCut          bool // spinner cut before its time
	codexElapsed      time.Duration
	codexElapsedKnown bool // a complete timer, including 0s
}

func (f agentFrame) free() bool { return f.box && !f.busy && !f.dialog && f.draft == "" }

// Preserve the original rows for exact comparisons. A blank in the last
// column can only be judged once we know what starts the next row.
func (f *agentFrame) setDraft(rows []string) {
	f.paddedRows = slices.Clone(rows)
	f.visibleRows = make([]string, len(rows))
	for i, row := range rows {
		f.visibleRows[i] = strings.TrimRight(row, " ")
		rows[i] = strings.TrimSpace(row)
	}
	f.draftRows = rows
	f.draft = strings.TrimSpace(strings.Join(f.draftRows, " "))
}

func (r agentReader) read(rows []string) agentFrame {
	height := len(rows)
	for len(rows) > 0 && strings.TrimSpace(rows[len(rows)-1]) == "" {
		rows = rows[:len(rows)-1]
	}
	// A cropped Grok trust question can be the only row.
	if r == grokReader {
		return readGrokFrame(rows)
	}
	if len(rows) < 2 {
		return agentFrame{}
	}
	if r == agyReader {
		return readAgyFrame(rows)
	}
	if r == codexReader {
		return readCodexFrame(rows, len(rows) < height)
	}
	return agentFrame{}
}

// codexNoticeRow reports one of the status notices Codex draws between its
// progress row and its composer: a row that starts with ⚠ once trimmed, such
// as "⚠ weekly limit: 11% left · /status" or, near the limit, "⚠ weekly
// limit: only 5% left · /status" (ini-bvjy). The walk to a queue steps
// over these and blank rows.
func codexNoticeRow(row string) bool {
	return strings.HasPrefix(strings.TrimSpace(stripBraille(row)), "⚠")
}

// codexHint is the placeholder Codex draws in an empty composer.
const codexHint = "Ask Codex to do anything"

// agyHint is the placeholder agy draws in an empty input box.
const agyHint = "Auto mode: edits & safe commands auto-approved (shift+tab to cycle)"

// minHintPrefix is the shortest cut-off placeholder read as the placeholder:
// "Auto mode:" and "Ask Codex " are ten characters; a shorter start is too
// likely to be a real draft.
const minHintPrefix = 10

// codexHintOnly reports a composer that holds only Codex's placeholder: the
// whole hint, or in a narrow pane the hint cut at the right edge on its one
// row (cut bare, "Ask Codex to do anythin" at 26 columns, or with "…").
// Every row below it must be blank.
func codexHintOnly(box []string) bool {
	for _, row := range box[1:] {
		if row != "" {
			return false
		}
	}
	cut := strings.TrimSuffix(box[0], "…")
	return box[0] == codexHint || (len(cut) >= minHintPrefix && strings.HasPrefix(codexHint, cut))
}

// agyHintOnly reports an input box that holds only agy's placeholder: the
// whole hint, or the hint agy cuts with "..." when the pane is narrower than
// it ("Auto mode: edits & safe com..." at 33 columns).
func agyHintOnly(draft string) bool {
	if draft == agyHint {
		return true
	}
	cut, ok := strings.CutSuffix(draft, "...")
	return ok && len(cut) >= minHintPrefix && strings.HasPrefix(agyHint, cut)
}

// codexComposer returns the prompt and the exclusive end of its input.
// Codex 0.177 draws either two horizontal rules or blank padding. The
// status block below that boundary is configurable, and may be absent.
// Never search past a malformed prompt for an older turn in the transcript.
func codexComposer(rows []string, bottomBlank bool) (int, int) {
	i := len(rows) - 1
	for i >= 0 && !strings.HasPrefix(stripBraille(rows[i]), codexComposerPrefix) {
		i--
	}
	if i < 0 || codexTrustOption.MatchString(rows[i]) || (i > 0 && codexTrustOption.MatchString(rows[i-1])) {
		return -1, -1
	}
	ruled := i > 0 && agyRule(rows[i-1])
	end := -1
	for j := i + 1; j < len(rows); j++ {
		line := stripBraille(rows[j])
		if agyRule(line) {
			if !ruled || strings.TrimSpace(line) != strings.TrimSpace(rows[i-1]) {
				return -1, -1
			}
			return i, j
		}
		if strings.TrimSpace(line) == "" {
			// Keep internal blank lines in a multi-paragraph draft.
			if !ruled {
				end = j
			}
			continue
		}
		if strings.HasPrefix(line, "  ") {
			continue
		}
		// Old animated panes draw an unindented status row. A hard
		// wrap at the terminal edge also has no continuation indent.
		if end >= 0 && (strings.HasPrefix(line, "• ") || strings.HasPrefix(line, "◦ ") || rows[i] == "›") {
			return -1, -1
		}
		if end < 0 && (strings.HasSuffix(rows[j-1], " ") || utf8.RuneCountInString(rows[j-1]) != utf8.RuneCountInString(rows[j])) {
			return -1, -1
		}
	}
	if ruled {
		return -1, -1
	}
	if end >= 0 {
		return i, end
	}
	// The compact working captures omit both padding rows. Only the two
	// indented status rows immediately under the prompt remain.
	if n := len(rows); i > 0 && n >= i+3 && strings.TrimSpace(rows[i-1]) != "" &&
		strings.HasPrefix(rows[n-2], "  ") && strings.HasPrefix(rows[n-1], "  ") {
		return i, n - 2
	}
	if strings.HasSuffix(rows[i], "↑") || (bottomBlank && i > 0 && strings.TrimSpace(rows[i-1]) == "") {
		return i, len(rows)
	}
	return -1, -1
}

// codexOptionCursor is the selected row of a numbered question. A user's turn
// has its "›" in the first column, an option never.
var codexOptionCursor = regexp.MustCompile(`^\s+› \d+\. `)

// codexToolQuestion reads a numbered question drawn in place of the input
// box: its key row "enter to submit | esc to cancel" ends the screen, whole or
// wrapped by a narrow pane, below the cursor. Unnamed it read as no box at
// all, and held mail was dropped after emptyBoxHoldBound with nobody told of
// the question. MEASURED, Codex 0.177.3, an MCP tool approval.
func codexToolQuestion(rows []string) (string, bool) {
	for i := len(rows) - 1; i > 0 && i >= len(rows)-3; i-- {
		if !strings.HasPrefix(strings.TrimSpace(rows[i]), "enter to submit") {
			continue
		}
		if !slices.ContainsFunc(rows[:i], codexOptionCursor.MatchString) {
			return "", false
		}
		if strings.Contains(compactPromptText(strings.Join(rows[:i], "\n")), "MCPservertoruntool") {
			return "tool approval", true
		}
		return "", true
	}
	return "", false
}

// codexTrustOption is the first option row of Codex's folder trust prompt,
// the › cursor on it or not. MEASURED, Codex 0.170.
var codexTrustOption = regexp.MustCompile(`^\s*›?\s*1\.\s+Trust and continue\s*$`)

// codexTrustHeader is the prompt's first row; under 14 columns Codex cuts it
// ("Folder acc" at 12), so a top row that is its start, from "Folder a" on,
// counts.
const codexTrustHeader = "Folder access"

// codexTrustQuestion is the prompt's question, compacted (it wraps).
const codexTrustQuestion = "trustthisfolder?"

// The trust prompt replaces the composer. Its header, question or options
// can also be quoted in the transcript above a real composer.
func codexTrustShown(rows []string, prompt int) bool {
	if i := slices.IndexFunc(rows, codexTrustOption.MatchString); i >= 0 && i >= prompt {
		return true
	}
	if prompt >= 0 {
		return false
	}
	top := slices.IndexFunc(rows, func(r string) bool { return strings.TrimSpace(r) != "" })
	if top < 0 {
		return false
	}
	if h := strings.TrimSpace(rows[top]); len(h) >= len("Folder a") && strings.HasPrefix(codexTrustHeader, h) {
		return true
	}
	return strings.Contains(compactPromptText(strings.ToLower(strings.Join(rows, "\n"))), codexTrustQuestion)
}

// codexEndsWith reports a screen whose last words are keys, a menu's key row,
// which a narrow pane wraps over rows.
func codexEndsWith(rows []string, keys string) bool {
	end := ""
	for i := len(rows) - 1; i >= 0; i-- {
		row := strings.TrimSpace(rows[i])
		if row == "" {
			return false
		}
		if end = strings.TrimSpace(row + " " + end); end == keys {
			return true
		}
		if !strings.HasSuffix(keys, end) {
			return false
		}
	}
	return false
}

func readCodexFrame(rows []string, bottomBlank bool) agentFrame {
	last := strings.TrimSpace(rows[len(rows)-1])
	switch last {
	case "enter continue · esc skip":
		return agentFrame{dialog: true, dialogName: "update picker"}
	case "enter continue · esc back", "enter continue · esc back · ⌃c quit":
		return agentFrame{dialog: true, dialogName: agentFolderTrust}
	case "? / esc close":
		return agentFrame{dialog: true, dialogName: codexShortcuts}
	}
	switch {
	case codexEndsWith(rows, "Press enter to confirm or esc to cancel"):
		return agentFrame{dialog: true, dialogName: codexApproval}
	case codexEndsWith(rows, "enter confirm · esc skip"), codexEndsWith(rows, "t trust all · enter review · esc close"):
		return agentFrame{dialog: true, dialogName: codexHooksReview}
	}
	return readCodexBox(rows, bottomBlank)
}

// readCodexLiveBox reads a screen whose input box is known to be there, so that
// a menu's key row at its end is text in the box.
func readCodexLiveBox(rows []string) agentFrame {
	height := len(rows)
	for len(rows) > 0 && strings.TrimSpace(rows[len(rows)-1]) == "" {
		rows = rows[:len(rows)-1]
	}
	if len(rows) < 2 {
		return agentFrame{}
	}
	if len(rows) == height {
		return readCodexBox(rows, false)
	}
	// With the blank row that ends the box. Without it, and no status under it,
	// the last paragraph of the text would be taken for one.
	return readCodexBox(rows[:len(rows)+1], true)
}

func readCodexBox(rows []string, bottomBlank bool) agentFrame {
	if name, ok := codexToolQuestion(rows); ok {
		return agentFrame{dialog: true, dialogName: name}
	}
	i, end := codexComposer(rows, bottomBlank)
	if codexTrustShown(rows, i) {
		return agentFrame{dialog: true, dialogName: agentFolderTrust}
	}
	if i < 0 {
		return agentFrame{}
	}
	row := strings.TrimPrefix(stripBraille(rows[i]), codexComposerPrefix)
	row, scrolled := strings.CutSuffix(row, "↑")
	if scrolled {
		row += " " // the scroll marker occupies the right margin
	}
	box := []string{strings.TrimPrefix(row, " ")}
	for _, line := range rows[i+1 : end] {
		box = append(box, strings.TrimPrefix(stripBraille(line), "  "))
	}
	f := agentFrame{box: true, transcript: rows[:i], codexScrolled: scrolled}
	f.setDraft(box)
	if !scrolled && codexHintOnly(f.draftRows) {
		f.draft = ""
	}
	if scrolled && f.draft == "" {
		return agentFrame{}
	}
	// Inspect the tail adjacent to this composer. Earlier turns may
	// quote exactly the same progress or queue text.
	j := i - 1
	if j >= 0 && agyRule(rows[j]) {
		j--
	}
	for j >= 0 && (strings.TrimSpace(stripBraille(rows[j])) == "" || codexNoticeRow(rows[j])) {
		j--
	}
	if header, items := codexNextToolItems(rows[:j+1]); header >= 0 {
		f.busy, f.nextTool = true, true
		f.queued, f.native = items, len(items)
		f.transcript = rows[:header]
		f.readCodexActivity(rows[:header], rows[end:])
		return f
	}
	// A narrow shelf can end on an indented continuation of the
	// last queue item, with the edit shortcut cut off entirely.
	tail := j
	for tail >= 0 && strings.HasPrefix(rows[tail], "    ") && strings.TrimSpace(rows[tail]) != "" && !strings.Contains(rows[tail], "edit last queued message") {
		tail--
	}
	if tail >= 0 && (strings.Contains(rows[tail], "edit last queued message") || strings.HasPrefix(strings.TrimSpace(rows[tail]), "↳ ")) {
		for ; j >= 0; j-- {
			line := strings.TrimSpace(rows[j])
			if line == "• Queued follow-up inputs" {
				f.busy = true
				f.transcript = rows[:j]
				f.queued = rows[j+1 : i]
				j--
				break
			}
			if !strings.HasPrefix(rows[j], " ") && !strings.HasPrefix(line, "↳ ") {
				break
			}
			if strings.HasPrefix(line, "↳ ") {
				f.native++
			}
		}
		// A clipped queue is still evidence of work.
		f.busy = true
	}
	f.readCodexActivity(rows[:j+1], rows[end:])
	return f
}

// codexNextToolItems reads only the shelf immediately above the composer.
// Rows are padded by the terminal. Codex indents wrapped heading text by two
// columns and item continuations by four, including a standalone ellipsis.
func codexNextToolItems(rows []string) (int, []string) {
	const title = "• Messages to be submitted after next tool call"
	const heading = title + " (press esc to interrupt and send immediately)"
	header := len(rows) - 1
	for header >= 0 && strings.HasPrefix(rows[header], "  ") && strings.TrimSpace(rows[header]) != "" {
		header--
	}
	if header < 0 || !strings.HasPrefix(rows[header], "• ") {
		return -1, nil
	}
	first := header + 1
	for first < len(rows) && !strings.HasPrefix(rows[first], "  ↳ ") {
		first++
	}
	// At eight rows only the first header line may fit. Keep the
	// timer above it without inventing an item or confirming a send.
	if header == len(rows)-1 && strings.TrimRight(rows[header], " ") == title {
		return header, nil
	}
	if !matchesDisplayRows(rows[header:first], heading) {
		return -1, nil
	}
	var items []string
	for _, row := range rows[first:] {
		switch {
		case strings.HasPrefix(row, "  ↳ "):
			items = append(items, strings.TrimSpace(row))
		case strings.HasPrefix(row, "    ") && strings.TrimSpace(row) != "":
			items[len(items)-1] += "\n" + strings.TrimSpace(row)
		default:
			return -1, nil
		}
	}
	return header, items
}

// nextToolAppend compares the matched slot against the shelf seen with the
// literal draft. A different, identified follow-up shelf has no next-step
// items. An unreadable shelf cannot establish the starting position.
func (f agentFrame) nextToolAppend(before agentFrame, index int) bool {
	if index != len(f.queued)-1 {
		return false
	}
	if before.nextTool {
		return slices.Equal(before.queued, f.queued[:index])
	}
	return index == 0 && (before.native == 0 || len(before.queued) > 0)
}

func agyRule(row string) bool {
	s := strings.TrimSpace(row)
	return strings.HasPrefix(s, "────") && strings.Trim(s, "─") == ""
}

// A running shell task can add a bordered shelf below the actual input box.
var agyTaskRow = regexp.MustCompile(`^● \[[0-9]{2}:[0-9]{2}:[0-9]{2}\] .+`)

func agyTopRule(rows []string, end int) int {
	top := end - 1
	for top >= 0 && !agyRule(rows[top]) {
		top--
	}
	return top
}

// agyTrustOptions is agy's folder trust prompt's two option rows, one under
// the other, lowercased with whitespace removed: "Yes, I trust this folder"
// ABOVE "No, exit" (Claude Code draws them the other way round), the > cursor
// on either. MEASURED, agy 1.5.11 and 1.5.28.
var agyTrustOptions = regexp.MustCompile(`yes,itrustthisfolder>?no,exit`)

// agyTrustQuestion is the prompt's question, compacted like the options.
const agyTrustQuestion = "doyoutrustthecontentsofthisproject?"

// agyTrustHeader is the prompt's first row, "Accessing workspace:", compacted
// like the options (it wraps under 20 columns).
const agyTrustHeader = "accessingworkspace:"

// agyTrustShown reports agy's folder trust prompt by its own frame: its
// header at the top, its question, or its option rows, read only below agy's
// last input box (every row when there is none). The prompt replaces the
// input box, so a quotation of it in the transcript above a box is not the
// prompt. MEASURED (qa1, 18 sizes): the prompt is on the alternate screen and
// drawn from the top, so a short pane (initech gives a seat its visible rows,
// 6 and up) loses its bottom: the options, then the question's end, while the
// header stays. The footer ("↑/↓ Navigate · enter Confirm", which 1.5.11 does
// not draw) is not needed either.
func agyTrustShown(rows []string) bool {
	below := rows
	for i := len(rows) - 1; i >= 0; i-- {
		if agyRule(rows[i]) {
			below = rows[i+1:]
			break
		}
	}
	text := compactPromptText(strings.ToLower(strings.Join(below, "\n")))
	return strings.HasPrefix(text, agyTrustHeader) || strings.Contains(text, agyTrustQuestion) || agyTrustOptions.MatchString(text)
}

// agyModelFooter is a model and its effort at the right of agy's last row.
var agyModelFooter = regexp.MustCompile(`^ {2,}[^\s\x{B7}][^\x{B7}\x{2026}]* \x{B7} [a-z]+$`)

// agyAskFooter reports the footer under a draft in the mode in which agy asks
// before it acts. It names no mode there: only the model and its effort stand at
// the right, and end where the box's lower rule, row end, ends. MEASURED on eight
// screens of agy 1.6.3. A question it asks has a key row of its own.
func agyAskFooter(rows []string, end int) bool {
	last := strings.TrimRight(rows[len(rows)-1], " ")
	return end >= 0 && agyRule(rows[end]) && agyModelFooter.MatchString(last) &&
		utf8.RuneCountInString(last) == utf8.RuneCountInString(strings.TrimRight(rows[end], " "))
}

func readAgyFrame(rows []string) agentFrame {
	if agyTrustShown(rows) {
		return agentFrame{dialog: true, dialogName: agentFolderTrust}
	}
	last := strings.TrimSpace(rows[len(rows)-1])
	// The model picker leaves the previous composer on screen above the
	// choices. Only read the box paired with the bottom footer.
	end := len(rows) - 2
	for end >= 0 && strings.TrimSpace(rows[end]) == "" {
		end--
	}
	if strings.Contains(last, "enter Confirm") || (end >= 0 && strings.Contains(rows[end], "enter Confirm")) ||
		(end >= 0 && strings.Contains(rows[end], "enter Select") && strings.Contains(rows[end], "esc Go Back")) {
		name := agentFolderTrust
		if end >= 0 && strings.Contains(rows[end], "enter Select") {
			name = "model picker"
		}
		return agentFrame{dialog: true, dialogName: name}
	}
	// agy's slash menu: its key row sits above "esc to cancel" and is cut at
	// the pane's width ("↑/↓ Navigate · enter Select · tab Complete", "· t"
	// at 33 columns). It reads as a dialog, never a box or a running task.
	if end >= 0 && strings.HasPrefix(strings.TrimSpace(rows[end]), "↑/↓ Navigate") {
		return agentFrame{dialog: true, dialogName: agySlashMenu, menuFilter: agyMenuFilter(rows, end)}
	}
	queueVisible := agyQueueFooter(last)
	busy := strings.HasPrefix(last, "esc to cancel") || queueVisible
	if !busy && strings.Contains(last, "task(s)") {
		return agentFrame{busy: true}
	}
	if !busy && !strings.HasPrefix(last, "? for shortcuts") && !strings.HasPrefix(last, "auto ·") && !strings.HasPrefix(last, "plan ·") && !strings.HasPrefix(last, "accept-edits ·") && !agyAskFooter(rows, end) {
		return agentFrame{}
	}
	if end < 2 || !agyRule(rows[end]) {
		return agentFrame{}
	}
	top := agyTopRule(rows, end)
	if busy && top >= 0 && top+1 < end && agyTaskRow.MatchString(strings.TrimSpace(rows[top+1])) {
		for _, line := range rows[top+1 : end] {
			if !agyTaskRow.MatchString(strings.TrimSpace(line)) {
				return agentFrame{busy: true}
			}
		}
		end = top
		top = agyTopRule(rows, end)
	}
	if top < 0 || top+1 >= end || !strings.HasPrefix(rows[top+1], ">") {
		return agentFrame{}
	}
	first := strings.TrimPrefix(rows[top+1], ">")
	box := []string{strings.TrimPrefix(first, " ")}
	for _, row := range rows[top+2 : end] {
		box = append(box, strings.TrimPrefix(row, "  "))
	}
	// A draft taller than the box scrolls: agy hides its first rows behind
	// "↑ N more lines" on the prompt row (ini-rwci, measured at 48 columns).
	// The marker is not draft text; the rows under it end the draft.
	hidden := 0
	if m := agyScrolledMarker.FindStringSubmatch(strings.TrimSpace(box[0])); m != nil && len(box) > 1 {
		hidden, _ = strconv.Atoi(m[1])
		box = box[1:]
	}
	frame := agentFrame{box: true, busy: busy, draftHidden: hidden, transcript: rows[:top]}
	frame.setDraft(box)
	if agyHintOnly(frame.draft) {
		frame.draft = ""
	}
	if queueVisible {
		// Only the queue directly above this composer belongs to its queue footer.
		start := top
		for start > 0 && strings.HasPrefix(strings.TrimSpace(rows[start-1]), "▸ ") {
			start--
		}
		frame.transcript = rows[:start]
		for _, row := range rows[start:top] {
			frame.queued = append(frame.queued, strings.TrimSuffix(strings.TrimSpace(row), " (alt+m to send immediately)"))
		}
		frame.native = len(frame.queued)
	}
	return frame
}

// agyQueueHint is the footer agy draws while messages wait in its queue.
const agyQueueHint = "Press up to edit queued messages"

// agyQueueFooter reports agy's queue footer, whole or cut at the pane's width
// ("Press up to edit queued message" at 33 columns): at least 16 characters
// of it, so a short row is never taken for it.
func agyQueueFooter(last string) bool {
	return strings.HasPrefix(last, agyQueueHint) || (len(last) >= 16 && strings.HasPrefix(agyQueueHint, last))
}

// agySlashMenu names agy's slash-command menu as a dialog.
const agySlashMenu = "slash menu"

// agyMenuFilter is the text of the input box drawn above agy's slash menu:
// the "> " row between the two rules above the menu's items. "" when that
// shape is not on screen.
func agyMenuFilter(rows []string, keyRow int) string {
	below := keyRow - 1
	for below >= 0 && !agyRule(rows[below]) {
		below--
	}
	if below < 2 || !agyRule(rows[below-2]) || !strings.HasPrefix(rows[below-1], ">") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(rows[below-1], ">"))
}

// Earlier entries can expand when agy moves its keyboard hint to the newest
// item. Match their visible content in order before attributing the append.
func agyQueuedAppend(before, after agentFrame, proof messageProof) int {
	if after.native != before.native+1 || len(before.queued) != before.native || len(after.queued) != after.native {
		return -1
	}
	row := strings.TrimPrefix(after.queued[before.native], "▸ ")
	match := proof.match(row, true)
	if match == proofNone {
		return -1
	}
	for i, prev := range before.queued {
		old := strings.TrimPrefix(prev, "▸ ")
		now := strings.TrimPrefix(after.queued[i], "▸ ")
		if !sameQueuePreview(old, now) || (match == proofPrefix && (proof.match(now, true) != proofNone || sameQueuePreview(row, now))) {
			return -1
		}
	}
	return before.native
}

// agyScrolledMarker is agy's prompt row when a draft has scrolled: the
// number of rows hidden above the box.
var agyScrolledMarker = regexp.MustCompile(`^↑ (\d+) more lines?$`)

// matchesDisplayTail reports whether the visible rows of a scrolled box are
// the end of body, with something of body hidden above them. The rows are
// matched as matchesDisplayRows matches a box, so a word agy split across
// two rows (a long path, hard-wrapped) still matches; the visible part may
// start inside such a word, its first half on the hidden row above (qa2,
// ini-rwci).
func matchesDisplayTail(rows []string, body string) bool {
	return matchesRowTail(rows, body, matchesDisplayRows)
}

func matchesRowTail(rows []string, body string, matches func([]string, string) bool) bool {
	body = strings.TrimSpace(body)
	first := ""
	for _, row := range rows {
		if t := strings.TrimRight(row, " "); t != "" {
			first = t
			break
		}
	}
	if first == "" {
		return false
	}
	// From 1, never 0: body is trimmed, so a match at i >= 1 leaves something
	// hidden above the visible rows.
	for i := 1; i < len(body); i++ {
		j := strings.Index(body[i:], first)
		if j < 0 {
			return false
		}
		i += j
		if matches(rows, body[i:]) {
			return true
		}
	}
	return false
}

// These readers compare a draft against text without the padding
// cells of wide glyphs, including for a later manual Enter.
func (r agentReader) usesMessageRows() bool {
	return r == agyReader || r == codexReader || r == grokReader
}

// Measured at 32, 47, 80 and 100 columns after removing the prompt
// and any side walls. Grok Build 1.0.92 leaves one blank before │.
const (
	agy1530RightMargin    = 1
	codex01773RightMargin = 1
	grok1092RightMargin   = 1
)

func (r agentReader) draftMargin() int {
	switch r {
	case agyReader:
		return agy1530RightMargin
	case codexReader:
		return codex01773RightMargin
	case grokReader:
		return grok1092RightMargin
	}
	return 0
}

func (r agentReader) outsideMargin(rows []string) bool {
	margin := r.draftMargin()
	for _, row := range rows {
		if len(row)-len(strings.TrimRight(row, " ")) < margin {
			return true
		}
	}
	return false
}

// Use the terminal's grapheme widths, including variation selectors.
func startsWide(s string) bool {
	_, width := ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
	return width > 1
}

func hasWideGlyph(s string) bool {
	for len(s) > 0 {
		if s[0] < utf8.RuneSelf {
			s = s[1:]
			continue
		}
		cluster, width := ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
		if width > 1 {
			return true
		}
		s = s[len(cluster):]
	}
	return false
}

func matchesDisplayRows(rows []string, body string) bool {
	rest := strings.TrimSpace(body)
	if rest == "" {
		return false
	}
	for _, row := range rows {
		part := strings.TrimSpace(row)
		if part == "" {
			continue
		}
		var ok bool
		rest, ok = strings.CutPrefix(rest, part)
		if !ok {
			return false
		}
		rest = strings.TrimLeft(rest, " \t\n")
	}
	return rest == ""
}
