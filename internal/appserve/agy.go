package appserve

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/agylog"
)

// agy.go reads an Antigravity (agy) conversation into the messages the app
// knows. agy writes a line for each step, numbered, once the step is over. A
// reply's line carries the tools it asks for, and their results are the steps
// after it: the first tool's the next number, the second's the one after.

// openAgy opens the conversation at path.
func openAgy(path string, cut bool) (*source, error) {
	f, err := agylog.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	id := agylog.ID(path)
	src := &source{ReaderAt: f, size: st.Size(), session: id,
		lines: func() lineReader { return &agyLines{session: id} }, close: func() { f.Close() }}
	if cut {
		src.without(agyCut(f, st.Size()))
	}
	return src, nil
}

// agyCut are the steps a rewind took back in the first size bytes of a
// conversation, which the agent no longer knows. agy leaves them in the file,
// with no mark, and numbers on from where the conversation went back to.
//
// A lower number alone says nothing. agy numbers a step when it begins and
// writes it when it is over, so of two that overlap the later number can stand
// first: a message sent into a running reply, or the quicker of two tools. A
// step after a rewind has also begun later than those it takes the place of.
func agyCut(f io.ReaderAt, size int64) (cut []span) {
	type line struct {
		span
		step int64 // -1 for a line that is no step
		at   time.Time
	}
	var kept []line
	last := int64(-1) // the highest step kept
	lines := bufio.NewReaderSize(io.NewSectionReader(f, 0, size), 1<<20)
	for at := int64(0); ; {
		raw, err := lines.ReadBytes('\n')
		if err != nil {
			kept = append(kept, line{span: span{at, size}, step: -1}) // still being written, or none
			break
		}
		ln := line{span: span{at, at + int64(len(raw))}, step: -1}
		at = ln.to
		var rec struct {
			Step *int64    `json:"step_index"`
			Type string    `json:"type"`
			At   time.Time `json:"created_at"`
		}
		if json.Unmarshal(raw, &rec) == nil && rec.Step != nil {
			ln.step, ln.at = *rec.Step, rec.At
			if ln.step <= last && rec.Type != "GENERIC" {
				kept = slices.DeleteFunc(kept, func(old line) bool { return old.step >= ln.step && old.at.Before(ln.at) })
				last = -1
				for _, k := range kept {
					last = max(last, k.step)
				}
			}
			last = max(last, ln.step)
		}
		kept = append(kept, ln)
	}
	at := int64(0)
	for _, k := range kept {
		if k.from > at {
			cut = append(cut, span{at, k.from})
		}
		at = k.to
	}
	return cut
}

// agyRecord is a line of an agy conversation.
type agyRecord struct {
	Step    int64     `json:"step_index"`
	Source  string    `json:"source"`
	Type    string    `json:"type"`
	Status  string    `json:"status"` // DONE, ERROR or CANCELED
	At      time.Time `json:"created_at"`
	Content string    `json:"content"`
	Error   string    `json:"error"`
	Tools   []struct {
		Name string                     `json:"name"`
		Args map[string]json.RawMessage `json:"args"`
	} `json:"tool_calls"`
}

// agyTools are agy's tools by the names the app counts in its own words, and
// agyArgs their inputs by the names it reads. Any other keeps agy's.
var (
	agyTools = map[string]string{
		"run_command":     "Bash",
		"read_file":       "Read",
		"edit_file":       "Edit",
		"write_file":      "Write",
		"search_web":      "WebSearch",
		"invoke_subagent": "Agent",
	}
	agyArgs = map[string]string{"toolSummary": "description", "CommandLine": "command", "Path": "path", "Prompt": "prompt"}
)

// agyLines is an agy conversation's lineReader.
type agyLines struct {
	session string
	msgs    []Message
	tools   map[int64]int // the step a tool's result comes at -> index in msgs
	skipped int
	// next is one above the highest step read, 0 when none was, and back says
	// that one came again: a rewind, or two steps that overlap.
	next int64
	back bool
}

func (r *agyLines) messages() []Message { return r.msgs }
func (r *agyLines) skippedLines() int   { return r.skipped }
func (r *agyLines) open() bool          { return len(r.tools) > 0 }

// line renders one line. A line that is not JSON, and a step of a type not
// known here, is left out and counted.
func (r *agyLines) line(ln []byte) {
	var rec agyRecord
	if json.Unmarshal(ln, &rec) != nil {
		r.skipped++
		return
	}
	r.back = r.back || rec.Step < r.next
	r.next = max(r.next, rec.Step+1)
	// After a rewind a number comes again, for another step: the time tells
	// the two apart.
	id := fmt.Sprintf("%s-%d-%d", r.session, rec.Step, rec.At.Unix())
	switch {
	case r.result(rec):
	case rec.Type == "USER_INPUT" && rec.Source == "USER_EXPLICIT":
		if text := agyTyped(rec.Content); text != "" {
			r.msgs = append(r.msgs, typedMessage(id, rec.At, text))
		}
	case rec.Type == "PLANNER_RESPONSE":
		if text := strings.TrimSpace(rec.Content); text != "" {
			body, footer := splitFooter(text)
			r.msgs = append(r.msgs, Message{ID: id, At: rec.At, Kind: KindAgent, Text: body, Footer: footer})
		}
		for i, t := range rec.Tools {
			name := t.Name
			if known := agyTools[name]; known != "" {
				name = known
			}
			args := map[string]json.RawMessage{}
			for k, v := range t.Args {
				if known := agyArgs[k]; known != "" {
					k = known
				}
				args[k] = v
			}
			input := inputJSON(args)
			line := toolSummary(name, input)
			r.msgs = append(r.msgs, Message{ID: id + "/" + itoaInt(i+1), At: rec.At, Kind: KindTool, Text: line,
				Tool: &ToolRun{Name: name, Summary: line, Detail: capText(string(input), ToolDetailMax)}})
			if r.tools == nil {
				r.tools = map[int64]int{}
			}
			r.tools[rec.Step+1+int64(i)] = len(r.msgs) - 1
		}
	case rec.Type != "SYSTEM_MESSAGE" && rec.Type != "CHECKPOINT":
		// Those are agy's words to the agent and its own summary of what a
		// compaction left out.
		r.skipped++
	}
}

// result attaches a result to its tool, when the tool is in this page. It
// finds it by its step, whatever was written in between. It reports whether rec
// was a result.
func (r *agyLines) result(rec agyRecord) bool {
	if rec.Type != "GENERIC" {
		return false
	}
	if i, ok := r.tools[rec.Step]; ok {
		delete(r.tools, rec.Step)
		t := r.msgs[i].Tool
		t.Detail = capText(t.Detail+"\n\n"+agyResult(rec), ToolDetailMax)
	}
	return true
}

// lookAhead reads lines after the page for the results of its open runs.
func (r *agyLines) lookAhead(rd io.Reader) {
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 0, 64<<10), resultLookAhead)
	for r.open() && sc.Scan() {
		var rec agyRecord
		if json.Unmarshal(sc.Bytes(), &rec) == nil {
			r.result(rec)
		}
	}
}

// agyTimes are the two lines agy opens a result with.
var agyTimes = regexp.MustCompile(`^Created At: \S+\r?\n(?:Completed At: \S+(?:\r?\n|$))?`)

func agyResult(rec agyRecord) string {
	if rec.Status == "CANCELED" {
		return "cut off"
	}
	text := strings.ReplaceAll(agyTimes.ReplaceAllString(rec.Content, ""), "\r\n", "\n")
	if rec.Error != "" {
		text = rec.Error // the content says it again, behind other words
	}
	return strings.TrimSpace(text)
}

// agyTyped is what was typed, of a message with agy's notes around it. The words
// can hold the closing mark themselves, so the last one counts.
func agyTyped(content string) string {
	const from, to = "<USER_REQUEST>", "</USER_REQUEST>"
	text, marked := strings.CutPrefix(content, from)
	if i := strings.LastIndex(text, to); marked && i >= 0 {
		text = text[:i]
	}
	return strings.TrimSpace(text)
}
