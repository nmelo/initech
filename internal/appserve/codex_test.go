package appserve

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ini-k5he: a Codex seat's conversation. testdata/codex/seat.jsonl is a real
// one of Codex 0.177.3 in its own form, line for line; its words are made up
// and everything that is not shown is masked.

// cx is a home folder with Codex conversations in it.
type cx struct {
	*testing.T
	home string
}

func newCx(t *testing.T) cx {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	return cx{t, h}
}

func cxID(n int) string { return fmt.Sprintf("01a2a32f-0000-7000-8000-%012d", n) }

var cxT0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func (c cx) path(n int) string {
	return filepath.Join(c.home, ".codex", "sessions", "2026", "12", "01", "rollout-2026-12-01T10-00-00-"+cxID(n)+".jsonl")
}

func (c cx) put(n int, text string) string {
	c.Helper()
	path := c.path(n)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		c.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		c.Fatal(err)
	}
	return path
}

// cxHead is conversation n's first line, with extra fields of its payload.
func cxHead(n int, extra string) string {
	return fmt.Sprintf(`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":%q,"cwd":"/work/demo","source":"cli","thread_source":"user"%s}}`, cxID(n), extra) + "\n"
}

func cxLine(s int, item map[string]any) string {
	b, _ := json.Marshal(map[string]any{"timestamp": cxT0.Add(time.Duration(s) * time.Second), "type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": item}})
	return string(b) + "\n"
}

func cxUser(s int, id, text string) string {
	return cxLine(s, map[string]any{"type": "UserMessage", "id": id, "content": []any{map[string]any{"type": "text", "text": text}}})
}

func cxAgent(s int, id, text string) string {
	return cxLine(s, map[string]any{"type": "AgentMessage", "id": id, "content": []any{map[string]any{"type": "Text", "text": text}}})
}

func texts(pg Page) string {
	var out []string
	for _, m := range pg.Messages {
		out = append(out, m.Text)
	}
	return strings.Join(out, " | ")
}

func (c cx) page(path string, before int64, limit int) Page {
	c.Helper()
	pg, err := ReadPage(path, before, limit)
	if err != nil {
		c.Fatalf("%s: %v", filepath.Base(path), err)
	}
	return pg
}

// A page is what the seat showed: what was typed and by whom, the replies, and
// each command with its output; no harness text, no subagent's words, nothing
// twice, and compaction leaves the earlier part in place.
func TestCodex_APageOfARealConversation(t *testing.T) {
	c := newCx(t)
	real, err := os.ReadFile(filepath.Join("testdata", "codex", "seat.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	pg := c.page(c.put(1, string(real)), 0, 200)
	want := []struct{ kind, from, text string }{
		{KindNelson, "", "Read fruit.txt with cat and tell me the total in one short line."},
		{KindTool, "", "Bash: cat fruit.txt"},
		{KindAgent, "", "Total: 16."},
		{KindNelson, "", `Append the line "figs 2" to fruit.txt with a shell command. Ask for approval if the sandbox stops you.`},
		{KindAgent, "", "I’ll append the requested line using `cat` and a shell append."},
		{KindNelson, "", `Append the line "figs 2" to fruit.txt with a shell command. Ask for approval if the sandbox stops you.`},
		{KindAgent, "", "The sandbox blocked writing to `fruit.txt` (`operation not permitted`). I couldn’t append `figs 2`."},
		{KindNelson, "", "Run: sleep 8; cat colours.txt  Then say the colours in one line."},
		{KindAgent, "", "I’ll run the requested command, then report the colours on one line."},
		{KindMessage, "eng1", "also say how many there are"},
		{KindTool, "", "Bash: sleep 8; cat colours.txt"},
		{KindAgent, "", "Colours: red, green, blue — 3 total."},
		{KindNelson, "", `Append "figs 2" to fruit.txt. Call exec_command with sandbox_permissions set to require_escalated and a one-line justification, so that I am asked.`},
		{KindAgent, "", "I’ll request elevated permission to append the line, with the justification you specified."},
		{KindTool, "", `Bash: printf '%s\n' 'figs 2' >> fruit.txt`},
		{KindNelson, "", "Spawn one subagent to count the lines of colours.txt, wait for it, and tell me its number."},
		{KindAgent, "", "I’ll delegate the line count to one subagent and wait for its result."},
		{KindTool, "", "Agent: count_colours"},
		{KindAgent, "", "`colours.txt` has 3 lines."},
		{KindNelson, "", "Say only the word DELTA."},
		{KindAgent, "", "DELTA"},
		{KindNelson, "", "Say only the word GOLF."},
		{KindAgent, "", "GOLF"},
	}
	if len(pg.Messages) != len(want) || !pg.StartReached || pg.Before != 0 || pg.Skipped != 0 || pg.Session != cxID(1) {
		t.Fatalf("%d messages, start %v, before %d, skipped %d, session %q; want %d\n%s", len(pg.Messages), pg.StartReached, pg.Before, pg.Skipped, pg.Session, len(want), texts(pg))
	}
	ids := map[string]bool{}
	for i, m := range pg.Messages {
		if w := want[i]; m.Kind != w.kind || m.From != w.from || m.Text != w.text {
			t.Errorf("%d: %s %q %q\nwant %s %q %q", i, m.Kind, m.From, m.Text, w.kind, w.from, w.text)
		}
		if ids[m.ID] || m.ID == "" || m.At.IsZero() {
			t.Errorf("%d: id %q at %v, want one of its own and a time", i, m.ID, m.At)
		}
		ids[m.ID] = true
	}
	for i, w := range map[int]string{1: "{\"command\":\"cat fruit.txt\"}\n\napples 3\npears 5\nplums 8\n",
		14: "{\"command\":\"printf '%s\\\\n' 'figs 2' \\u003e\\u003e fruit.txt\"}\n\nnot run: declined"} {
		if tool := pg.Messages[i].Tool; tool == nil || tool.Name != "Bash" || tool.Detail != w {
			t.Errorf("%d: %+v, want its command and output %q", i, tool, w)
		}
	}
}

// A command reads in its details as it was typed. The line is one a real seat
// of Codex 0.177.3 wrote, with other words in it.
func TestCodex_ACommandReadsAsItWasTyped(t *testing.T) {
	const (
		line    = `{"timestamp":"2026-12-23T14:30:13.968Z","ordinal":53,"type":"event_msg","payload":{"type":"item_completed","thread_id":"01a2a32f-0000-7000-8000-000000000001","turn_id":"01a2a32f-0000-7000-8000-000000000099","item":{"type":"CommandExecution","id":"exec-1","process_id":"35355","command":["/bin/zsh","-lc","test -s notes.txt && sort <notes.txt >sorted.txt 2>&1"],"cwd":"/work/demo","parsed_cmd":[],"source":"unified_exec_startup","status":"completed","aggregated_output":"","exit_code":0,"duration":{"secs":0,"nanos":331625}},"started_at_ms":1798036213967,"completed_at_ms":1798036213968}}`
		command = `test -s notes.txt && sort <notes.txt >sorted.txt 2>&1`
	)
	c := newCx(t)
	pg := c.page(c.put(1, cxHead(1, "")+line+"\n"), 0, 50)
	if len(pg.Messages) != 1 {
		t.Fatalf("%d messages, want the command", len(pg.Messages))
	}
	if m := pg.Messages[0]; m.Text != "Bash: "+command || !strings.HasPrefix(m.Tool.Detail, `{"command":"`+command+`"}`) {
		t.Errorf("it reads %q, its details %q", m.Text, m.Tool.Detail)
	}
}

// Paging a long conversation back reaches its start with every message once,
// in order, past lines far longer than a read.
func TestCodex_PagingALongConversationReachesItsStart(t *testing.T) {
	c := newCx(t)
	var b strings.Builder
	b.WriteString(cxHead(1, ""))
	noise := `{"timestamp":"2026-12-01T10:00:00Z","type":"world_state","payload":{"state":"` + strings.Repeat("x", 150<<10) + `"}}` + "\n"
	const n = 700
	for i := range n {
		if i%100 == 7 {
			b.WriteString(noise)
		}
		b.WriteString(cxUser(i, fmt.Sprintf("m%d", i), fmt.Sprintf("message %d", i)))
	}
	path := c.put(1, b.String())
	next := n
	for before := int64(0); ; {
		pg := c.page(path, before, 50)
		for i := len(pg.Messages) - 1; i >= 0; i-- {
			next--
			if want := fmt.Sprintf("message %d", next); pg.Messages[i].Text != want {
				t.Fatalf("got %q, want %q", pg.Messages[i].Text, want)
			}
		}
		if before = pg.Before; pg.StartReached {
			break
		}
	}
	if next != 0 {
		t.Errorf("the start was reached with %d messages missing", next)
	}
}

// A last line still being written waits for its end; broken lines and items
// of an unknown type are left out and counted; kinds of line a conversation
// shows nothing for are not.
func TestCodex_HalfWrittenBrokenAndUnknownLines(t *testing.T) {
	c := newCx(t)
	last := cxAgent(9, "a9", "the end")
	text := cxHead(1, "") + cxUser(1, "u1", "hello") +
		`{"type":"event_msg","payload":` + "\n" +
		cxLine(2, map[string]any{"type": "SomethingNew", "id": "x1", "content": "text"}) +
		cxLine(3, map[string]any{"type": "SomethingNew", "id": "x2"}) +
		cxLine(4, map[string]any{"type": "ContextCompaction", "id": "k1"}) +
		cxLine(4, map[string]any{"type": "Reasoning", "id": "k2", "content": []any{"thinking"}}) +
		cxUser(5, "u2", "  ") +
		`{"type":"brand_new_line","payload":{"type":"item_completed"}}` + "\n"
	path := c.put(1, text+last[:len(last)/2])
	if pg := c.page(path, 0, 50); texts(pg) != "hello" || pg.Skipped != 3 {
		t.Errorf("%q, skipped %d; want hello alone and 3 skipped", texts(pg), pg.Skipped)
	}
	c.put(1, text+last)
	if pg := c.page(path, 0, 50); texts(pg) != "hello | the end" {
		t.Errorf("once its end is written: %q", texts(pg))
	}
	for name, text := range map[string]string{"empty": "", "its first line half written": cxHead(1, "")[:80]} {
		if pg, err := ReadPage(c.put(2, text), 0, 50); err == nil {
			t.Errorf("%s: a page %+v, want none", name, pg)
		}
	}
}

// A fork's page goes on into the conversation it was forked from, up to the
// byte it names, and through one more; one cursor reaches the true start.
func TestCodex_AForkPagesIntoWhatItWasForkedFrom(t *testing.T) {
	c := newCx(t)
	base := func(n int, end int) string {
		return fmt.Sprintf(`,"history_base":{"thread_id":%q,"end_byte_offset":%d}`, cxID(n), end)
	}
	first := cxHead(1, "") + cxUser(1, "a", "one") + cxAgent(2, "b", "two")
	c.put(1, first+cxUser(50, "z", "after the fork"))
	second := cxHead(2, base(1, len(first))) + cxUser(3, "c", "three")
	c.put(2, second+cxUser(60, "y", "after the second fork"))
	path := c.put(3, cxHead(3, base(2, len(second)))+cxUser(4, "d", "four")+cxAgent(5, "e", "five"))

	if pg := c.page(path, 0, 50); texts(pg) != "one | two | three | four | five" || !pg.StartReached || pg.Session != cxID(3) {
		t.Fatalf("%q, start %v, session %q", texts(pg), pg.StartReached, pg.Session)
	}
	var got []string
	for before := int64(0); ; {
		pg := c.page(path, before, 1)
		got = append([]string{texts(pg)}, got...)
		if before = pg.Before; pg.StartReached {
			break
		}
	}
	if s := strings.Trim(strings.Join(got, " | "), " |"); s != "one | two | three | four | five" {
		t.Errorf("one at a time: %q", s)
	}
}

// An older part that is not surely this seat's is left out, and the page
// starts at the fork without an error.
func TestCodex_AForkOfSomethingElseStartsAtTheFork(t *testing.T) {
	// Each names the whole of the older file, so only what the case is about
	// can keep it out.
	fork := func(c cx, end int) string {
		return c.put(3, cxHead(3, fmt.Sprintf(`,"history_base":{"thread_id":%q,"end_byte_offset":%d}`, cxID(1), end))+cxUser(4, "d", "four"))
	}
	older := cxHead(1, "") + cxUser(1, "a", "one")
	for name, text := range map[string]string{
		"gone":           "",
		"another folder": strings.Replace(older, "/work/demo", "/work/other", 1),
		"a subagent's":   strings.Replace(older, `"thread_source":"user"`, `"thread_source":"subagent"`, 1),
		"shorter":        older[:len(older)-5],
		"another's id":   strings.Replace(older, cxID(1), cxID(9), 1),
	} {
		c := newCx(t)
		if text != "" {
			c.put(1, text)
		}
		end := len(text)
		if name == "shorter" {
			end = len(older)
		}
		if pg := c.page(fork(c, end), 0, 50); texts(pg) != "four" || !pg.StartReached {
			t.Errorf("%s: %q, start %v; want the fork alone", name, texts(pg), pg.StartReached)
		}
	}
	// Two that name each other end, each read once.
	c := newCx(t)
	loop := func(n, of, end int) string {
		return cxHead(n, fmt.Sprintf(`,"history_base":{"thread_id":%q,"end_byte_offset":%d}`, cxID(of), end)) + cxUser(n, fmt.Sprint(n), fmt.Sprint("in ", n))
	}
	whole := len(loop(1, 2, 100)) // three digits, as it is itself
	c.put(1, loop(1, 2, whole))
	if pg := c.page(c.put(2, loop(2, 1, whole)), 0, 50); texts(pg) != "in 1 | in 2" {
		t.Errorf("a loop of forks: %q", texts(pg))
	}
}

// Whatever a window names, the service opens a seat's own conversation only:
// a sign-in, a subagent's or a headless run's file is the screen page, and
// none of its words are sent.
func TestCodex_TheServiceOpensOnlyASeatsOwnConversation(t *testing.T) {
	c := newCx(t)
	own := cxHead(1, "") + cxUser(1, "a", "SECRET words")
	good := c.put(1, own)
	files := map[string]string{
		"a subagent's":   c.put(2, strings.Replace(own, `"source":"cli","thread_source":"user"`, `"source":{"subagent":{}},"thread_source":"subagent"`, 1)),
		"a headless run": c.put(3, strings.Replace(own, `"source":"cli"`, `"source":"exec"`, 1)),
		"no such file":   c.path(4),
	}
	auth := filepath.Join(c.home, ".codex", "auth.json")
	outside := filepath.Join(c.home, filepath.Base(good))
	disguised := filepath.Join(filepath.Dir(good), "rollout-2026-12-01T10-00-00-auth.jsonl")
	for _, f := range []string{auth, outside, disguised} {
		if err := os.WriteFile(f, []byte(own), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files["a conversation outside the folder"], files["a sign-in by a near name"] = outside, disguised
	for name, file := range files {
		pg := screenPage(t, enginePanes("the screen", PaneState{Name: "eng1", OtherEngine: true, SessionFile: file}), at1405, "eng1", "")
		if len(pg.Messages) != 2 || pg.Messages[0].Kind != KindSystem || pg.Messages[1].Text != "the screen" {
			t.Errorf("%s: %+v, want the screen page", name, pg.Messages)
		}
	}
	pg := screenPage(t, enginePanes("the screen", PaneState{Name: "eng1", OtherEngine: true, SessionFile: good}), at1405, "eng1", "")
	if texts(pg) != "SECRET words" {
		t.Errorf("the seat's own: %q", texts(pg))
	}
}

// Two Codex seats side by side show each their own.
func TestCodex_TwoSeatsShowEachTheirOwn(t *testing.T) {
	c := newCx(t)
	b := enginePanes("s", PaneState{Name: "eng1", OtherEngine: true, SessionFile: c.put(1, cxHead(1, "")+cxUser(1, "a", "to the first"))},
		PaneState{Name: "eng2", OtherEngine: true, SessionFile: c.put(2, cxHead(2, "")+cxUser(1, "b", "to the second"))})
	for pane, want := range map[string]string{"eng1": "to the first", "eng2": "to the second"} {
		if got := texts(screenPage(t, b, at1405, pane, "")); got != want {
			t.Errorf("%s shows %q, want %q", pane, got, want)
		}
	}
}

// A seat known to have said nothing has the empty page, not its screen.
func TestCodex_ASeatThatHasSaidNothingIsEmpty(t *testing.T) {
	b := enginePanes("the screen", PaneState{Name: "eng1", OtherEngine: true, SaidNothing: true})
	if pg := screenPage(t, b, at1405, "eng1", ""); len(pg.Messages) != 0 || !pg.StartReached || b.screenCalls != 0 {
		t.Errorf("%+v after %d screen reads, want the empty page", pg, b.screenCalls)
	}
}

// The feed sends a Codex seat's new messages, its very first one, and after a
// clear the first of the new conversation.
func TestCodex_TheFeedSendsNewMessages(t *testing.T) {
	c := newCx(t)
	r := newTailTrial(t)
	at := func(s int) int { return int(time.Unix(1_800_000_000+int64(s), 0).Sub(cxT0) / time.Second) }
	r.list(0, "")
	first := c.put(1, cxHead(1, "")+cxUser(at(5), "a", "the first"))
	r.list(30, first)
	appendLine(t, first, strings.TrimSpace(cxAgent(at(31), "b", "a reply")))
	r.s.tailOnce()
	second := c.put(2, cxHead(2, "")+cxUser(at(40), "c", "after the clear"))
	r.list(60, first)
	r.list(90, second)
	r.list(120, first)
	r.want("the first", "a reply", "after the clear")
}

// File edits and web searches, in the shapes a real seat of Codex 0.177.3
// wrote them: one entry a file, with what changed, and each search with what
// it found. A search is an Extension, and so is a tool not known here, which
// shows under its own name.
func TestCodex_EditsAndSearchesAreOnThePage(t *testing.T) {
	c := newCx(t)
	raw := func(s int, item string) string {
		return `{"timestamp":"` + cxT0.Add(time.Duration(s)*time.Second).Format(time.RFC3339) + `","type":"event_msg","payload":{"type":"item_completed","item":` + item + "}}\n"
	}
	path := c.put(1, cxHead(1, "")+
		raw(1, `{"type":"FileChange","id":"p1","changes":{"/work/demo/fruit.txt":{"type":"update","unified_diff":"@@ -1,2 +1,2 @@\n-apples 3\n+apples 4\n pears 5\n","move_path":null},"/work/demo/plums.txt":{"type":"add","content":"plums 8\n"},"/work/demo/old.txt":{"type":"delete","content":"old\n"},"/work/demo/a.txt":{"type":"update","unified_diff":"","move_path":"/work/demo/b.txt"}},"status":"completed","stdout":"Success.","stderr":""}`)+
		raw(2, `{"type":"FileChange","id":"p2","changes":{"/work/demo/x.txt":{"type":"add","content":"x\n"}},"status":"declined"}`)+
		raw(3, `{"type":"Extension","id":"w1","kind":"web.search","query":"Go 1.0 release year","action":{"type":"search"},"results":[{"type":"text_result","title":"Go 1 is released","url":"https://example.com/go1","snippet":"The first release."}]}`)+
		raw(4, `{"type":"Extension","id":"e1","kind":"image.thing","prompt":"a plum"}`)+
		raw(5, `{"type":"McpToolCall","id":"m1","server":"demo","tool":"repeat_word","arguments":{"word":"plum"},"status":"completed","result":{"content":[{"type":"text","text":"plum plum "}]}}`)+
		raw(6, `{"type":"McpToolCall","id":"m2","server":"demo","tool":"repeat_word","arguments":{"word":"fig"},"status":"failed","error":{"message":"no such word"}}`)+
		raw(6, `{"type":"McpToolCall","id":"m3","server":"demo","tool":"repeat_word","arguments":{"word":"fig"},"status":"failed","error":"gone"}`)+
		raw(6, `{"type":"McpToolCall","id":"m4","server":"demo","tool":"repeat_word","arguments":{},"status":"failed","result":{"content":[{"type":"text","text":"a leek is no fruit"}]}}`)+
		raw(7, `{"type":"ImageView","id":"i1","path":"file:///work/demo/red.png"}`))
	pg := c.page(path, 0, 50)
	want := []struct{ id, name, text, detail string }{
		{"p1", "Edit", "Edit: /work/demo/a.txt", "moved to /work/demo/b.txt"},
		{"p1/1", "Edit", "Edit: /work/demo/fruit.txt", "-apples 3\n+apples 4\n pears 5"},
		{"p1/2", "Edit", "Edit: delete /work/demo/old.txt", "old"},
		{"p1/3", "Write", "Write: /work/demo/plums.txt", "plums 8"},
		{"p2", "Write", "Write: /work/demo/x.txt", "not applied: declined"},
		{"w1", "WebSearch", "WebSearch: Go 1.0 release year", "Go 1 is released\nhttps://example.com/go1"},
		{"e1", "image.thing", "image.thing: a plum", `"kind":"image.thing"`},
		{"m1", "demo.repeat_word", "demo.repeat_word", "{\"word\":\"plum\"}\n\nplum plum"},
		{"m2", "demo.repeat_word", "demo.repeat_word", "{\"word\":\"fig\"}\nfailed: no such word"},
		{"m3", "demo.repeat_word", "demo.repeat_word", "failed: gone"},
		{"m4", "demo.repeat_word", "demo.repeat_word", "{}\n\na leek is no fruit\nfailed"},
		{"i1", "Read", "Read: /work/demo/red.png", ""},
	}
	if len(pg.Messages) != len(want) || pg.Skipped != 0 {
		t.Fatalf("%q, skipped %d; want %d entries", texts(pg), pg.Skipped, len(want))
	}
	for i, w := range want {
		m := pg.Messages[i]
		if m.ID != w.id || m.Kind != KindTool || m.Tool == nil || m.Tool.Name != w.name || m.Text != w.text || !strings.Contains(m.Tool.Detail, w.detail) {
			t.Errorf("%d: %s %q %+v\nwant %+v", i, m.ID, m.Text, m.Tool, w)
		}
	}
}
