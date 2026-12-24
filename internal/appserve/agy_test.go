package appserve

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/agylog"
)

// ini-k5he: an Antigravity seat's conversation. testdata/agy/seat.jsonl is a
// real one of agy 1.6.3 in its own form, line for line; its words are made up,
// and everything that is not shown is masked.

func agID(n int) string { return fmt.Sprintf("01a2a32f-0000-4000-8000-%012d", n) }

func (c cx) putAgy(n int, text string) string {
	c.Helper()
	path := agylog.Path(agID(n))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		c.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		c.Fatal(err)
	}
	return path
}

// agLine is step n, s seconds in, with its number first, as agy writes it.
func agLine(s, n int, what string, more map[string]any) string {
	rest := map[string]any{"type": what, "source": "MODEL", "status": "DONE", "created_at": cxT0.Add(time.Duration(s) * time.Second)}
	for k, v := range more {
		rest[k] = v
	}
	b := inputJSON(rest)
	return fmt.Sprintf(`{"step_index":%d,%s`, n, b[1:]) + "\n"
}

func agUser(s, n int, text string) string {
	return agLine(s, n, "USER_INPUT", map[string]any{"source": "USER_EXPLICIT", "content": "<USER_REQUEST>\n" + text + "\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nthe time\n</ADDITIONAL_METADATA>"})
}

func agSays(s, n int, text string, commands ...string) string {
	var tools []any
	for _, c := range commands {
		tools = append(tools, map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": c}})
	}
	return agLine(s, n, "PLANNER_RESPONSE", map[string]any{"content": text, "tool_calls": tools, "model": "gemini-helium-low"})
}

func agResult(s, n int, status, text string) string {
	return agLine(s, n, "GENERIC", map[string]any{"status": status, "content": "Created At: 2026-12-01T10:00:00Z\nCompleted At: 2026-12-01T10:00:01Z\n" + text})
}

func TestAgy_APageOfARealConversation(t *testing.T) {
	c := newCx(t)
	raw, err := os.ReadFile("testdata/agy/seat.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	path := c.putAgy(1, string(raw))
	pg := c.page(path, 0, 200)
	if pg.Session != agID(1) || !pg.StartReached || pg.Skipped != 0 {
		t.Errorf("session %q, start %v, %d skipped", pg.Session, pg.StartReached, pg.Skipped)
	}
	want := []string{
		"nelson: Run the shell command: ls -l. Then read notes.txt.",
		"tool: Bash: List directory contents", "tool: Read: /work/demo/notes.txt", "tool: Edit: /work/demo/notes.txt", "agent: Ran `ls -l`:",
		"nelson: Run: ls nosuchfile.", "tool: Bash: ", "tool: Write: /work/demo/poem.txt", "tool: WebSearch: plum cake", "agent: 1. Ran `ls nosuchfile`",
		"nelson: Run: rm poem.txt", "tool: Bash: Remove poem.txt", "agent: Removed `poem.txt`",
		"nelson: Run in the foreground: sleep 25; echo woke", "tool: Bash: Sleep and echo woke",
		"nelson: then say only melon 🙂 日本", "agent: melon 🙂 日本",
		"nelson: Run: touch new.txt", "tool: Bash: ", "agent: Created [new.txt]",
		"nelson: Use a subagent to count", "tool: Agent: Read /work/demo/colours.txt", "agent: I have delegated counting", "agent: [colours.txt]",
		"nelson: say only fig", "agent: fig",
		"nelson: Run: rm new.txt", "tool: Bash: Remove new.txt",
		"nelson: Write 200 words", "agent: ## The Quiet Versatility of Plums",
		"nelson: /compact", "nelson: say only plum", "agent: plum",
	}
	ids, detail := map[string]bool{}, map[string]string{}
	for i, m := range pg.Messages {
		if m.ID == "" || ids[m.ID] {
			t.Errorf("message %d has the id %q again", i, m.ID)
		}
		ids[m.ID] = true
		if i > 0 && m.At.Before(pg.Messages[i-1].At) || m.At.Year() != 2026 {
			t.Errorf("message %d is at %v", i, m.At)
		}
		if i >= len(want) || !strings.HasPrefix(m.Kind+": "+m.Text, want[i]) {
			t.Fatalf("message %d is %s: %.80q, want %q", i, m.Kind, m.Text, want[min(i, len(want)-1)])
		}
		if m.Tool != nil {
			detail[want[i]] += m.Tool.Detail
			if strings.Contains(m.Tool.Detail, "Created At") || strings.Contains(m.Tool.Detail, "\r") {
				t.Errorf("%s says too much: %q", m.Text, m.Tool.Detail)
			}
		} else if strings.Contains(m.Text, "USER_REQUEST") || strings.Contains(m.Text, "METADATA") {
			t.Errorf("message %d carries agy's notes: %q", i, m.Text)
		}
	}
	if len(pg.Messages) != len(want) {
		t.Errorf("%d messages, want %d", len(pg.Messages), len(want))
	}
	for tool, words := range map[string]string{
		"tool: Bash: List directory contents": "total 16\n15 colours.txt",
		"tool: Read: /work/demo/notes.txt":    "one plum\ntwo plums",
		"tool: Edit: /work/demo/notes.txt":    `"Replacement":"two pears"`,
		"tool: Bash: ":                        "Command exited with code 1.",
		"tool: Write: /work/demo/poem.txt":    "Created file.",
		"tool: WebSearch: plum cake":          "Two kinds of cake.",
		"tool: Bash: Sleep and echo woke":     "\n\ncut off",
		"tool: Bash: Remove new.txt":          "user denied permission",
	} {
		if !strings.Contains(detail[tool], words) {
			t.Errorf("%s lacks %q: %s", tool, words, detail[tool])
		}
	}
	whole, _ := json.Marshal(pg.Messages)
	for _, size := range []int{1, 3, 7} {
		var all []Message
		for before, n := int64(0), 0; n < 100; n++ {
			part := c.page(path, before, size)
			all = append(append([]Message{}, part.Messages...), all...)
			if before = part.Before; part.StartReached {
				break
			}
		}
		if got, _ := json.Marshal(all); string(got) != string(whole) {
			t.Errorf("pages of %d differ from the whole", size)
		}
	}
}

// A command reads in its details as it was typed, for agy and for Grok.
func TestAgyAndGrok_ACommandReadsAsItWasTyped(t *testing.T) {
	c := newCx(t)
	const command = `make && ./run <in >out 2>&1`
	for name, path := range map[string]string{
		"agy":  c.putAgy(1, agSays(1, 0, "", command)),
		"Grok": c.putGrok(1, "", gkRuns(1, "a", command)),
	} {
		pg := c.page(path, 0, 50)
		if len(pg.Messages) != 1 || pg.Messages[0].Tool.Detail != `{"command":"`+command+`"}` {
			t.Errorf("%s: %+v", name, pg.Messages)
		}
	}
}

// Each result goes to its own tool by its step, whichever is written first, on
// the page and when it lies after it. What waits, or was left with no result, has
// none.
func TestAgy_AResultGoesToItsTool(t *testing.T) {
	c := newCx(t)
	ask := agUser(1, 0, "go") + agSays(2, 1, "both", "one", "two")
	for name, w := range map[string]struct{ after, one, two string }{
		"waiting":          {"", "", ""},
		"in order":         {agResult(3, 2, "DONE", "1st") + agResult(3, 3, "DONE", "2nd"), "\n\n1st", "\n\n2nd"},
		"the second first": {agResult(3, 3, "DONE", "2nd") + agResult(3, 2, "DONE", "1st"), "\n\n1st", "\n\n2nd"},
		"one still runs":   {agResult(3, 3, "DONE", "2nd"), "", "\n\n2nd"},
		// The first waits for an approval while the second runs, and so begins
		// later.
		"the first begins later": {agResult(3, 3, "DONE", "2nd") + agResult(9, 2, "DONE", "1st"), "\n\n1st", "\n\n2nd"},
		"stopped":                {agResult(3, 2, "CANCELED", "Step was canceled") + agResult(3, 3, "DONE", "2nd"), "\n\ncut off", "\n\n2nd"},
		"refused":                {agLine(3, 2, "GENERIC", map[string]any{"status": "ERROR", "error": "denied", "content": "Created At: x\nlong words: denied"}), "\n\ndenied", ""},
		"notes in between":       {agLine(3, 9, "SYSTEM_MESSAGE", nil) + agResult(3, 2, "DONE", "1st"), "\n\n1st", ""},
		"behind a message":       {agUser(3, 4, "on") + agSays(4, 5, "yes") + agResult(5, 2, "DONE", "late"), "\n\nlate", ""},
	} {
		path := c.putAgy(1, ask+w.after)
		for where, before := range map[string]int64{"in one page": 0, "after the page": int64(len(ask))} {
			pg := c.page(path, before, 50)
			if len(pg.Messages) < 4 {
				t.Fatalf("%s, %s: %d messages", name, where, len(pg.Messages))
			}
			if one, two := pg.Messages[2].Tool.Detail, pg.Messages[3].Tool.Detail; one != `{"command":"one"}`+w.one || two != `{"command":"two"}`+w.two {
				t.Errorf("%s, %s: %q and %q", name, where, one, two)
			}
		}
	}
}

// agRewinds are conversations with rewinds or steps that overlap, and what is
// left of each.
func agRewinds() map[string]struct{ log, want string } {
	turn := func(s, n int, text string) string { return agUser(s, n, text) + agSays(s+1, n+1, "re "+text) }
	abc := turn(1, 0, "a") + turn(3, 2, "b") + turn(5, 4, "c")
	note := func(s, n int) string { return agLine(s, n, "SYSTEM_MESSAGE", nil) }
	return map[string]struct{ log, want string }{
		"none":               {abc, "a | re a | b | re b | c | re c"},
		"the last":           {abc + turn(9, 4, "d"), "a | re a | b | re b | d | re d"},
		"two":                {abc + turn(9, 2, "d"), "a | re a | d | re d"},
		"all":                {abc + turn(9, 0, "d"), "d | re d"},
		"twice, deeper":      {abc + turn(9, 4, "d") + turn(11, 2, "e"), "a | re a | e | re e"},
		"twice, less deep":   {abc + turn(9, 2, "d") + turn(11, 4, "e") + turn(13, 4, "f"), "a | re a | d | re d | f | re f"},
		"a note comes first": {abc + note(9, 4) + agUser(9, 5, "d") + agSays(10, 6, "re d"), "a | re a | b | re b | d | re d"},
		"a reply over after the next message": {turn(1, 0, "a") + agUser(4, 4, "c") + agSays(3, 3, "late") + agSays(5, 5, "re c"),
			"a | re a | c | late | re c"},
		"a reply over after a note": {turn(1, 0, "a") + note(4, 4) + agSays(3, 3, "late"), "a | re a | late"},
		"in the same second":        {turn(1, 0, "a") + agUser(3, 3, "b") + agSays(3, 2, "late"), "a | re a | b | late"},
		"that, then a rewind to it": {turn(1, 0, "a") + agUser(4, 4, "c") + agSays(3, 3, "late") + agUser(9, 4, "d"), "a | re a | late | d"},
		"a broken line between":     {turn(1, 0, "a") + turn(3, 2, "b") + "{\n" + turn(9, 2, "c"), "a | re a | c | re c"},
		"results out of order": {agUser(1, 0, "a") + agSays(2, 1, "", "x", "y") + agResult(3, 3, "DONE", "") + agResult(3, 2, "DONE", "") + agSays(4, 4, "re a"),
			"a | Bash: x | Bash: y | re a"},
	}
}

// The steps a rewind took back are not on the page: the numbers go on from where
// the conversation went back to.
func TestAgy_ARewoundStepIsLeftOut(t *testing.T) {
	c := newCx(t)
	for name, w := range agRewinds() {
		path := c.putAgy(1, w.log)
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
			t.Errorf("%s, line by line: %q, want %q", name, got, w.want)
		}
	}
}

// What is not a message shows nothing; what is broken or not known is counted.
func TestAgy_WhatIsNotShown(t *testing.T) {
	c := newCx(t)
	pg := c.page(c.putAgy(1, agUser(1, 0, "[from eng1] hello")+agLine(2, 1, "SYSTEM_MESSAGE", map[string]any{"source": "SYSTEM", "content": "x"})+
		agLine(3, 2, "CHECKPOINT", map[string]any{"content": "x"})+agSays(4, 3, " ")+agSays(5, 4, "done\n\n▶ your call")+
		"not json\n"+agLine(6, 5, "A_NEW_TYPE", nil)+agUser(7, 6, "a </USER_REQUEST> b")+agUser(8, 7, " ")+
		agLine(9, 8, "USER_INPUT", map[string]any{"source": "USER_EXPLICIT", "content": "without marks"})+
		agLine(9, 9, "USER_INPUT", map[string]any{"source": "SYSTEM", "content": "from nobody"})+
		agLine(10, 10, "PLANNER_RESPONSE", map[string]any{"tool_calls": []any{map[string]any{"name": "a_new_tool", "args": map[string]any{"Path": "x.go"}}}})+
		`{"step_index":11,"half`), 0, 50)
	if got := texts(pg); got != "hello | done | a </USER_REQUEST> b | without marks | a_new_tool: x.go" || pg.Skipped != 3 {
		t.Errorf("%q with %d skipped, want 3", got, pg.Skipped)
	}
	if m := pg.Messages[0]; m.Kind != KindMessage || m.From != "eng1" {
		t.Errorf("another agent's message reads as %s from %q", m.Kind, m.From)
	}
	if f := pg.Messages[1].Footer; len(f) != 1 {
		t.Errorf("the reply's footer is %q", f)
	}
}

// The feed sends each message once, a tool's when it is asked for, and a
// message said again after a rewind as the new one it is. Nothing in agy's folder
// but a conversation is opened.
func TestAgy_TheFeedSendsEachMessageOnce(t *testing.T) {
	c := newCx(t)
	r := newTailTrial(t)
	at := func(s int) int { return int(time.Unix(1_800_000_000+int64(s), 0).Sub(cxT0) / time.Second) }
	r.list(0, "")
	path := c.putAgy(1, agUser(at(5), 0, "the first"))
	r.list(30, path)
	for _, ln := range []string{agSays(at(31), 1, "", "make"), agResult(at(32), 2, "DONE", "built"), agUser(at(33), 3, "again"), agUser(at(35), 3, "again")} {
		appendLine(t, path, strings.TrimSpace(ln))
		r.s.tailOnce()
	}
	r.want("the first", "Bash: make", "again", "again")
	// An event and the page name a message alike, and no other conversation's.
	pg := c.page(path, 0, 50)
	last := eventsOf(r.s, 0, "transcript")[3].Data.(TranscriptEvent).Message.ID
	if want := pg.Messages[len(pg.Messages)-1].ID; last != want || !strings.HasPrefix(want, agID(1)+"-") {
		t.Errorf("the feed names it %q, the page %q", last, want)
	}
	first, second := &agyLines{session: "s"}, &agyLines{session: "s"}
	first.line([]byte(agUser(33, 3, "again")))
	second.line([]byte(agUser(35, 3, "again")))
	if first.msgs[0].ID == second.msgs[0].ID {
		t.Error("a message said again has the id of the one taken back")
	}
	other := filepath.Join(agylog.Dir(), "history.jsonl")
	if err := os.WriteFile(other, []byte(agUser(1, 0, "secret")), 0o600); err != nil {
		t.Fatal(err)
	}
	if pg, err := ReadPage(other, 0, 50); err == nil {
		t.Errorf("another file of agy's folder gives %q", texts(pg))
	}
	if f, _, err := openTail(other); err == nil {
		f.Close()
		t.Error("the feed opened another file of agy's folder")
	}
}
