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

// ini-k5he: a Grok seat's conversation. testdata/grok/seat.jsonl is a real one
// of Grok 1.0.116 in its own form, line for line; its words are made up, and
// everything that is not shown is masked.

func gkPath(home string, n int) string {
	return filepath.Join(home, ".grok", "sessions", "%2Fwork%2Fdemo", cxID(n), "updates.jsonl")
}

// putGrok writes conversation n with its summary, kind "" for a plain one.
func (c cx) putGrok(n int, kind, text string) string {
	c.Helper()
	path := gkPath(c.home, n)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		c.Fatal(err)
	}
	head := fmt.Sprintf(`{"info":{"id":%q},"session_kind":%q,"current_model_id":"grok-4.5"}`, cxID(n), kind)
	for file, words := range map[string]string{path: text, filepath.Join(filepath.Dir(path), "summary.json"): head} {
		if err := os.WriteFile(file, []byte(words), 0o600); err != nil {
			c.Fatal(err)
		}
	}
	return path
}

// gkLine is an event s seconds in. It is written an hour later, as a fork's
// copy is.
func gkLine(s int, update map[string]any) string {
	method := "session/update"
	if update["sessionUpdate"] == "turn_completed" {
		method = "_x.ai/session/update"
	}
	b := inputJSON(map[string]any{"timestamp": cxT0.Unix() + 3600, "timestamp_us": (cxT0.Unix() + 3600) * 1e6, "method": method,
		"params": map[string]any{"update": update, "_meta": map[string]any{"eventId": fmt.Sprintf("e-%d", s), "agentTimestampMs": cxT0.UnixMilli() + int64(s)*1000}}})
	return string(b) + "\n"
}

func gkSays(s int, who, text string) string {
	return gkLine(s, map[string]any{"sessionUpdate": who + "_message_chunk", "content": map[string]any{"type": "text", "text": text}})
}

func gkRuns(s int, id, command string) string {
	return gkLine(s, map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "title": "run_terminal_command", "rawInput": map[string]any{"command": command}})
}

func gkResult(s int, id, status, text string) string {
	return gkLine(s, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": status,
		"content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": text}}}})
}

// undated is ln without the time it happened.
func undated(ln string) string {
	var v map[string]any
	json.Unmarshal([]byte(ln), &v)
	delete(v["params"].(map[string]any)["_meta"].(map[string]any), "agentTimestampMs")
	b, _ := json.Marshal(v)
	return string(b) + "\n"
}

func gkEnds(s int, why string) string {
	return gkLine(s, map[string]any{"sessionUpdate": "turn_completed", "stop_reason": why})
}

func TestGrok_APageOfARealConversation(t *testing.T) {
	c := newCx(t)
	raw, err := os.ReadFile("testdata/grok/seat.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	pg := c.page(c.putGrok(1, "", string(raw)), 0, 200)
	if pg.Session != cxID(1) || !pg.StartReached || pg.Skipped != 0 {
		t.Errorf("session %q, start %v, %d skipped", pg.Session, pg.StartReached, pg.Skipped)
	}
	var got []string
	ids := map[string]bool{}
	detail := map[string]string{}
	for i, m := range pg.Messages {
		if m.ID == "" || ids[m.ID] {
			t.Errorf("message %d has the id %q again", i, m.ID)
		}
		ids[m.ID] = true
		if i > 0 && m.At.Before(pg.Messages[i-1].At) || m.At.Year() != 2026 {
			t.Errorf("message %d is at %v", i, m.At)
		}
		line, _, _ := strings.Cut(m.Text, "\n")
		got = append(got, m.Kind+": "+line)
		if m.Tool != nil {
			detail[line] += m.Tool.Detail
		}
	}
	want := strings.Split(strings.TrimSpace(`
nelson: Run the shell command: ls -l. Then read notes.txt. Then i…
agent: I'll run `+"`ls -l`, read `notes.txt`"+`, then replace "plums" …
tool: Bash: List files with details
tool: Read: /work/demo/notes.txt
agent: Replacing "plums" with "pears" in `+"`notes.txt`"+`.
tool: Edit: /work/demo/notes.txt
agent: Done.
nelson: Run: ls nosuchfile. Then create poem.txt with two lines abou…
agent: I'll track the three steps in a todo list and work through t…
tool: TodoWrite
tool: Bash: List nonexistent file (expect failure)
tool: WebSearch: plum cake
tool: TodoWrite
tool: Write: /work/demo/poem.txt
tool: TodoWrite
agent: All three steps are done.
nelson: smile 🙂 and 日本
agent: 🙂
nelson: second line: use a subagent to count the lines of colours.txt
agent: I'll spawn a subagent to count the lines in `+"`colours.txt`"+`.
tool: Agent: Count colours.txt lines
agent: `+"`colours.txt` has **3** lines."+`
nelson: say only plum
agent: plum
nelson: say only fig
agent: fig
nelson: Run: rm poem.txt
agent: Deleting `+"`poem.txt`"+` as requested.
tool: Bash: Delete poem.txt
nelson: Run in the foreground: sleep 25; echo woke
tool: Bash: Sleep 25s then echo woke
nelson: Write 250 words about plums in three paragraphs with a headi…
agent: I'll write the plum piece, then run `+"`echo end`"+`.
tool: Bash: Echo end as requested
agent: ## Plums: Nature’s Sweet Stone Fruit`), "\n")
	for i := range max(len(got), len(want)) {
		if i >= len(got) || i >= len(want) || !strings.HasPrefix(got[i], strings.TrimSuffix(want[i], "…")) {
			t.Fatalf("message %d:\n got %q\nwant %q", i, got[min(i, len(got)):min(i+2, len(got))], want[min(i, len(want)):min(i+2, len(want))])
		}
	}
	for tool, words := range map[string][]string{
		"Bash: List files with details":                {`"command":"ls -l"`, "total 2\ncolours.txt"},
		"Read: /work/demo/notes.txt":                   {"one plum\ntwo plums"},
		"Edit: /work/demo/notes.txt":                   {`"old_string":"plums"`, `"new_string":"pears"`},
		"Bash: List nonexistent file (expect failure)": {"No such file or directory\nexit 1"},
		"WebSearch: plum cake":                         {`{"query":"plum cake"}`, "https://example.com/cake/1\nhttps://example.com/cake/2"},
		"Write: /work/demo/poem.txt":                   {`"content":"Purple plums`},
		"Agent: Count colours.txt lines":               {"has 3 lines."},
		"Bash: Delete poem.txt":                        {`"command":"rm poem.txt"`, "User rejected the execution"},
		"Bash: Sleep 25s then echo woke":               {"cut off"},
		"Bash: Echo end as requested":                  {"\n\nend"},
	} {
		for _, w := range words {
			if !strings.Contains(detail[tool], w) {
				t.Errorf("%s lacks %q: %s", tool, w, detail[tool])
			}
		}
	}
	for tool, d := range detail {
		if strings.Contains(d, "subagent_meta") || strings.Contains(d, "cut off") != (tool == "Bash: Sleep 25s then echo woke") || strings.Contains(d, "exit 0") {
			t.Errorf("%s says too much: %s", tool, d)
		}
	}
}

// Pages of any size put together are the one page, results of runs that a page
// cut through included.
func TestGrok_PagesOfAnySizeAreTheWholeConversation(t *testing.T) {
	c := newCx(t)
	raw, _ := os.ReadFile("testdata/grok/seat.jsonl")
	path := c.putGrok(1, "", string(raw))
	whole, _ := json.Marshal(c.page(path, 0, 200).Messages)
	for _, size := range []int{1, 3, 7} {
		var all []Message
		for before, n := int64(0), 0; ; n++ {
			pg := c.page(path, before, size)
			all = append(append([]Message{}, pg.Messages...), all...)
			if before = pg.Before; pg.StartReached {
				break
			}
			if n > 100 {
				t.Fatal("paging does not reach the start")
			}
		}
		if got, _ := json.Marshal(all); string(got) != string(whole) {
			t.Errorf("pages of %d differ from the whole", size)
		}
	}
}

// A run that waits for an approval is there with no end. An end that lies after
// the page is found, and an end of a later turn is not taken for it.
func TestGrok_ARunAndItsEnd(t *testing.T) {
	c := newCx(t)
	ask := gkSays(1, "user", "go") + gkRuns(2, "a", "make")
	for name, w := range map[string]struct{ after, detail string }{
		"waiting":           {"", `{"command":"make"}`},
		"described":         {gkResult(3, "a", "", "Make it"), `{"command":"make"}`},
		"running":           {gkResult(3, "a", "in_progress", "half"), `{"command":"make"}`},
		"done":              {gkResult(3, "a", "completed", "built"), "{\"command\":\"make\"}\n\nbuilt"},
		"refused":           {gkResult(3, "a", "failed", "User rejected it"), "{\"command\":\"make\"}\n\nUser rejected it"},
		"cut off":           {gkEnds(3, "cancelled"), "{\"command\":\"make\"}\n\ncut off"},
		"another's result":  {gkResult(3, "b", "completed", "other"), `{"command":"make"}`},
		"a later turn's":    {gkEnds(3, "end_turn") + gkSays(4, "user", "x") + gkEnds(5, "cancelled"), `{"command":"make"}`},
		"done, then ends":   {gkResult(3, "a", "completed", "built") + gkEnds(4, "cancelled"), "{\"command\":\"make\"}\n\nbuilt"},
		"broken in between": {"{\n" + gkResult(3, "a", "completed", "built"), "{\"command\":\"make\"}\n\nbuilt"},
	} {
		path := c.putGrok(1, "", ask+w.after)
		if pg := c.page(path, 0, 50); len(pg.Messages) < 2 || pg.Messages[1].Tool.Detail != w.detail {
			t.Errorf("%s, in one page: %q, want %q", name, pg.Messages[1].Tool.Detail, w.detail)
		}
		if pg := c.page(path, int64(len(ask)), 50); len(pg.Messages) != 2 || pg.Messages[1].Tool.Detail != w.detail {
			t.Errorf("%s, after the page: %q, want %q", name, pg.Messages[1].Tool.Detail, w.detail)
		}
	}
}

// What is not a message shows nothing; what is broken or not known is counted.
func TestGrok_WhatIsNotShown(t *testing.T) {
	c := newCx(t)
	event := func(s int, what string) string { return gkLine(s, map[string]any{"sessionUpdate": what}) }
	own := func(ln string) string { return strings.Replace(ln, `"session/update"`, `"_x.ai/session/update"`, 1) }
	pg := c.page(c.putGrok(1, "", gkSays(1, "user", "[from eng1] hello")+event(2, "plan")+
		gkLine(3, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "hm"}})+
		own(event(4, "hook_execution"))+own(event(5, "rewind_marker"))+own(event(6, "of a later Grok"))+gkResult(7, "gone", "completed", "x")+
		gkSays(8, "agent", " ")+gkLine(9, map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "image", "data": "x"}})+
		gkSays(10, "agent", "done\n\n▶ your call")+"not json\n"+event(11, "a new kind")+
		gkLine(12, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t", "title": "a_new_tool", "rawInput": map[string]any{"path": "x.go"}})+
		`{"half`), 0, 50)
	if got := texts(pg); got != "hello | [image] | done | a_new_tool: x.go" || pg.Skipped != 2 {
		t.Errorf("%q with %d skipped, want 2", got, pg.Skipped)
	}
	if m := pg.Messages[0]; m.Kind != KindMessage || m.From != "eng1" {
		t.Errorf("another agent's message reads as %s from %q", m.Kind, m.From)
	}
	if f := pg.Messages[2].Footer; len(f) != 1 {
		t.Errorf("the reply's footer is %q", f)
	}
}

func gkPrompt(s, n int, text string) string {
	return gkLine(s, map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": text}, "_meta": map[string]any{"promptIndex": n}})
}

func gkRewind(s int, to any) string {
	return gkLine(s, map[string]any{"sessionUpdate": "rewind_marker", "target_prompt_index": to})
}

// gkRewinds are conversations with rewinds, and what is left of each.
func gkRewinds() map[string]struct{ log, want string } {
	turn := func(s, n int, text string) string { return gkPrompt(s, n, text) + gkSays(s+1, "agent", "re "+text) }
	abc := turn(1, 0, "a") + turn(3, 1, "b") + turn(5, 2, "c")
	return map[string]struct{ log, want string }{
		"none":                 {abc, "a | re a | b | re b | c | re c"},
		"the last":             {abc + gkRewind(9, 2), "a | re a | b | re b"},
		"two, then more":       {abc + gkRewind(9, 1) + turn(10, 1, "d"), "a | re a | d | re d"},
		"twice":                {abc + gkRewind(9, 2) + turn(10, 2, "d") + gkRewind(12, 1) + turn(13, 1, "e"), "a | re a | e | re e"},
		"two apart":            {turn(1, 0, "a") + turn(3, 1, "b") + gkRewind(5, 1) + turn(6, 1, "c") + turn(8, 2, "d") + gkRewind(10, 2) + turn(11, 2, "e"), "a | re a | c | re c | e | re e"},
		"back, two, one back":  {abc + gkRewind(9, 1) + turn(10, 1, "d") + turn(12, 2, "e") + gkRewind(14, 2), "a | re a | d | re d"},
		"all of it":            {abc + gkRewind(9, 0), ""},
		"to where it is":       {abc + gkRewind(9, 3), "a | re a | b | re b | c | re c"},
		"a mark that is empty": {abc + gkRewind(9, nil), "a | re a | b | re b | c | re c"},
		"the words in a text":  {turn(1, 0, `"rewind_marker"`), `"rewind_marker" | re "rewind_marker"`},
	}
}

// The turns a rewind took back are not on the page, whatever its size: the
// agent no longer knows them.
func TestGrok_ARewoundTurnIsLeftOut(t *testing.T) {
	c := newCx(t)
	for name, w := range gkRewinds() {
		path := c.putGrok(1, "", w.log)
		if got := texts(c.page(path, 0, 50)); got != w.want {
			t.Errorf("%s: %q, want %q", name, got, w.want)
		}
		var one []string
		for before, n := int64(0), 0; n < 20; n++ {
			pg := c.page(path, before, 1)
			if len(pg.Messages) > 0 {
				one = append([]string{texts(pg)}, one...)
			}
			if before = pg.Before; pg.StartReached {
				break
			}
		}
		if got := strings.Join(one, " | "); got != w.want {
			t.Errorf("%s, one by one: %q, want %q", name, got, w.want)
		}
	}
}

// A tool run's three lines, each in a look of its own, are one event on the
// feed. A pane that moves to a fork sends what was said since, and none of the
// history: a line there is written anew and keeps when it was said, or, should
// one not, is never sent.
func TestGrok_TheFeedSendsEachMessageOnce(t *testing.T) {
	c := newCx(t)
	r := newTailTrial(t)
	at := func(s int) int { return int(time.Unix(1_800_000_000+int64(s), 0).Sub(cxT0) / time.Second) }
	r.list(0, "")
	said := gkSays(at(5), "user", "the first")
	first := c.putGrok(1, "", said)
	r.list(30, first)
	for _, ln := range []string{gkRuns(at(31), "a", "make"), gkResult(at(32), "a", "", "Make it"), gkResult(at(33), "a", "completed", "built")} {
		appendLine(t, first, strings.TrimSpace(ln))
		r.s.tailOnce()
		said += ln
	}
	fork := c.putGrok(2, "fork", undated(gkSays(at(4), "user", "old, and does not say when"))+said+undated(gkSays(at(34), "user", "old too"))+gkSays(at(50), "user", "in the fork"))
	r.list(60, fork)
	later := c.putGrok(3, "fork", undated(gkSays(at(4), "user", "all that is old does not say when"))+gkSays(at(70), "user", "in the next"))
	r.list(90, later)
	appendLine(t, later, strings.TrimSpace(undated(gkSays(at(91), "user", "new, and does not say when"))))
	r.s.tailOnce()
	r.want("the first", "Bash: make", "in the fork", "in the next", "new, and does not say when")
	for _, e := range eventsOf(r.s, 0, "transcript") {
		if m := e.Data.(TranscriptEvent).Message; m.At.IsZero() {
			t.Errorf("%q reaches the phone without a time", m.Text)
		}
	}
}

// A line that does not say when it was said takes its neighbour's time on a
// page.
func TestGrok_ALineWithoutATimeHasItsNeighbours(t *testing.T) {
	c := newCx(t)
	if pg := c.page(c.putGrok(1, "", undated(gkSays(1, "user", "a"))), 0, 50); len(pg.Messages) != 1 || !pg.Messages[0].At.IsZero() {
		t.Errorf("no neighbour has a time: %+v", pg.Messages)
	}
	pg := c.page(c.putGrok(1, "", undated(gkSays(1, "user", "a"))+gkSays(2, "agent", "b")+undated(gkSays(3, "user", "c"))+gkSays(60, "agent", "d")), 0, 50)
	for i, s := range []int{2, 2, 2, 60} {
		if got, want := pg.Messages[i].At, cxT0.Add(time.Duration(s)*time.Second); !got.Equal(want) {
			t.Errorf("message %d is at %v, want %v", i, got, want)
		}
	}
}

// A subagent's conversation is not a seat's, a fork is, and a file by another
// path is never opened.
func TestGrok_OnlyASeatsOwnConversationOpens(t *testing.T) {
	c := newCx(t)
	for kind, opens := range map[string]bool{"": true, "fork": true, "subagent": false} {
		pg, err := ReadPage(c.putGrok(1, kind, gkSays(1, "user", "hi")), 0, 50)
		if (err == nil) != opens || opens && texts(pg) != "hi" {
			t.Errorf("kind %q: %q, %v", kind, texts(pg), err)
		}
	}
	hidden := filepath.Join(filepath.Dir(gkPath(c.home, 1)), "chat_history.jsonl")
	if err := os.WriteFile(hidden, []byte(gkSays(1, "user", "secret")), 0o600); err != nil {
		t.Fatal(err)
	}
	if pg, err := ReadPage(hidden, 0, 50); err == nil {
		t.Errorf("another file of Grok's folder gives %q", texts(pg))
	}
	if f, _, err := openTail(hidden); err == nil {
		f.Close()
		t.Error("the feed opened another file of Grok's folder")
	}
}
