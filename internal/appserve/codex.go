package appserve

import (
	"encoding/json"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/codexlog"
)

// codex.go reads a Codex conversation into the messages the app knows. Beside
// the traffic with its model Codex writes one item_completed line for each
// thing it shows, once and whole: a typed message, a reply, a command with its
// output. Only these are read, so harness text is never taken for a message.

// forkMax bounds how many conversations back a fork is followed.
const forkMax = 8

// openCodex opens the conversation at path. A fork's file holds only what came
// after, so the part it was forked from is laid before it, cut at the byte the
// fork names, and one cursor pages over both. An older part that cannot be
// opened, or was held in another folder or by another kind of session, is left
// out: the page then starts at the fork.
func openCodex(path string) (*source, error) {
	f, err := codexlog.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	parts := []part{{f, st.Size()}}
	src := &source{size: st.Size(), session: codexlog.ID(path), lines: func() lineReader { return &codexLines{} }}
	head, err := codexlog.ReadHead(io.NewSectionReader(f, 0, st.Size()))
	if err == nil && !head.Own {
		err = codexlog.ErrNotConversation // a subagent's or a headless run's
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	seen := map[string]bool{head.ID: true}
	for cwd := head.Cwd; head.Base != nil && len(parts) < forkMax && !seen[head.Base.ID]; {
		base := *head.Base
		seen[base.ID] = true
		older, err := codexlog.Open(codexlog.Find(base.ID))
		if err != nil {
			break
		}
		st, err := older.Stat()
		if err == nil && st.Size() >= base.End {
			head, err = codexlog.ReadHead(io.NewSectionReader(older, 0, st.Size()))
		}
		if err != nil || st.Size() < base.End || !head.Own || head.Cwd != cwd || head.ID != base.ID {
			older.Close()
			break
		}
		parts = append([]part{{older, base.End}}, parts...)
		src.size += base.End
	}
	src.ReaderAt = joined(parts)
	src.close = func() {
		for _, p := range parts {
			p.f.Close()
		}
	}
	return src, nil
}

// part is the first n bytes of a file.
type part struct {
	f *os.File
	n int64
}

// joined reads parts as one file, one after the other.
type joined []part

func (j joined) ReadAt(p []byte, off int64) (n int, err error) {
	for _, part := range j {
		if off >= part.n {
			off -= part.n
			continue
		}
		want := min(int64(len(p)-n), part.n-off)
		got, err := part.f.ReadAt(p[n:n+int(want)], off)
		n += got
		if int64(got) < want {
			return n, err
		}
		if n == len(p) {
			return n, nil
		}
		off = 0
	}
	return n, io.EOF
}

// codexItem is what an item_completed line shows.
type codexItem struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	Status  string `json:"status"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Command  []string `json:"command"`
	Output   string   `json:"aggregated_output"`
	ExitCode *int     `json:"exit_code"`
	Kind     string   `json:"kind"`
	Agent    string   `json:"agent_path"`
}

// codexLines is a Codex conversation's lineReader. An item is whole in its
// line, so none waits for another.
type codexLines struct {
	msgs    []Message
	skipped int
}

func (r *codexLines) messages() []Message { return r.msgs }
func (r *codexLines) skippedLines() int   { return r.skipped }
func (r *codexLines) open() bool          { return false }
func (r *codexLines) lookAhead(io.Reader) {}

// line renders one line. A line that is not JSON, and an item of a type not
// known here, is left out and counted.
func (r *codexLines) line(ln []byte) {
	var rec struct {
		At      time.Time `json:"timestamp"`
		Type    string    `json:"type"`
		Payload struct {
			Type string          `json:"type"`
			Item json.RawMessage `json:"item"`
		} `json:"payload"`
	}
	if json.Unmarshal(ln, &rec) != nil {
		r.skipped++
		return
	}
	if rec.Type != "event_msg" || rec.Payload.Type != "item_completed" {
		return
	}
	var it codexItem
	if json.Unmarshal(rec.Payload.Item, &it) != nil {
		// An item whose fields have other shapes than those above: its type
		// may still be one that shows nothing.
		var bare struct{ Type string }
		if json.Unmarshal(rec.Payload.Item, &bare); !codexSilent[bare.Type] {
			r.skipped++
		}
		return
	}
	switch it.Type {
	case "UserMessage":
		if text := it.text(); text != "" {
			r.msgs = append(r.msgs, typedMessage(it.ID, rec.At, text))
		}
	case "AgentMessage":
		if text := it.text(); text != "" {
			body, footer := splitFooter(text)
			r.msgs = append(r.msgs, Message{ID: it.ID, At: rec.At, Kind: KindAgent, Text: body, Footer: footer})
		}
	case "CommandExecution":
		input, _ := json.Marshal(map[string]string{"command": it.command()})
		detail := string(input) + "\n\n" + it.Output
		switch {
		case it.Status == "declined":
			detail += "not run: declined"
		case it.ExitCode != nil && *it.ExitCode != 0:
			detail += "\nexit " + strconv.Itoa(*it.ExitCode)
		}
		r.tool(it.ID, rec.At, "Bash", input, detail)
	case "SubAgentActivity":
		if it.Kind == "started" {
			input, _ := json.Marshal(map[string]string{"description": strings.TrimPrefix(it.Agent, "/root/")})
			r.tool(it.ID, rec.At, "Agent", input, string(input))
		}
	default:
		if !codexSilent[it.Type] {
			r.skipped++
		}
	}
}

// codexSilent are the items a conversation shows nothing for, as it shows
// nothing for the like of Claude Code's: thinking, compaction, and an agent
// waiting for its subagent.
var codexSilent = map[string]bool{"Reasoning": true, "ContextCompaction": true, "CollabAgentToolCall": true}

// tool adds a tool run under a name the app counts in its own words.
func (r *codexLines) tool(id string, at time.Time, name string, input json.RawMessage, detail string) {
	line := toolSummary(name, input)
	r.msgs = append(r.msgs, Message{ID: id, At: at, Kind: KindTool, Text: line,
		Tool: &ToolRun{Name: name, Summary: line, Detail: capText(detail, ToolDetailMax)}})
}

// text is the item's words; a picture among them reads as one.
func (it codexItem) text() string {
	var parts []string
	for _, c := range it.Content {
		switch {
		case strings.EqualFold(c.Type, "text"):
			parts = append(parts, c.Text)
		case strings.Contains(strings.ToLower(c.Type), "image"):
			parts = append(parts, "[image]")
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// command is the command as it was asked for, without the shell that ran it.
func (it codexItem) command() string {
	if c := it.Command; len(c) == 3 && (c[1] == "-lc" || c[1] == "-c") {
		return c[2]
	}
	return strings.Join(it.Command, " ")
}
