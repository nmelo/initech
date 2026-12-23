package appserve

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/groklog"
)

// grok.go reads a Grok conversation into the messages the app knows. Grok
// writes a message as one line. A tool run is a line when it is asked for, one
// that describes it and one with its result; a run cut off never gets the last.

// openGrok opens the conversation at path. A fork's file is a whole copy, so
// nothing is laid before it.
func openGrok(path string) (*source, error) {
	head, err := groklog.HeadOf(path)
	if err != nil {
		return nil, err
	}
	if !head.Own {
		return nil, groklog.ErrNotConversation // a subagent's
	}
	f, err := groklog.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	parts, size := grokParts(f, st.Size())
	return &source{ReaderAt: joined(parts), size: size, session: groklog.ID(path),
		lines: func() lineReader { return &grokLines{} }, close: func() { f.Close() }}, nil
}

// grokParts is a conversation of size bytes without the turns a rewind took
// back, which the agent no longer knows, and the size of what is left. Grok
// leaves them in the file, and a mark after them says before which prompt the
// conversation goes on.
func grokParts(f io.ReaderAt, size int64) ([]part, int64) {
	type span struct{ from, to int64 }
	var prompts []span // of a prompt still in the conversation: its number, its place
	var cut []span
	lines := bufio.NewReaderSize(io.NewSectionReader(f, 0, size), 1<<20)
	for at := int64(0); ; {
		ln, err := lines.ReadBytes('\n')
		if err != nil {
			break // a last line still being written included
		}
		start := at
		at += int64(len(ln))
		if !bytes.Contains(ln, []byte(`"user_message_chunk"`)) && !bytes.Contains(ln, []byte(`"rewind_marker"`)) {
			continue
		}
		var ev struct {
			Params struct {
				Update struct {
					What   string `json:"sessionUpdate"`
					Target *int64 `json:"target_prompt_index"`
					Meta   struct {
						Prompt *int64 `json:"promptIndex"`
					} `json:"_meta"`
				} `json:"update"`
			} `json:"params"`
		}
		json.Unmarshal(ln, &ev)
		switch u := ev.Params.Update; {
		case u.What == "user_message_chunk" && u.Meta.Prompt != nil:
			prompts = append(prompts, span{*u.Meta.Prompt, start})
		case u.What == "rewind_marker" && u.Target != nil:
			i := slices.IndexFunc(prompts, func(p span) bool { return p.from >= *u.Target })
			if i < 0 {
				continue
			}
			from := prompts[i].to
			prompts = prompts[:i]
			cut = slices.DeleteFunc(cut, func(c span) bool { return c.from >= from })
			cut = append(cut, span{from, at})
		}
	}
	var parts []part
	at, left := int64(0), int64(0)
	for _, c := range append(cut, span{size, size}) {
		if n := c.from - at; n > 0 {
			parts = append(parts, part{io.NewSectionReader(f, at, n), n})
			left += n
		}
		at = c.to
	}
	return parts, left
}

// grokEvent is a line of a Grok conversation.
type grokEvent struct {
	Method string `json:"method"`
	Params struct {
		Update struct {
			What    string          `json:"sessionUpdate"`
			Content json.RawMessage `json:"content"`
			// A tool run's.
			CallID string          `json:"toolCallId"`
			Title  string          `json:"title"`
			Status string          `json:"status"`
			Input  json.RawMessage `json:"rawInput"`
			Output json.RawMessage `json:"rawOutput"`
			// A finished turn's: end_turn, or why it was cut off.
			Stop string `json:"stop_reason"`
		} `json:"update"`
		Meta struct {
			ID string `json:"eventId"`
			// At is when it happened. The line's own time is when it was
			// written, which in a fork is when the conversation was copied.
			At int64 `json:"agentTimestampMs"`
		} `json:"_meta"`
	} `json:"params"`
}

// grokTools are Grok's tools by the names the app counts in its own words. Any
// other goes by Grok's name.
var grokTools = map[string]string{
	"run_terminal_command": "Bash",
	"read_file":            "Read",
	"search_replace":       "Edit",
	"write":                "Write",
	"spawn_subagent":       "Agent",
	"todo_write":           "TodoWrite",
}

// grokSilent are the events of a conversation that show nothing, as for the
// like of Claude Code's. A tool's update is read apart.
var grokSilent = map[string]bool{"agent_thought_chunk": true, "plan": true, "tool_call_update": true}

// grokLines is a Grok conversation's lineReader.
type grokLines struct {
	msgs    []Message
	tools   map[string]int // a tool run's id -> index in msgs, while its result is due
	skipped int
	feed    bool // read for the feed, not for a page
}

// messages is what was read. A page gives a message whose line does not say
// when it happened the time of its neighbour. The feed gets it without one: in a
// fork it cannot be told from the history.
func (r *grokLines) messages() []Message {
	if r.feed {
		return r.msgs
	}
	undated := func(m Message) bool { return m.At.IsZero() }
	first := slices.IndexFunc(r.msgs, func(m Message) bool { return !undated(m) })
	for i := range r.msgs {
		switch {
		case !undated(r.msgs[i]) || first < 0:
		case i < first:
			r.msgs[i].At = r.msgs[first].At
		default:
			r.msgs[i].At = r.msgs[i-1].At
		}
	}
	return r.msgs
}
func (r *grokLines) skippedLines() int { return r.skipped }
func (r *grokLines) open() bool        { return len(r.tools) > 0 }

// line renders one line. A line that is not JSON, and an event of the
// conversation not known here, is left out and counted.
func (r *grokLines) line(ln []byte) {
	var ev grokEvent
	if json.Unmarshal(ln, &ev) != nil {
		r.skipped++
		return
	}
	u, id, at := ev.Params.Update, ev.Params.Meta.ID, time.Time{}
	if ms := ev.Params.Meta.At; ms > 0 {
		at = time.UnixMilli(ms).UTC()
	}
	switch u.What {
	case "user_message_chunk":
		if text := grokText(u.Content); text != "" {
			r.msgs = append(r.msgs, typedMessage(id, at, text))
		}
	case "agent_message_chunk":
		if text := grokText(u.Content); text != "" {
			body, footer := splitFooter(text)
			r.msgs = append(r.msgs, Message{ID: id, At: at, Kind: KindAgent, Text: body, Footer: footer})
		}
	case "tool_call":
		name := u.Title
		if known := grokTools[name]; known != "" {
			name = known
		} else if grokVariant(u.Input) == "WebSearch" {
			name = "WebSearch"
		}
		line := toolSummary(name, u.Input)
		r.msgs = append(r.msgs, Message{ID: id, At: at, Kind: KindTool, Text: line,
			Tool: &ToolRun{Name: name, Summary: line, Detail: capText(compactJSON(u.Input), ToolDetailMax)}})
		if r.tools == nil {
			r.tools = map[string]int{}
		}
		r.tools[u.CallID] = len(r.msgs) - 1
	default:
		// Grok's own events beside the conversation, hooks and compaction and
		// the like, come by a method of their own and are none of its words.
		if !r.after(ev) && ev.Method == "session/update" && !grokSilent[u.What] {
			r.skipped++
		}
	}
}

// after takes what ends a tool run already read: its result, or the end of its
// turn. It reports whether ev was a turn's end.
func (r *grokLines) after(ev grokEvent) bool {
	u := ev.Params.Update
	switch u.What {
	case "tool_call_update":
		if u.Status == "completed" || u.Status == "failed" {
			r.result(u.CallID, u.Content, u.Output)
		}
	case "turn_completed":
		for _, i := range r.tools {
			if u.Stop != "end_turn" {
				r.detail(i, "cut off")
			}
		}
		r.tools = nil
		return true
	}
	return false
}

// result attaches a tool's result to its run, when the run is in this page.
func (r *grokLines) result(call string, content, output json.RawMessage) {
	i, ok := r.tools[call]
	if !ok {
		return
	}
	delete(r.tools, call)
	var out struct {
		Exit   int `json:"exit_code"`
		Action struct {
			Query   string `json:"query"`
			Sources []struct {
				URL string `json:"url"`
			} `json:"sources"`
		} `json:"action"`
	}
	json.Unmarshal(output, &out)
	text := grokText(content)
	if out.Exit != 0 {
		text = strings.TrimSpace(text + "\nexit " + strconv.Itoa(out.Exit))
	}
	if q := out.Action.Query; q != "" {
		// A web search says what it looked for only once it is done.
		input, _ := json.Marshal(map[string]string{"query": q})
		t := r.msgs[i].Tool
		t.Summary, t.Detail = toolSummary(t.Name, input), string(input)
		r.msgs[i].Text = t.Summary
		for _, s := range out.Action.Sources {
			text += "\n" + s.URL
		}
		text = strings.TrimSpace(text)
	}
	r.detail(i, text)
}

func (r *grokLines) detail(i int, text string) {
	t := r.msgs[i].Tool
	t.Detail = capText(t.Detail+"\n\n"+text, ToolDetailMax)
}

// lookAhead reads lines after the page for the ends of its open runs.
func (r *grokLines) lookAhead(rd io.Reader) {
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 0, 64<<10), resultLookAhead)
	for r.open() && sc.Scan() {
		var ev grokEvent
		if json.Unmarshal(sc.Bytes(), &ev) == nil {
			r.after(ev)
		}
	}
}

// grokText is the words of a message or a tool's result: one piece, or a list
// of them, each its own or wrapped once more. A picture reads as one; a file's
// change is in the run's input already.
func grokText(raw json.RawMessage) string {
	type piece struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Content json.RawMessage `json:"content"`
	}
	var pieces []piece
	if json.Unmarshal(raw, &pieces) != nil {
		var one piece
		if json.Unmarshal(raw, &one) != nil {
			return ""
		}
		pieces = []piece{one}
	}
	var parts []string
	for _, p := range pieces {
		switch p.Type {
		case "text":
			// Grok's note to itself under a subagent's answer.
			text, _, _ := strings.Cut(p.Text, "\n\n<subagent_meta>")
			parts = append(parts, text)
		case "image":
			parts = append(parts, "[image]")
		case "content":
			parts = append(parts, grokText(p.Content))
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func grokVariant(input json.RawMessage) string {
	var in struct {
		Variant string `json:"variant"`
	}
	json.Unmarshal(input, &in)
	return in.Variant
}
