package appserve

import (
	"bytes"
	"context"
	"io"
	"os"
	"slices"
	"time"

	"github.com/nmelo/initech/internal/agylog"
	"github.com/nmelo/initech/internal/codexlog"
	"github.com/nmelo/initech/internal/groklog"
)

// TailEvery is how often the service looks for new transcript lines: a stat
// per pane, no bd or git, so a new entry reaches the feed within a second.
const TailEvery = 500 * time.Millisecond

// tailReadMax bounds what one look reads of one transcript; a jump larger
// than this is skipped, and the app reloads the page when it opens the pane.
const tailReadMax = 32 << 20

// TranscriptEvent is the data of a transcript event: one new message in a
// pane's conversation.
type TranscriptEvent struct {
	Rig     string  `json:"rig"`
	Pane    string  `json:"pane"`
	Message Message `json:"message"`
}

// tailPos is how far the tail has read a pane's transcript, and the time of the
// newest message seen in the pane, whichever file held it.
type tailPos struct {
	file   string
	offset int64
	newest time.Time
	// moved: file is not the pane's first and no read of it has worked yet, so
	// what a read gives can be history.
	moved bool
	// step is one above the highest step read of an agy conversation, 0 when
	// none was.
	step int64
}

// RunTail looks for new transcript lines every TailEvery until ctx ends.
func (s *Server) RunTail(ctx context.Context) {
	for {
		s.tailOnce()
		select {
		case <-ctx.Done():
			return
		case <-s.cfg.After(TailEvery):
		}
	}
}

// tailOnce reads what each polled pane's transcript gained: a transcript
// event per new message. A pane seen for the first time starts at the end of
// its file. A pane that moved to another file gets of it only what is newer than
// the newest message seen in the pane: all of a new conversation, and none of
// the history of a resumed one. When a pane list says so does not matter: it
// can name the old file for a while after the new conversation began.
func (s *Server) tailOnce() {
	s.mu.Lock()
	rigs := append([]Rig(nil), s.rigs...)
	polled := s.panes
	s.mu.Unlock()

	for _, rg := range rigs {
		for _, ps := range polled[rg.Root] {
			key := rg.Root + "\x00" + ps.Name
			pos, known := s.tails[key]
			if ps.SessionFile == "" {
				if !known {
					s.tails[key] = tailPos{newest: s.cfg.Now()}
				}
				continue
			}
			st, err := os.Stat(ps.SessionFile)
			if err != nil {
				continue
			}
			if !known {
				s.tails[key] = tailPos{file: ps.SessionFile, offset: st.Size(), newest: s.newestIn(ps.SessionFile)}
				continue
			}
			if pos.file != ps.SessionFile {
				pos = tailPos{file: ps.SessionFile, newest: pos.newest, moved: true}
			}
			moved := pos.moved
			msgs, taken := s.readNew(&pos, st.Size())
			pos.moved = moved && pos.offset == 0
			// What was sent and taken back between two looks is never told.
			msgs, taken = apart(msgs, taken)
			if since := pos.newest; moved {
				msgs = slices.DeleteFunc(msgs, func(m Message) bool { return !m.At.After(since) })
			}
			for i, m := range msgs {
				if m.At.IsZero() { // its line does not say when, and is just written
					m.At = s.cfg.Now()
					msgs[i] = m
				}
				if m.At.After(pos.newest) {
					pos.newest = m.At
				}
			}
			s.tails[key] = pos
			s.publishTakenBack(rg.Name, ps.Name, taken)
			for _, m := range msgs {
				s.feed.Publish("transcript", TranscriptEvent{Rig: rg.Name, Pane: ps.Name, Message: m})
			}
		}
	}
}

// newestIn is the time of the newest message in the conversation at path, now
// when it has none.
func (s *Server) newestIn(path string) time.Time {
	at := time.Time{}
	if pg, err := readPage(path, 0, 1, nil); err == nil {
		for _, m := range pg.Messages {
			if m.At.After(at) {
				at = m.At
			}
		}
	}
	if at.IsZero() {
		return s.cfg.Now()
	}
	return at
}

// apart is msgs without those taken back, and taken without those in msgs.
func apart(msgs []Message, taken []string) ([]Message, []string) {
	if len(taken) == 0 {
		return msgs, nil
	}
	now := map[string]bool{}
	for _, m := range msgs {
		now[m.ID] = true
	}
	msgs = slices.DeleteFunc(msgs, func(m Message) bool { return slices.Contains(taken, m.ID) })
	return msgs, slices.DeleteFunc(taken, func(id string) bool { return now[id] })
}

// readNew renders the whole lines between pos and size, moving pos past them;
// a last line with no newline yet waits for the next look. taken are the ids of
// what these lines took back.
func (s *Server) readNew(pos *tailPos, size int64) (msgs []Message, taken []string) {
	if size < pos.offset { // truncated or replaced: nothing to read back
		pos.offset = size
		return nil, nil
	}
	if size == pos.offset {
		return nil, nil
	}
	if size-pos.offset > tailReadMax {
		pos.offset = size
		return nil, nil
	}
	f, r, err := openTail(pos.file)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	buf := make([]byte, size-pos.offset)
	if _, err := f.ReadAt(buf, pos.offset); err != nil && err != io.EOF {
		return nil, nil
	}
	end := bytes.LastIndexByte(buf, '\n')
	if end < 0 {
		return nil, nil
	}
	from := pos.offset
	pos.offset += int64(end) + 1
	if r, agy := r.(*agyLines); agy {
		if pos.step == 0 { // the pane's first new lines
			old := &agyLines{}
			eachLine(f, 0, from, func(ln []byte, _ span) { old.line(ln) })
			pos.step = old.next
		}
		r.next = pos.step
	}
	for _, ln := range bytes.Split(buf[:end], []byte{'\n'}) {
		if ln = bytes.TrimSpace(ln); len(ln) > 0 {
			r.line(ln)
		}
	}
	msgs = r.messages()
	switch r := r.(type) {
	case *renderer:
		if bytes.Contains(buf[:end], markEmptyEnd) {
			taken = claudeNewlyTaken(f, from, pos.offset)
		}
	case *grokLines:
		if bytes.Contains(buf[:end], markRewind) {
			taken = takenSince(f, grokCut(f, from), grokCut(f, pos.offset), &grokLines{feed: true})
		}
	case *agyLines:
		if pos.step = r.next; r.back {
			taken = takenSince(f, agyCut(f, from), agyCut(f, pos.offset), &agyLines{session: r.session})
		}
	}
	return msgs, taken
}

// openTail opens the one file at path, without what a forked conversation has
// in another, and gives what reads its lines.
func openTail(path string) (*os.File, lineReader, error) {
	if codexlog.Named(path) {
		f, err := codexlog.Open(path)
		return f, &codexLines{}, err
	}
	if groklog.Within(path) {
		f, err := groklog.Open(path)
		return f, &grokLines{feed: true}, err
	}
	if agylog.Within(path) {
		f, err := agylog.Open(path)
		return f, &agyLines{session: agylog.ID(path)}, err
	}
	f, err := os.Open(path)
	return f, &renderer{}, err
}
