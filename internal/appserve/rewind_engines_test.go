package appserve

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// ini-eat4: a turn taken back in Grok or Antigravity leaves an open pane too,
// and where a page starts is a place in the file for every engine.

// rewoundLogs are the conversations with rewinds of the engines that say so in
// the file, each with how one is written down.
func rewoundLogs(c cx) map[string]struct {
	put  func(text string) string
	logs map[string]struct{ log, want string }
} {
	return map[string]struct {
		put  func(text string) string
		logs map[string]struct{ log, want string }
	}{
		"grok": {func(text string) string { return c.putGrok(1, "", text) }, gkRewinds()},
		"agy":  {func(text string) string { return c.putAgy(1, text) }, agRewinds()},
	}
}

// afterEvents is what a phone that held these ids holds after the events of s.
func afterEvents(t *testing.T, s *Server, held []string, name string) []string {
	t.Helper()
	sent, gone := map[string]bool{}, map[string]bool{}
	events, _, _ := s.Feed().Since(0)
	for _, e := range events {
		switch d := e.Data.(type) {
		case TranscriptEvent:
			id := d.Message.ID
			if sent[id] || slices.Contains(held, id) {
				t.Errorf("%s: %s is sent twice", name, id)
			}
			sent[id], held = true, append(held, id)
		case TakenBackEvent:
			for _, id := range d.IDs {
				i := slices.Index(held, id)
				if i < 0 || gone[id] {
					t.Errorf("%s: %s is taken back and was not held", name, id)
					continue
				}
				gone[id], held = true, slices.Delete(held, i, i+1)
			}
		}
	}
	return held
}

// Every message the feed sent is on the page under the same id, or was taken
// back, in a real conversation of each engine.
func TestRewind_TheFeedAndThePageNameAMessageAlike(t *testing.T) {
	c := newCx(t)
	for file, put := range map[string]func(text string) string{
		"claude/taken_back": func(text string) string { return writeTranscript(t, []string{strings.TrimSuffix(text, "\n")}) },
		"claude/rewound":    func(text string) string { return writeTranscript(t, []string{strings.TrimSuffix(text, "\n")}) },
		"codex/seat":        func(text string) string { return c.put(1, text) },
		"grok/seat":         func(text string) string { return c.putGrok(1, "", text) },
		"agy/seat":          func(text string) string { return c.putAgy(1, text) },
	} {
		raw, err := os.ReadFile("testdata/" + file + ".jsonl")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.SplitAfter(strings.TrimSpace(string(raw)), "\n")
		path := put(lines[0])
		r := newTailTrial(t)
		r.list(0, path)
		held := idsOf(allPages(t, path, 0, 50))
		for _, ln := range lines[1:] {
			appendLine(t, path, strings.TrimSuffix(ln, "\n"))
			r.s.tailOnce()
		}
		held = afterEvents(t, r.s, held, file)
		want := idsOf(allPages(t, path, 0, 50))
		if len(want) == 0 || !slices.Equal(held, want) {
			t.Errorf("%s: the phone holds %q, the page %q", file, held, want)
		}
	}
}

// Who asks only when something was said last reads no spans here either.
func TestRewind_TheTimeOfTheNewestReadsNoSpansOfTheOtherEngines(t *testing.T) {
	for engine, e := range rewoundLogs(newCx(t)) {
		pg, err := readPage(e.put(e.logs["two, then more"].log+e.logs["two"].log), 0, 50, nil)
		if err != nil || !strings.Contains(texts(pg), "c | re c") {
			t.Errorf("%s: %q, %v", engine, texts(pg), err)
		}
	}
}

// A phone that had the pane open from any line on, and does what the events
// say, holds what the page holds, whether the rest comes a line in a look or all
// in one. Each message is sent once, and taken back once.
func TestRewind_AnOpenPaneFollowsTheOtherEngines(t *testing.T) {
	c := newCx(t)
	for engine, e := range rewoundLogs(c) {
		for name, w := range e.logs {
			lines := strings.SplitAfter(strings.TrimSuffix(w.log, "\n"), "\n")
			for start := 1; start < len(lines); start++ {
				for _, atOnce := range []bool{false, true} {
					path := e.put(strings.TrimSuffix(strings.Join(lines[:start], ""), "\n") + "\n")
					r := newTailTrial(t)
					r.list(0, path)
					held := idsOf(allPages(t, path, 0, 50))
					rest := lines[start:]
					if atOnce {
						rest = []string{strings.Join(rest, "")}
					}
					for _, ln := range rest {
						appendLine(t, path, strings.TrimSuffix(ln, "\n"))
						r.s.tailOnce()
					}
					held = afterEvents(t, r.s, held, engine+", "+name)
					want := idsOf(allPages(t, path, 0, 50))
					slices.Sort(held)
					if slices.Sort(want); !slices.Equal(held, want) {
						t.Errorf("%s, %s, from line %d, at once %v: the phone holds %q, the page %q", engine, name, start, atOnce, held, want)
					}
				}
			}
		}
	}
}

// Where a page starts is a place in the file, so a rewind after it was read
// neither skips nor repeats what is older.
func TestRewind_ACursorFromBeforeInTheOtherEngines(t *testing.T) {
	c := newCx(t)
	for engine, e := range rewoundLogs(c) {
		for name, w := range e.logs {
			lines := strings.SplitAfter(strings.TrimSuffix(w.log, "\n"), "\n")
			for start := 1; start < len(lines); start++ {
				for limit := 1; limit <= 3; limit++ {
					path := e.put(strings.TrimSuffix(strings.Join(lines[:start], ""), "\n") + "\n")
					first, err := ReadPage(path, 0, limit)
					if err != nil {
						t.Fatal(err)
					}
					if first.StartReached {
						continue
					}
					older := idsOf(allPages(t, path, first.Before, 2))
					appendLine(t, path, strings.TrimSuffix(strings.Join(lines[start:], ""), "\n"))
					left := idsOf(allPages(t, path, 0, 50))
					want := slices.DeleteFunc(older, func(id string) bool { return !slices.Contains(left, id) })
					if got := idsOf(allPages(t, path, first.Before, 2)); !slices.Equal(got, want) {
						t.Errorf("%s, %s, from line %d, %d a page: older are %q, want %q", engine, name, start, limit, got, want)
					}
				}
			}
		}
	}
}
