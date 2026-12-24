package appserve

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/agylog"
	"github.com/nmelo/initech/internal/codexlog"
	"github.com/nmelo/initech/internal/groklog"
)

// Message kinds in a conversation.
const (
	KindAgent   = "agent"   // the agent's reply text
	KindNelson  = "nelson"  // what the operator typed into the pane
	KindMessage = "message" // a message another agent sent ("[from <agent>] ...")
	KindTool    = "tool"    // one tool run: a line that expands
	KindSystem  = "system"  // initech's own words about the page
	KindScreen  = "screen"  // the pane's screen, for a conversation initech cannot read
)

// Kinds is every message kind a conversation sends, and only those. The
// operator guide names each one in its conversation paragraph (a test holds
// the two together), and the app shows any other kind as plain text.
var Kinds = []string{KindAgent, KindNelson, KindMessage, KindTool, KindSystem, KindScreen}

// Limits on reading a transcript page.
const (
	ToolDetailMax   = 4 << 10  // a tool run's expanded detail, input and result together
	pageReadMax     = 8 << 20  // bytes read backward for one page
	resultLookAhead = 1 << 20  // bytes read past a page to find its last tool runs' results
	readChunk       = 64 << 10 // the backward read's step
)

// Message is one entry of a pane's conversation, rendered from its Claude
// Code session transcript.
type Message struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	From   string    `json:"from,omitempty"`   // KindMessage: the sending agent
	Text   string    `json:"text"`             // the reply or message text; a tool run's one line
	Footer []string  `json:"footer,omitempty"` // KindAgent: the footer lines (▶) at the reply's end
	Tool   *ToolRun  `json:"tool,omitempty"`   // KindTool
}

// ToolRun is one tool run: its name, the one line its collapsed row shows,
// and the input and result it expands to (Detail, at most ToolDetailMax).
type ToolRun struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Detail  string `json:"detail"`
}

// Page is one page of a conversation, oldest first. Before is the cursor
// for the next older page (the byte offset of this page's first line);
// StartReached is true when this page begins at the transcript's start.
// Skipped counts the malformed lines left out of this page.
type Page struct {
	Session      string    `json:"session"`
	Messages     []Message `json:"messages"`
	StartReached bool      `json:"start_reached"`
	Before       int64     `json:"before"`
	Skipped      int       `json:"skipped_lines"`
}

// record is the part of a transcript line a conversation reads.
type record struct {
	Type      string    `json:"type"`
	UUID      string    `json:"uuid"`
	Timestamp time.Time `json:"timestamp"`
	IsMeta    bool      `json:"isMeta"`
	// IsCompactSummary marks the summary Claude Code writes after compacting;
	// IsSidechain a subagent's line. Neither is the pane's conversation.
	IsCompactSummary bool `json:"isCompactSummary"`
	IsSidechain      bool `json:"isSidechain"`
	Message          *struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	// Attachment holds a message typed while the agent was mid-turn: Claude
	// Code records it as a queued_command, not as a user record.
	Attachment *struct {
		Type        string          `json:"type"`
		Prompt      json.RawMessage `json:"prompt"`
		CommandMode string          `json:"commandMode"`
	} `json:"attachment"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

// senderMax bounds the sender in "[from <sender>]". The rigs' senders run
// from one word ("eng1") to whole phrases ("super of <rig>", "pa,
// schedule s13", one seen at 139 characters that carried its reply
// instructions); past this, text that starts "[from " is the operator's own.
const senderMax = 160

var (
	// fromPrefix is another agent's message: "[from <sender>]" at the start,
	// the sender any text up to the closing bracket on the first line.
	fromPrefix     = regexp.MustCompile(fmt.Sprintf(`^\[from ([^\]\n]{1,%d})\]\s*`, senderMax))
	systemReminder = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
	// pastedTag is the wrapper Claude Code records around pasted text, which
	// is how initech send delivers: the words inside are the message.
	pastedTag = regexp.MustCompile(`</?pasted_content\b[^>]*>`)
	// harnessText is user-record text Claude Code wrote, not anyone typing:
	// background task notices, slash-command echoes and their caveat.
	harnessText = regexp.MustCompile(`^(?:<(?:task-notification|command-name|command-message|command-args|local-command-stdout|local-command-stderr|local-command-caveat|bash-input|bash-stdout|bash-stderr)\b|Caveat: The messages below were generated by the user while running local commands)`)
)

// source is one conversation as ReadPage pages it: its bytes, whichever files
// hold them, and what turns its lines into messages.
type source struct {
	io.ReaderAt
	size    int64
	session string
	lines   func() lineReader
	close   func()
	cut     []span // of the file, left out of these bytes
}

// without leaves the spans cut out of the source.
func (s *source) without(cut []span) {
	if len(cut) == 0 {
		return
	}
	var parts []part
	parts, s.size = leavingOut(s.ReaderAt, s.size, cut)
	s.ReaderAt, s.cut = joined(parts), cut
}

// place is where the byte off of the file stands in the source: a cursor names
// a place in the file, so that nothing taken back or given back moves it.
func (s *source) place(off int64) int64 {
	at := off
	for _, c := range s.cut {
		if c.from >= off {
			break
		}
		at -= min(off, c.to) - c.from
	}
	return at
}

// cursor is the place in the file of the source's byte at, behind a cut that
// ends there.
func (s *source) cursor(at int64) int64 {
	for _, c := range s.cut {
		if c.from > at {
			break
		}
		at += c.to - c.from
	}
	return at
}

// lineReader turns a conversation's lines, oldest first, into messages.
type lineReader interface {
	line([]byte)
	messages() []Message
	skippedLines() int
	// open reports a message still without its end, which lookAhead finds in
	// the lines that follow.
	open() bool
	lookAhead(io.Reader)
}

// openSource opens the conversation at path: Codex's by its file name, Grok's
// and Antigravity's by their place, for their names are ones any program may
// use, else Claude Code's.
// cuts says what was taken back in a Claude Code conversation; nil leaves in what
// was, in any, for who asks only when something was said last.
func openSource(path string, cuts cutter) (*source, error) {
	if codexlog.Named(path) {
		return openCodex(path)
	}
	if groklog.Within(path) {
		return openGrok(path, cuts != nil)
	}
	if agylog.Within(path) {
		return openAgy(path, cuts != nil)
	}
	return openClaude(path, cuts)
}

// ReadPage is the page of the conversation in the transcript at path that
// ends just before byte offset before (0, or past the end: the newest
// page): whole lines read backward until limit of them carry a message or
// the start is reached, rendered oldest first. A tool run whose result lies
// after the page gets it from a bounded read forward.
func ReadPage(path string, before int64, limit int) (Page, error) {
	return readPage(path, before, limit, claudeCut)
}

func readPage(path string, before int64, limit int, cuts cutter) (Page, error) {
	pg := Page{Messages: []Message{}}
	f, err := openSource(path, cuts)
	if err != nil {
		return pg, err
	}
	defer f.close()
	pg.Session = f.session
	end := f.size
	if before > 0 {
		end = min(end, f.place(before))
	}
	if limit <= 0 {
		limit = 50
	}

	// Collect whole lines backward from end, newest first. start is the
	// offset of the oldest line taken; tail holds the bytes before it not
	// yet split into lines.
	var lines [][]byte
	pos, start, read, bearing := end, end, int64(0), 0
	var tail []byte
	partial := end == f.size
	// The budget never ends a read before one whole line is in, or the
	// cursor would not move past a line larger than it.
	for pos > 0 && bearing < limit && (read < pageReadMax || len(lines) == 0) {
		n := min(max(int64(readChunk), int64(len(tail))), pos)
		chunk := make([]byte, n)
		if _, err := f.ReadAt(chunk, pos-n); err != nil && err != io.EOF {
			return pg, err
		}
		pos -= n
		read += n
		tail = append(chunk, tail...)
		if partial {
			// A last line with no newline yet is still being written: drop
			// it once its start is in hand.
			i := bytes.LastIndexByte(tail, '\n')
			if i < 0 {
				continue
			}
			partial = false
			start = pos + int64(i) + 1
			tail = tail[:i+1]
		}
		for bearing < limit {
			i := bytes.LastIndexByte(tail, '\n')
			if i < 0 {
				break
			}
			if ln := bytes.TrimSpace(tail[i+1:]); len(ln) > 0 {
				lines = append(lines, ln)
				if bearsMessage(f.lines(), ln) {
					bearing++
				}
			}
			start = pos + int64(i) + 1
			tail = tail[:i]
		}
	}
	if pos == 0 && bearing < limit {
		if ln := bytes.TrimSpace(tail); len(ln) > 0 && !partial {
			lines = append(lines, ln)
		}
		start = 0
	}
	pg.StartReached = start == 0
	if !pg.StartReached {
		pg.Before = f.cursor(start)
	}

	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	r := f.lines()
	for _, ln := range lines {
		r.line(ln)
	}
	if r.open() && end < f.size {
		r.lookAhead(io.NewSectionReader(f, end, min(f.size-end, resultLookAhead)))
	}
	pg.Messages = append(pg.Messages, r.messages()...)
	pg.Skipped = r.skippedLines()
	return pg, nil
}

// bearsMessage reports a line that r, fresh, renders to at least one message:
// for Claude Code a user or assistant record with text or a tool use. A
// malformed line bears none.
func bearsMessage(r lineReader, ln []byte) bool {
	r.line(ln)
	return len(r.messages()) > 0
}

// renderer turns transcript lines, oldest first, into messages, pairing
// each tool run with its result.
type renderer struct {
	msgs    []Message
	tools   map[string]int // tool_use id -> index in msgs, while its result is due
	skipped int
}

func (r *renderer) open() bool          { return len(r.tools) > 0 }
func (r *renderer) messages() []Message { return r.msgs }
func (r *renderer) skippedLines() int   { return r.skipped }

// line renders one transcript line.
func (r *renderer) line(ln []byte) {
	var rec record
	if err := json.Unmarshal(ln, &rec); err != nil {
		r.skipped++
		return
	}
	if rec.IsMeta || rec.IsCompactSummary || rec.IsSidechain {
		return
	}
	if rec.Type == "attachment" {
		r.queued(rec)
		return
	}
	if rec.Message == nil || (rec.Type != "user" && rec.Type != "assistant") {
		return
	}
	var blocks []block
	if len(rec.Message.Content) > 0 && rec.Message.Content[0] == '"' {
		var s string
		if json.Unmarshal(rec.Message.Content, &s) != nil {
			r.skipped++
			return
		}
		blocks = []block{{Type: "text", Text: s}}
	} else if json.Unmarshal(rec.Message.Content, &blocks) != nil {
		r.skipped++
		return
	}
	for i, b := range blocks {
		id := rec.UUID
		if i > 0 {
			id += "/" + itoaInt(i)
		}
		switch {
		case b.Type == "text" && rec.Type == "assistant":
			text := strings.TrimSpace(b.Text)
			if text == "" {
				continue
			}
			body, footer := splitFooter(text)
			r.msgs = append(r.msgs, Message{ID: id, At: rec.Timestamp, Kind: KindAgent, Text: body, Footer: footer})
		case b.Type == "text" && rec.Type == "user":
			r.typed(id, rec.Timestamp, b.Text)
		case b.Type == "tool_use":
			input := compactJSON(b.Input)
			r.msgs = append(r.msgs, Message{ID: id, At: rec.Timestamp, Kind: KindTool, Text: toolSummary(b.Name, b.Input),
				Tool: &ToolRun{Name: b.Name, Summary: toolSummary(b.Name, b.Input), Detail: capText(input, ToolDetailMax)}})
			if r.tools == nil {
				r.tools = map[string]int{}
			}
			r.tools[b.ID] = len(r.msgs) - 1
		case b.Type == "tool_result":
			r.result(b)
		}
	}
}

// queued renders a message typed while the agent was mid-turn; a queued
// background-task notice is not a message.
func (r *renderer) queued(rec record) {
	a := rec.Attachment
	if a == nil || a.Type != "queued_command" || a.CommandMode != "prompt" {
		return
	}
	var s string
	if json.Unmarshal(a.Prompt, &s) != nil {
		s = resultText(a.Prompt)
	}
	r.typed(rec.UUID, rec.Timestamp, s)
}

// typed adds what someone typed into the pane: another agent's message when
// it starts "[from <sender>]" (fromPrefix, a non-empty sender of at most
// senderMax characters on the first line), else the operator's. System reminders are
// stripped; harness text and nothing left are no message.
func (r *renderer) typed(id string, at time.Time, raw string) {
	text := strings.TrimSpace(pastedTag.ReplaceAllString(systemReminder.ReplaceAllString(raw, ""), ""))
	if text == "" || harnessText.MatchString(text) {
		return
	}
	r.msgs = append(r.msgs, typedMessage(id, at, text))
}

// typedMessage is text someone typed into a pane, as typed says whose it is.
func typedMessage(id string, at time.Time, text string) Message {
	m := Message{ID: id, At: at, Kind: KindNelson, Text: text}
	if sm := fromPrefix.FindStringSubmatch(text); sm != nil && strings.TrimSpace(sm[1]) != "" {
		m.Kind, m.From, m.Text = KindMessage, strings.TrimSpace(sm[1]), strings.TrimSpace(text[len(sm[0]):])
	}
	return m
}

// result attaches a tool result to its run, when the run is in this page.
func (r *renderer) result(b block) {
	i, ok := r.tools[b.ToolUseID]
	if !ok {
		return
	}
	delete(r.tools, b.ToolUseID)
	t := r.msgs[i].Tool
	t.Detail = capText(t.Detail+"\n\n"+resultText(b.Content), ToolDetailMax)
}

// lookAhead reads lines after the page for the results of its open runs.
func (r *renderer) lookAhead(rd io.Reader) {
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 0, 64<<10), resultLookAhead)
	for sc.Scan() && r.open() {
		var rec record
		if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.Type != "user" || rec.Message == nil {
			continue
		}
		var blocks []block
		if json.Unmarshal(rec.Message.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			if b.Type == "tool_result" {
				r.result(b)
			}
		}
	}
}

// splitFooter is a reply split into its text and its footer: the lines of
// its last paragraph that start with "▶" (or "- ▶", "* ▶"), the super's
// items for Nelson. Other lines of that paragraph stay in the text, often
// bullets beside the items, and a "▶" earlier in the reply is not a footer.
func splitFooter(text string) (body string, footer []string) {
	lines := strings.Split(text, "\n")
	start := len(lines)
	for start > 0 && strings.TrimSpace(lines[start-1]) != "" {
		start--
	}
	kept := append([]string(nil), lines[:start]...)
	for _, l := range lines[start:] {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(strings.TrimSpace(strings.TrimLeft(t, "-*")), "▶") {
			footer = append(footer, t)
		} else {
			kept = append(kept, l)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n")), footer
}

// toolSummary is a tool run's one line: the tool and the input that names
// what it did (a Bash run's description or command, a file's path, a
// search's pattern), cut to 120 characters.
func toolSummary(name string, input json.RawMessage) string {
	var in map[string]any
	json.Unmarshal(input, &in)
	pick := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := in[k].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
		return ""
	}
	what := pick("description", "command", "file_path", "target_file", "path", "pattern", "query", "url", "prompt", "skill")
	what, _, _ = strings.Cut(strings.TrimSpace(what), "\n")
	line := name
	if what != "" {
		line += ": " + what
	}
	return capText(line, 120)
}

// resultText is a tool result's text: a string, or its text blocks.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var bs []block
	if json.Unmarshal(raw, &bs) == nil {
		var parts []string
		for _, b := range bs {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// inputJSON is a tool's input as JSON to be read by a person: json.Marshal
// would write the &, < and > of a command as \u0026 and the like.
func inputJSON(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return nil
	}
	return bytes.TrimSpace(b.Bytes())
}

func compactJSON(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// capText cuts s to at most n bytes on a rune boundary, marking the cut.
func capText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - len("…")
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

func itoaInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
