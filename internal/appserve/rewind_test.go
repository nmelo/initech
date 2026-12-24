package appserve

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// ini-eat4: a message taken back in Claude Code leaves the conversation.
// testdata/claude holds two real conversations of Claude Code 2.1.357, line for
// line; their words are made up, and what is not shown is masked.

// ccLine is a line of a Claude Code conversation, its parent first, as Claude
// Code writes them. Its type stands near the front, but in an answer behind the
// message: no answer of the real files has it before byte 1,200.
func ccLine(typ, id, parent, more string) string {
	p := "null"
	if parent != "" {
		p = `"` + parent + `"`
	}
	if more != "" {
		more = "," + more
	}
	if typ == "assistant" {
		return fmt.Sprintf(`{"parentUuid":%s,"isSidechain":false%s,"requestId":%q,"type":%q,"uuid":%q,"timestamp":"2026-12-01T10:00:00Z"}`, p, more, strings.Repeat("x", 1200), typ, id)
	}
	return fmt.Sprintf(`{"parentUuid":%s,"isSidechain":false,"type":%q%s,"uuid":%q,"timestamp":"2026-12-01T10:00:00Z"}`, p, typ, more, id)
}

func ccSays(who, id, parent, text string) string {
	b, _ := json.Marshal(text)
	return ccLine(who, id, parent, fmt.Sprintf(`"message":{"role":%q,"content":[{"type":"text","text":%s}]}`, who, b))
}

// ccUser is a typed message that counts as prompt n.
func ccUser(id, parent, text string, n int) string {
	b, _ := json.Marshal(text)
	return ccLine("user", id, parent, fmt.Sprintf(`"message":{"role":"user","content":%s},"turnPosition":{"promptIndex":%d,"turnIndex":%d}`, b, n, n))
}

func ccQueued(id, parent, text string) string {
	return ccLine("attachment", id, parent, fmt.Sprintf(`"attachment":{"type":"queued_command","prompt":%q,"commandMode":"prompt"}`, text))
}

func ccTool(id, parent, call string) string {
	return ccLine("assistant", id, parent, fmt.Sprintf(`"message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Read","input":{"path":%q}}]}`, call, call))
}

func ccResult(id, parent, call string) string {
	return ccLine("user", id, parent, fmt.Sprintf(`"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"read %s"}]}`, call, call))
}

const ccEmptyEnd = `{"type":"last-prompt","leafUuid":"00000000-0000-0000-0000-000000000000","explicit":true}`

var ccSystem, ccNote = func(id, parent string) string { return ccLine("system", id, parent, `"subtype":"turn_duration"`) },
	func(id, parent string) string {
		return ccLine("attachment", id, parent, `"attachment":{"type":"total_tokens_reminder"}`)
	}

func ccCompacted(id string) string {
	return ccLine("system", id, "", `"subtype":"compact_boundary"`)
}

// ccCases are conversations that begin with a turn, "a" and "re a", and what is
// left of each.
func ccCases() map[string]struct {
	lines []string
	want  string
} {
	quote := ccUser("x", "a1", "quoted", 2) + "\n" + ccEmptyEnd
	return map[string]struct {
		lines []string
		want  string
	}{
		"taken back":          {[]string{ccUser("u2", "a1", "b", 2), ccNote("n2", "u2"), ccUser("u3", "a1", "c", 2), ccNote("n3", "u3"), ccEmptyEnd, ccSays("assistant", "a3", "n3", "re c")}, "a | re a | c | re c"},
		"without an end mark": {[]string{ccUser("u2", "a1", "b", 2), ccNote("n2", "u2"), ccUser("u3", "a1", "c", 2), ccSays("assistant", "a3", "u3", "re c")}, "a | re a | b | c | re c"},
		"twice":               {[]string{ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), ccEmptyEnd, ccUser("u4", "a1", "d", 2), ccEmptyEnd}, "a | re a | d"},
		"only taken back":     {[]string{ccUser("u2", "a1", "b", 2), ccNote("n2", "u2")}, "a | re a | b"},
		"several turns": {[]string{ccUser("u2", "a1", "b", 2), ccTool("t2", "u2", "x.go"), ccResult("r2", "t2", "x.go"), ccSays("assistant", "a2", "r2", "re b"), ccSystem("s2", "a2"),
			ccUser("u3", "s2", "c", 3), ccSays("assistant", "a3", "u3", "re c"), ccUser("u4", "a1", "d", 2), ccEmptyEnd, ccSays("assistant", "a4", "u4", "re d")}, "a | re a | d | re d"},
		"several, one taken back among them": {[]string{ccUser("u2", "a1", "b", 2), ccSays("assistant", "a2", "u2", "re b"), ccUser("u3", "a2", "c", 3), ccUser("u4", "a2", "d", 3), ccEmptyEnd,
			ccUser("u5", "a1", "e", 2), ccEmptyEnd}, "a | re a | e"},
		"one queued": {[]string{ccQueued("q2", "a1", "b"), ccUser("u3", "a1", "c", 2), ccEmptyEnd}, "a | re a | c"},
		"housekeeping under it later": {[]string{ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), ccEmptyEnd, ccNote("n2", "u2"), ccSystem("s2", "n2"),
			ccSays("assistant", "a3", "u3", "re c")}, "a | re a | c | re c"},
		"another's result between": {[]string{ccTool("t1", "a1", "x.go"), ccUser("u2", "a1", "b", 2), ccResult("r1", "t1", "x.go"), ccSays("assistant", "a2", "r1", "read"), ccUser("u3", "a1", "c", 2), ccEmptyEnd},
			"a | re a | Read: x.go | read | c"},
		"the very start": {[]string{ccUser("u2", "a1", "b", 2), ccSays("assistant", "a2", "u2", "re b"), ccUser("u3", "a2", "c", 1), ccNote("n3", "u3"), ccEmptyEnd,
			ccSays("assistant", "a3", "n3", "re c"), ccUser("u4", "a3", "d", 2), ccSays("assistant", "a4", "u4", "re d"), ccUser("u5", "a4", "e", 3)}, "c | re c | d | re d | e"},
		"after the start, one on an old line": {[]string{ccUser("u2", "a1", "b", 2), ccSays("assistant", "a2", "u2", "re b"), ccUser("u3", "a2", "c", 1), ccEmptyEnd,
			ccSays("assistant", "a3", "u3", "re c"), ccUser("u4", "a1", "d", 2), ccEmptyEnd}, "c | re c | d"},
		"the start twice": {[]string{ccUser("u2", "a1", "b", 1), ccEmptyEnd, ccSays("assistant", "a2", "u2", "re b"), ccUser("u3", "a2", "c", 1), ccEmptyEnd}, "c"},

		// Sent and lost, or sent again: no end mark, so nobody took it back.
		"sent again":                      {[]string{ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "b", 2), ccSays("assistant", "a3", "u3", "re b")}, "a | re a | b | b | re b"},
		"lost, then another agent writes": {[]string{ccUser("u2", "a1", "b", 2), ccNote("n2", "u2"), ccUser("u3", "a1", "[from eng1] c", 2), ccSays("assistant", "a3", "u3", "re c")}, "a | re a | b | c | re c"},
		"end mark behind a long prompt":   {[]string{ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), strings.Replace(ccEmptyEnd, `"leafUuid"`, `"lastPrompt":"`+strings.Repeat("戻", 200)+`","leafUuid"`, 1)}, "a | re a | c"},
		"end mark one message later":      {[]string{ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), ccUser("u4", "u3", "d", 3), ccEmptyEnd}, "a | re a | b | c | d"},
		"end mark after the second is answered": {[]string{ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), ccSays("assistant", "a3", "u3", strings.Repeat("long ", 600)), ccEmptyEnd},
			"a | re a | b | c | " + strings.TrimSpace(strings.Repeat("long ", 600))},
		"a result of the first before the end mark": {[]string{ccUser("u2", "a1", "b", 2), ccTool("t2", "u2", "x.go"), ccUser("u3", "a1", "c", 2), ccResult("r2", "t2", "x.go"), ccEmptyEnd}, "a | re a | b | Read: x.go | c"},
		"a record that names an empty end":          {[]string{ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), ccLine("attachment", "n3", "u3", `"attachment":{"type":"total_tokens_reminder","leafUuid":"00000000-0000-0000-0000-000000000000"}`)}, "a | re a | b | c"},
		"end mark after the first is answered":      {[]string{ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), ccSays("assistant", "a2", "u2", "re b"), ccEmptyEnd}, "a | re a | b | c | re b"},
		"a record that names the role between": {[]string{ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), ccLine("attachment", "n3", "u3", `"attachment":{"type":"total_tokens_reminder","role":"assistant"}`), ccEmptyEnd,
			ccSays("assistant", "a3", "u3", "re c")}, "a | re a | c | re c"},

		"interrupted only": {[]string{ccUser("u2", "a1", "b", 2), ccSays("assistant", "a2", "u2", "half"), ccSays("user", "i2", "a2", "[Request interrupted by user]"), ccUser("u3", "i2", "c", 3)},
			"a | re a | b | half | [Request interrupted by user] | c"},
		"tools side by side": {[]string{ccUser("u2", "a1", "b", 2), ccTool("t2", "u2", "x.go"), ccTool("t3", "t2", "y.go"), ccResult("r2", "t2", "x.go"), ccResult("r3", "t3", "y.go"), ccSays("assistant", "a2", "r3", "re b")},
			"a | re a | b | Read: x.go | Read: y.go | re b"},
		"a note beside a result":      {[]string{ccTool("t2", "a1", "x.go"), ccNote("n2", "t2"), ccResult("r2", "t2", "x.go"), ccSays("assistant", "a2", "r2", "re b")}, "a | re a | Read: x.go | re b"},
		"two queued in a row":         {[]string{ccQueued("q2", "a1", "b"), ccQueued("q3", "q2", "c"), ccSays("assistant", "a3", "q3", "re")}, "a | re a | b | c | re"},
		"a subagent's":                {[]string{ccUser("u2", "a1", "b", 2), strings.Replace(ccUser("k2", "a1", "sub", 1), `"isSidechain":false`, `"isSidechain":true`, 1), ccSays("assistant", "a2", "u2", "re b")}, "a | re a | b | re b"},
		"a parent that is missing":    {[]string{ccUser("u2", "gone", "b", 2), ccUser("u3", "gone", "c", 2), ccEmptyEnd}, "a | re a | b | c"},
		"without a parent":            {[]string{ccUser("u2", "", "b", 2), ccUser("u3", "", "c", 2), ccEmptyEnd}, "a | re a | b | c"},
		"the first goes on after all": {[]string{ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), ccEmptyEnd, ccNote("n2", "u2"), ccSays("assistant", "a2", "n2", "re b")}, "a | re a | b | c | re b"},
		"a result gives it back":      {[]string{ccUser("u2", "a1", "b", 2), ccTool("t2", "u2", "x.go"), ccUser("u3", "a1", "c", 2), ccEmptyEnd, ccResult("r2", "t2", "x.go")}, "a | re a | b | Read: x.go | c"},
		"a compaction in between": {[]string{ccUser("u2", "a1", "b", 2), ccCompacted("k"), ccUser("u3", "k", "c", 1), ccEmptyEnd, ccSays("assistant", "a3", "u3", "re c")},
			"a | re a | b | c | re c"},
		"first prompt, no end mark":   {[]string{ccUser("u2", "a1", "b", 1), ccSays("assistant", "a2", "u2", "re b")}, "a | re a | b | re b"},
		"end mark, a later prompt":    {[]string{ccUser("u2", "a1", "b", 2), ccEmptyEnd, ccSays("assistant", "a2", "u2", "re b")}, "a | re a | b | re b"},
		"end mark after the answer":   {[]string{ccUser("u2", "a1", "b", 1), ccSays("assistant", "a2", "u2", "re b"), ccEmptyEnd}, "a | re a | b | re b"},
		"a message that quotes lines": {[]string{ccUser("u2", "a1", quote, 2), ccSays("assistant", "a2", "u2", quote), ccUser("u3", "a2", quote, 3)}, "a | re a | " + quote + " | " + quote + " | " + quote},
		"a line that is broken":       {[]string{ccUser("u2", "a1", "b", 2), "{half", ccSays("assistant", "a2", "u2", "re b")}, "a | re a | b | re b"},
	}
}

func ccStart() []string {
	return []string{ccUser("u1", "", "a", 1), ccSays("assistant", "a1", "u1", "re a")}
}

func idsOf(ms []Message) []string {
	ids := []string{}
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	return ids
}

// allPages reads path back to its start in pages of limit, from before on.
func allPages(t *testing.T, path string, before int64, limit int) []Message {
	t.Helper()
	var all []Message
	for n := 0; n < 200; n++ {
		pg, err := ReadPage(path, before, limit)
		if err != nil {
			t.Fatal(err)
		}
		all = append(slices.Clone(pg.Messages), all...)
		if before = pg.Before; pg.StartReached {
			if before != 0 {
				t.Errorf("the start's cursor is %d", before)
			}
			return all
		}
	}
	t.Fatal("paging does not reach the start")
	return nil
}

func TestRewind_ThePageHoldsWhatTheAgentHas(t *testing.T) {
	for name, c := range ccCases() {
		path := writeTranscript(t, append(ccStart(), c.lines...))
		for _, limit := range []int{50, 1, 2} {
			if got := texts(Page{Messages: allPages(t, path, 0, limit)}); got != c.want {
				t.Errorf("%s, %d a page:\n got %q\nwant %q", name, limit, got, c.want)
			}
		}
	}
}

func TestRewind_TwoRealConversations(t *testing.T) {
	for _, c := range []struct {
		file  string
		lines int // of it, 0 for all
		want  string
		gone  []string
	}{
		{"taken_back", 0, "plum | SECOND | third | fig | lime | kiwi", []string{"FIRST", "word fig"}},
		{"rewound", 111, "one | CHANGED | seven", []string{"FIRST", "two", "three", "four", "five", "six"}},
		{"rewound", 0, "eight", []string{"one", "CHANGED", "seven"}},
	} {
		raw, err := os.ReadFile(filepath.Join("testdata", "claude", c.file+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if c.lines > 0 {
			lines = lines[:c.lines]
		}
		got := texts(Page{Messages: allPages(t, writeTranscript(t, lines), 0, 4)})
		for _, w := range strings.Split(c.want, " | ") {
			if w != "fig" && !strings.Contains(got, "word "+strings.TrimSuffix(w, ".")) {
				t.Errorf("%s, %d lines: %q is not there: %s", c.file, c.lines, w, got)
			}
		}
		for _, g := range c.gone {
			if strings.Contains(got, g) {
				t.Errorf("%s, %d lines: %q is still there: %s", c.file, c.lines, g, got)
			}
		}
	}
}

// takenOf are the ids each taken_back event of s carries.
func takenOf(t *testing.T, s *Server) (events [][]string) {
	t.Helper()
	for _, e := range eventsOf(s, 0, "taken_back") {
		var d struct {
			Rig, Pane string
			IDs       []string
		}
		b, _ := json.Marshal(e.Data)
		if json.Unmarshal(b, &d); d.Rig != "alpha" || d.Pane != "eng1" || len(d.IDs) == 0 {
			t.Errorf("a taken_back event reads %s", b)
		}
		events = append(events, d.IDs)
	}
	return events
}

// A phone that had the pane open, and does what the events say, holds what the
// page holds: each message once, each taken back told once, whether the lines
// come one in a look or all in one.
func TestRewind_AnOpenPaneFollows(t *testing.T) {
	for name, c := range ccCases() {
		for _, atOnce := range []bool{false, true} {
			r := newTailTrial(t)
			path := writeTranscript(t, ccStart())
			r.list(0, path)
			held := idsOf(allPages(t, path, 0, 50))
			if atOnce {
				appendLine(t, path, strings.Join(c.lines, "\n"))
				r.s.tailOnce()
			} else {
				for _, ln := range c.lines {
					appendLine(t, path, ln)
					r.s.tailOnce()
				}
			}
			told := map[string]bool{}
			events, _, _ := r.s.Feed().Since(0)
			for _, e := range events {
				switch e.Type {
				case "transcript":
					id := e.Data.(TranscriptEvent).Message.ID
					if slices.Contains(held, id) || told[id] {
						t.Errorf("%s: %s is sent after it was", name, id)
					}
					held = append(held, id)
				case "taken_back":
					var d struct{ IDs []string }
					b, _ := json.Marshal(e.Data)
					json.Unmarshal(b, &d)
					for _, id := range d.IDs {
						i := slices.Index(held, id)
						if i < 0 || told[id] {
							t.Errorf("%s, at once %v: %s is taken back and was not held", name, atOnce, id)
							continue
						}
						told[id], held = true, slices.Delete(held, i, i+1)
					}
				}
			}
			want := idsOf(allPages(t, path, 0, 50))
			if name == "the first goes on after all" || name == "a result gives it back" {
				// Given back, it is on the page again; no event says so.
				want = slices.DeleteFunc(want, func(id string) bool { return told[id] })
			}
			slices.Sort(held)
			if slices.Sort(want); !slices.Equal(held, want) {
				t.Errorf("%s, at once %v: the phone holds %q, the page %q", name, atOnce, held, want)
			}
			takenOf(t, r.s)
		}
	}
}

// The owner's steps: what goes is told once the empty end mark is there, before
// the message that takes its place when one look finds both.
func TestRewind_TheEventComesWithTheEndMark(t *testing.T) {
	for want, looks := range map[string][]string{
		"transcript taken_back transcript": {ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2) + "\n" + ccEmptyEnd},
		"transcript transcript taken_back": {ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), ccEmptyEnd},
	} {
		r := newTailTrial(t)
		path := writeTranscript(t, ccStart())
		r.list(0, path)
		for i, ln := range looks {
			if got := takenOf(t, r.s); len(got) != 0 {
				t.Fatalf("told after look %d: %q", i, got)
			}
			appendLine(t, path, ln)
			r.s.tailOnce()
		}
		events, _, _ := r.s.Feed().Since(0)
		var types []string
		for _, e := range events {
			types = append(types, e.Type)
		}
		if got := takenOf(t, r.s); len(got) != 1 || !slices.Equal(got[0], []string{"u2"}) || strings.Join(types, " ") != want {
			t.Errorf("taken back %q, in the order %q, want %q", got, types, want)
		}
	}
}

// Many go in events of at most 500 ids.
func TestRewind_ManyGoInSeveralEvents(t *testing.T) {
	r := newTailTrial(t)
	lines, parent := ccStart(), "a1"
	for i := range 1201 {
		id := fmt.Sprintf("m%04d", i)
		lines = append(lines, ccUser(id, parent, "go", i+2))
		parent = id
	}
	path := writeTranscript(t, lines)
	r.list(0, path)
	appendLine(t, path, ccUser("u3", "a1", "c", 2)+"\n"+ccEmptyEnd)
	r.s.tailOnce()
	var sizes []int
	for _, ids := range takenOf(t, r.s) {
		sizes = append(sizes, len(ids))
	}
	if !slices.Equal(sizes, []int{500, 500, 201}) {
		t.Errorf("events of %v ids", sizes)
	}
}

// A cursor the phone got before something was taken back, or given back, in
// front of it still leads to the start with nothing missing.
func TestRewind_ACursorFromBefore(t *testing.T) {
	turn := func(id, parent, text string, n int) []string {
		return []string{ccUser("u"+id, parent, text, n), ccSays("assistant", "a"+id, "u"+id, "re "+text)}
	}
	base := slices.Concat(ccStart(), turn("2", "a1", "b", 2), turn("3", "a2", "c", 3), turn("4", "a3", "d", 4), turn("5", "a4", "e", 5))
	for name, later := range map[string][]string{
		"a rewind in front of it":  {ccUser("u6", "a1", "f", 2), ccEmptyEnd},
		"a rewind across it":       {ccUser("u6", "a3", "f", 4), ccEmptyEnd},
		"a rewind to the start":    {ccUser("u6", "a5", "f", 1), ccEmptyEnd},
		"taken back and gone back": {ccUser("u6", "a1", "f", 2), ccEmptyEnd, ccSays("assistant", "a9", "a5", "and on")},
	} {
		for limit := 1; limit <= 9; limit++ {
			path := writeTranscript(t, base)
			first, err := ReadPage(path, 0, limit)
			if err != nil {
				t.Fatal(err)
			}
			mid := path
			if name == "taken back and gone back" { // the cursor is from between the two
				appendLine(t, path, strings.Join(later[:2], "\n"))
				first, _ = ReadPage(path, 0, limit)
				appendLine(t, mid, later[2])
			} else {
				appendLine(t, path, strings.Join(later, "\n"))
			}
			held := map[string]bool{}
			if !first.StartReached {
				for _, m := range allPages(t, path, first.Before, 2) {
					held[m.ID] = true
				}
			}
			newest, _ := ReadPage(path, 0, limit)
			for _, m := range slices.Concat(first.Messages, newest.Messages) {
				held[m.ID] = true
			}
			whole, _ := ReadPage(path, 0, 50)
			for _, m := range whole.Messages {
				if !held[m.ID] && !first.StartReached && standsBefore(path, m.ID, first.Messages[0].ID) {
					t.Errorf("%s, %d a page: %q is missing on the way back", name, limit, m.Text)
				}
			}
		}
	}
}

// standsBefore reports that the line of id stands in front of that of other.
func standsBefore(path, id, other string) bool {
	raw, _ := os.ReadFile(path)
	return strings.Index(string(raw), `"uuid":"`+id+`"`) < strings.Index(string(raw), `"uuid":"`+other+`"`)
}

// The service keeps what it knows of a conversation and reads on; its page is
// the page read afresh, after every line, and for ten minutes only.
func TestRewind_ReadingOnIsReadingAfresh(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	k := &claudeScans{now: func() time.Time { return at }}
	for name, c := range ccCases() {
		path := writeTranscript(t, ccStart())
		for i, ln := range c.lines {
			appendLine(t, path, ln)
			kept, err := readPage(path, 0, 50, k.cut)
			fresh, _ := ReadPage(path, 0, 50)
			if a, b := texts(kept), texts(fresh); err != nil || a != b {
				t.Errorf("%s, after line %d: %q, afresh %q (%v)", name, i+1, a, b, err)
			}
		}
	}
	if len(k.kept) != len(ccCases()) {
		t.Errorf("%d kept", len(k.kept))
	}
	at = at.Add(scansKeep)
	path := writeTranscript(t, ccStart())
	readPage(path, 0, 50, k.cut)
	if len(k.kept) != 1 {
		t.Errorf("%d kept after ten minutes, want the one asked for", len(k.kept))
	}
	// A file written anew, and shorter, is read anew.
	appendLine(t, path, ccUser("u2", "a1", "b", 1)+"\n"+ccEmptyEnd+"\n"+ccUser("u3", "u2", strings.Repeat("long ", 200), 2))
	readPage(path, 0, 50, k.cut)
	os.WriteFile(path, []byte(strings.Join(ccStart(), "\n")+"\n"), 0o600)
	if pg, _ := readPage(path, 0, 50, k.cut); texts(pg) != "a | re a" {
		t.Errorf("a file written anew reads %q", texts(pg))
	}
}

// What an agent said before anyone typed is not taken back by the first message.
func TestRewind_TheFirstMessageTakesNothingBack(t *testing.T) {
	path := writeTranscript(t, []string{ccSays("assistant", "a0", "", "hello"), ccUser("u1", "a0", "a", 1), ccEmptyEnd, ccSays("assistant", "a1", "u1", "re a")})
	if pg, err := ReadPage(path, 0, 50); err != nil || texts(pg) != "hello | a | re a" {
		t.Errorf("%q, %v", texts(pg), err)
	}
}

// A line hangs where its own parent says, not one named inside it.
func TestRewind_OnlyALinesOwnParentCounts(t *testing.T) {
	own := ccSays("assistant", "a2", "u2", "x")
	inside := `{"origin":{"parentUuid":"u2"},"parentUuid":"a9","type":"assistant","uuid":"a3"}`
	taken := &claudeTaken{under: map[string]bool{"u2": true}}
	if !taken.hangs([]byte(own)) || taken.hangs([]byte(inside)) || !taken.under["a2"] || taken.under["a3"] {
		t.Errorf("under it: %v", taken.under)
	}
}

// A parent is found behind lines of any length, by the top of its line alone, and
// a file without it is read to its start once.
func TestRewind_TheParentIsFoundHoweverFar(t *testing.T) {
	for _, size := range []int{0, 60 << 10, 70 << 10, 3 << 20, 20 << 20} {
		long := ccSays("assistant", "long", "p", strings.Repeat("x", size))
		quote := ccLine("attachment", "q", "p", `"attachment":{"type":"file","uuid":"p"}`)
		raw := strings.NewReader(strings.Join([]string{ccUser("first", "", "a", 1), ccUser("p", "first", "b", 2), long, quote, ccUser("m", "p", "c", 3)}, "\n") + "\n")
		at, found := lineOf(raw, raw.Size(), "p")
		if b := int64(len(ccUser("first", "", "a", 1)) + 1); !found || at.from != b || at.to != b+int64(len(ccUser("p", "first", "b", 2))+1) {
			t.Errorf("behind %d bytes: %v at %v", size, found, at)
		}
		if _, found := lineOf(raw, raw.Size(), "gone"); found {
			t.Errorf("behind %d bytes: found one that is not there", size)
		}
	}
}

// Who asks only when something was said last reads no whole file.
func TestRewind_TheTimeOfTheNewestReadsNoSpans(t *testing.T) {
	r := newTailTrial(t)
	path := writeTranscript(t, append(ccStart(), ccUser("u2", "a1", "b", 2), ccUser("u3", "a1", "c", 2), ccEmptyEnd))
	r.list(0, path)
	if len(r.s.scans.kept) != 0 {
		t.Error("the first look at a pane read its conversation whole")
	}
}
