package appserve

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// rewind.go says which parts of a Claude Code conversation were taken back.
// Claude Code never removes a line, and writes nothing when a message is taken
// back (Escape at once, or its rewind menu). MEASURED on 2.1.357: only the next
// message tells. A last-prompt line with an empty end follows it, before it is
// answered. It hangs on the same parent as the first one taken back; after a
// rewind to the very start it hangs on the last old line instead, and counts as
// the first prompt again.
//
// In doubt nothing is taken back. Without the empty end two messages on one
// parent both stay: the first can have been sent and lost. So does all when a
// parent is not found or a branch goes on after all, and what is before a
// compaction when the count begins anew. Everything else that branches in a file,
// tool calls side by side above all, hides nothing.

// claudeHead is how far into a line its marks are looked for. In 13 versions
// they stood within the first 300 bytes.
const claudeHead = 400

var (
	markUser   = []byte(`"type":"user"`)
	markQueued = []byte(`"type":"queued_command"`)
	// markAnswer stands in the message, which in an answer comes before the
	// type. Other lines can carry it too, so the type decides.
	markAnswer    = []byte(`"role":"assistant"`)
	markCompacted = []byte(`"subtype":"compact_boundary"`)
	markResult    = []byte(`"type":"tool_result"`)
	markParent    = []byte(`"parentUuid":"`)
	markLast      = []byte(`"type":"last-prompt"`)
	// markEmptyEnd is a last-prompt line that says the conversation has no end
	// yet: the message before it began anew somewhere.
	markEmptyEnd = []byte(`"leafUuid":"00000000-0000-0000-0000-000000000000"`)
)

// claudeLine is what a rewind is read from. Only what stands at the top of the
// line counts: people quote such lines in their messages.
type claudeLine struct {
	Type    string `json:"type"`
	UUID    string `json:"uuid"`
	Parent  string `json:"parentUuid"`
	Subtype string `json:"subtype"`
	Turn    struct {
		Prompt int `json:"promptIndex"`
	} `json:"turnPosition"`
}

// claudeTyped is a message someone typed.
type claudeTyped struct {
	claudeLine
	at span
}

// claudeTaken is a message taken back: a later one hangs on its parent.
type claudeTaken struct {
	under map[string]bool // its uuid, and those of all that hangs under it
	parts []span
	back  bool // its branch went on after all: it is shown
}

// claudeScan is what is known of a conversation up to the byte read. It keeps
// the typed messages and what hangs under those taken back, no tree.
type claudeScan struct {
	read      int64
	typed     []claudeTyped
	last      map[string]int // of a parent: its last typed child, in typed
	taken     []*claudeTaken
	noted     *claudeTaken // taken back if an empty end follows the last typed message
	start     int64        // all before it was taken back by a rewind to the very start
	compacted bool
	unended   bool // nothing answered the last typed message yet
}

// eachLine calls do for each whole line of f between from and to, and returns
// the end of the last one. ln is good only during the call.
func eachLine(f io.ReaderAt, from, to int64, do func(ln []byte, at span)) int64 {
	buf := make([]byte, 0, min(1<<20, max(0, to-from)))
	at := from // of buf's first byte
	for {
		i := 0
		for {
			n := bytes.IndexByte(buf[i:], '\n')
			if n < 0 {
				break
			}
			do(buf[i:i+n], span{at + int64(i), at + int64(i+n) + 1})
			i += n + 1
		}
		rest := copy(buf, buf[i:])
		at += int64(i)
		buf = buf[:rest]
		want := min(to-at-int64(rest), int64(max(1<<20, rest)))
		if want <= 0 {
			return at
		}
		buf = slices.Grow(buf, int(want))[:rest+int(want)]
		n, err := f.ReadAt(buf[rest:], at+int64(rest))
		buf = buf[:rest+n]
		if n == 0 && err != nil {
			return at
		}
	}
}

// grow reads on to size.
func (c *claudeScan) grow(f io.ReaderAt, size int64) {
	c.read = eachLine(f, c.read, size, func(ln []byte, at span) {
		for _, t := range c.taken {
			t.follow(ln)
		}
		if c.noted != nil {
			c.noted.follow(ln)
		}
		head := ln[:min(len(ln), claudeHead)]
		switch {
		case c.unended && bytes.Contains(head, markAnswer) && readClaudeLine(ln).Type == "assistant":
			c.unended = false
		case bytes.Contains(head, markCompacted):
			c.compacted = c.compacted || readClaudeLine(ln).Subtype == "compact_boundary"
		case bytes.Contains(head, markLast) && bytes.Contains(ln, markEmptyEnd): // the prompt can stand before the end
			c.ended(readClaudeLine(ln))
		case bytes.Contains(head, markUser), bytes.Contains(head, markQueued):
			if m, ok := claudeTypedLine(ln); ok {
				c.message(f, claudeTyped{m, at})
			}
		}
	})
}

// message adds a typed message. The last one before it on the same parent was
// taken back if an empty end follows.
func (c *claudeScan) message(f io.ReaderAt, m claudeTyped) {
	if c.last == nil {
		c.last = map[string]int{}
	}
	c.noted = nil
	if i, ok := c.last[m.Parent]; ok {
		first := c.typed[i]
		if _, found := lineOf(f, first.at.from, m.Parent); found && first.at.from >= c.start {
			c.noted = newClaudeTaken(f, first, m.at.from)
		}
	}
	c.last[m.Parent] = len(c.typed)
	c.typed = append(c.typed, m)
	c.unended = true
}

// ended takes a last-prompt line without an end. After a typed message nothing
// has answered yet it says that the message began anew somewhere: at the parent
// of the one noted, or, when it counts as the first prompt and is not the first,
// at the very start. It then hangs on the last old line, so that cut is by place:
// what hangs there later gives nothing back.
func (c *claudeScan) ended(l claudeLine) {
	if l.Type != "last-prompt" || !c.unended {
		return
	}
	if c.noted != nil {
		c.taken, c.noted = append(c.taken, c.noted), nil
		return
	}
	if n := len(c.typed); n > 1 && !c.compacted && c.typed[n-1].Turn.Prompt == 1 {
		c.start = c.typed[n-1].at.from
	}
}

// cut is what was taken back, in order.
func (c *claudeScan) cut() []span {
	var all []span
	if c.start > 0 {
		all = append(all, span{0, c.start})
	}
	for _, t := range c.taken {
		if !t.back {
			all = append(all, t.parts...)
		}
	}
	return united(all)
}

// united is spans in order, those that touch made one.
func united(spans []span) []span {
	slices.SortFunc(spans, func(a, b span) int { return int(a.from - b.from) })
	var out []span
	for _, s := range spans {
		if n := len(out); n > 0 && s.from <= out[n-1].to {
			out[n-1].to = max(out[n-1].to, s.to)
		} else {
			out = append(out, s)
		}
	}
	return out
}

// newClaudeTaken is first with all that hangs under it, up to where the message
// that took its place begins. What else stands between and shows something stays.
func newClaudeTaken(f io.ReaderAt, first claudeTyped, next int64) *claudeTaken {
	t := &claudeTaken{under: map[string]bool{first.UUID: true}}
	from := first.at.from
	eachLine(f, first.at.to, next, func(ln []byte, at span) {
		if !t.hangs(ln) && claudeShows(ln) {
			if at.from > from {
				t.parts = append(t.parts, span{from, at.from})
			}
			from = at.to
		}
	})
	if next > from {
		t.parts = append(t.parts, span{from, next})
	}
	return t
}

// hangs reports a line under the message, and remembers it.
func (t *claudeTaken) hangs(ln []byte) bool {
	head := ln[:min(len(ln), claudeHead)]
	i := bytes.Index(head, markParent)
	if i < 0 {
		return false
	}
	parent, _, whole := bytes.Cut(head[i+len(markParent):], []byte(`"`))
	if !whole || !t.under[string(parent)] {
		return false
	}
	l := readClaudeLine(ln)
	if !t.under[l.Parent] {
		return false
	}
	if l.UUID != "" {
		t.under[l.UUID] = true
	}
	return true
}

// follow reads a line written after the message was taken back. One that hangs
// under it and shows something gives it back; housekeeping does not.
func (t *claudeTaken) follow(ln []byte) {
	if !t.back && t.hangs(ln) && claudeShows(ln) {
		t.back = true
	}
}

// claudeShows reports a line the page shows something for, or would: a message,
// a tool's result, or a line that cannot be read.
func claudeShows(ln []byte) bool {
	r := &renderer{}
	r.line(ln)
	return len(r.msgs) > 0 || r.skipped > 0 || bytes.Contains(ln, markResult)
}

func readClaudeLine(ln []byte) (l claudeLine) {
	json.Unmarshal(ln, &l)
	return l
}

// claudeTypedLine is the message on a line, when it is one the page shows as
// typed.
func claudeTypedLine(ln []byte) (claudeLine, bool) {
	if bytes.Contains(ln, markResult) {
		return claudeLine{}, false
	}
	r := &renderer{}
	r.line(ln)
	if !slices.ContainsFunc(r.msgs, isTyped) {
		return claudeLine{}, false
	}
	l := readClaudeLine(ln)
	return l, l.UUID != ""
}

func isTyped(m Message) bool { return m.Kind == KindNelson || m.Kind == KindMessage }

// lineOf finds the line of f with this uuid that ends at or before end, looking
// back from there: a message's parent is most often the line before it.
func lineOf(f io.ReaderAt, end int64, uuid string) (at span, found bool) {
	want := []byte(`"uuid":"` + uuid + `"`)
	for step := int64(64 << 10); end > 0; {
		from := max(0, end-step)
		buf := make([]byte, end-from)
		if n, err := f.ReadAt(buf, from); n < len(buf) && err != nil {
			return span{}, false
		}
		first := 0 // of a whole line in buf
		if from > 0 {
			i := bytes.IndexByte(buf, '\n')
			if i < 0 || i == len(buf)-1 {
				step *= 4 // a line longer than that
				continue
			}
			first = i + 1
		}
		for to := len(buf); to > first; {
			i := bytes.LastIndex(buf[first:to], want)
			if i < 0 {
				break
			}
			i += first
			a := bytes.LastIndexByte(buf[:i], '\n') + 1
			b := len(buf)
			if n := bytes.IndexByte(buf[i:], '\n'); n >= 0 {
				b = i + n + 1
			}
			if readClaudeLine(buf[a:b]).UUID == uuid {
				return span{from + int64(a), from + int64(b)}, true
			}
			to = i
		}
		end = from + int64(first)
		step = max(step, min(step*4, 4<<20))
	}
	return span{}, false
}

// claudeNewlyTaken are the ids of the messages that the lines of f between from
// and to took back, by the page's own reader. It reads f from its start, so it is
// asked only when those lines hold an empty end.
func claudeNewlyTaken(f io.ReaderAt, from, to int64) []string {
	c := &claudeScan{}
	c.grow(f, from)
	before := c.cut()
	c.grow(f, to)
	return takenSince(f, before, c.cut(), &renderer{})
}

// takenSince are the ids of the messages, by r, in the lines of f that after
// leaves out and before did not.
func takenSince(f io.ReaderAt, before, after []span, r lineReader) []string {
	for _, s := range after {
		eachLine(f, s.from, s.to, func(ln []byte, at span) {
			if !slices.ContainsFunc(before, func(b span) bool { return b.from <= at.from && at.to <= b.to }) {
				r.line(ln)
			}
		})
	}
	var ids []string
	for _, m := range r.messages() {
		ids = append(ids, m.ID)
	}
	return ids
}

// cutter is what was taken back in the first size bytes of the conversation at
// path, open as f.
type cutter func(path string, f io.ReaderAt, size int64) []span

func claudeCut(_ string, f io.ReaderAt, size int64) []span {
	c := &claudeScan{}
	c.grow(f, size)
	return c.cut()
}

// scansKeep is how long what is known of a conversation is kept after it was
// last asked for.
const scansKeep = 10 * time.Minute

// claudeScans keeps the conversations someone reads, so that a page reads on
// from where the one before it stopped. Safe from any goroutine.
type claudeScans struct {
	now  func() time.Time
	mu   sync.Mutex
	kept map[string]*keptScan
}

type keptScan struct {
	claudeScan
	asked time.Time
}

func (k *claudeScans) cut(path string, f io.ReaderAt, size int64) []span {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.now()
	for p, s := range k.kept {
		if now.Sub(s.asked) >= scansKeep {
			delete(k.kept, p)
		}
	}
	s := k.kept[path]
	if s == nil || s.read > size {
		s = &keptScan{}
		if k.kept == nil {
			k.kept = map[string]*keptScan{}
		}
		k.kept[path] = s
	}
	s.asked = now
	s.grow(f, size)
	return s.cut()
}

// takenBackMax bounds the ids of one event.
const takenBackMax = 500

// TakenBackEvent is the data of a taken_back event: messages of a pane that are
// no longer in its conversation, by the ids the page and the feed gave them.
type TakenBackEvent struct {
	Rig  string   `json:"rig"`
	Pane string   `json:"pane"`
	IDs  []string `json:"ids"`
}

func (s *Server) publishTakenBack(rig, pane string, ids []string) {
	for part := range slices.Chunk(ids, takenBackMax) {
		s.feed.Publish("taken_back", TakenBackEvent{Rig: rig, Pane: pane, IDs: part})
	}
}

// openClaude opens the Claude Code conversation at path, without what cuts says
// was taken back; nil leaves all in.
func openClaude(path string, cuts cutter) (*source, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	src := &source{ReaderAt: f, size: st.Size(), session: strings.TrimSuffix(st.Name(), ".jsonl"),
		lines: func() lineReader { return &renderer{} }, close: func() { f.Close() }}
	if cuts != nil {
		src.without(cuts(path, f, st.Size()))
	}
	return src, nil
}
