package tui

// pane_text.go answers one question for the app service: whose list strip or
// unsent text changed since the last answer (ini-py2b)? The service asks every
// two seconds while a phone listens, so an answer must cost next to nothing on
// a quiet rig: a pane's box is read again only when the pane drew something.

import (
	"crypto/rand"
	"encoding/hex"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// PaneTextAction is the question's IPC action. A TUI that does not know it
// answers "unknown action".
const PaneTextAction = "pane_text"

// PaneText is a pane's list strip and the text left unsent in its box, each as
// the pane list with detail gives it, null when it was not read.
type PaneText struct {
	Name  string    `json:"name"`
	Strip *[]string `json:"strip"`
	Draft *string   `json:"draft"`
}

// PaneTextAnswer is the panes whose texts changed since the mark that was
// sent, and the mark to send next. A mark this TUI did not give, one of the
// TUI before a restart or none, gets every pane.
type PaneTextAnswer struct {
	Mark  string     `json:"mark"`
	Panes []PaneText `json:"panes"`
}

// paneTexts keeps what the last question found of each pane.
type paneTexts struct {
	mu    sync.Mutex
	id    string // this TUI's own, the first half of its marks
	seq   uint64 // counts changes, the second half
	known map[string]paneTextKnown
}

type paneTextKnown struct {
	PaneText
	drawn paneDrawn
	seq   uint64 // when it last changed
}

// paneDrawn is all that a pane's unsent text is read from: while it stays the
// same, so does the text.
type paneDrawn struct {
	pane                      *Pane
	writes                    uint64
	alive, suspended, latched bool
	cols, rows                int
	version                   string // Claude Code's: its box is read only by the versions measured
}

// paneSeen is a pane as the main loop has it when the question comes.
type paneSeen struct {
	name  string
	view  PaneView
	strip *[]string
}

// paneTextsSince answers the question, on the IPC goroutine. It waits for no
// pane longer than a moment. ok is false when the TUI is shutting down.
func (t *TUI) paneTextsSince(mark string) (answer PaneTextAnswer, ok bool) {
	var seen []paneSeen
	if !t.runOnMain(func() {
		for _, pv := range t.panes {
			// Of two panes by one name, on two machines, the first is meant.
			if !slices.ContainsFunc(seen, func(s paneSeen) bool { return s.name == pv.Name() }) {
				seen = append(seen, paneSeen{pv.Name(), pv, stripOfPane(pv)})
			}
		}
	}) {
		return PaneTextAnswer{}, false
	}
	return t.paneTexts.since(mark, seen), true
}

func (c *paneTexts) since(mark string, seen []paneSeen) PaneTextAnswer {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known == nil {
		var id [8]byte
		rand.Read(id[:])
		c.id, c.known = hex.EncodeToString(id[:]), map[string]paneTextKnown{}
	}
	from, all := uint64(0), true
	if id, n, ok := strings.Cut(mark, ":"); ok && id == c.id {
		if seq, err := strconv.ParseUint(n, 10, 64); err == nil {
			from, all = seq, false
		}
	}
	panes := []PaneText{}
	for _, s := range seen {
		was, have := c.known[s.name]
		now := was
		now.Name, now.Strip = s.name, s.strip
		if p, ok := s.view.(*Pane); ok && p != nil {
			if d := drawnNow(p); d != was.drawn {
				// A pane that cannot be read now keeps the text last read of it,
				// and is tried again at the next question.
				if draft, ok := unsentText(p, d); ok {
					now.drawn, now.Draft = d, draft
				}
			}
		} else {
			now.drawn, now.Draft = paneDrawn{}, nil
		}
		if !have || !reflect.DeepEqual(now.PaneText, was.PaneText) {
			c.seq++
			now.seq = c.seq
		}
		c.known[s.name] = now
		if all || now.seq > from {
			panes = append(panes, now.PaneText)
		}
	}
	return PaneTextAnswer{Mark: c.id + ":" + strconv.FormatUint(c.seq, 10), Panes: panes}
}

// drawnNow is read before the screen is, so what is drawn while the screen is
// read counts as drawn after it, and is read next time.
func drawnNow(p *Pane) paneDrawn {
	d := paneDrawn{pane: p, writes: p.writes.Load(), alive: p.IsAlive(), suspended: p.IsSuspended(), latched: p.dialogLatched(), version: p.ClaudeCodeVersion()}
	d.cols, d.rows = p.emuSize()
	return d
}

// unsentText is the text in p's box, as the pane list with detail gives it. ok
// is false when the screen could not be read: an agent that stopped reading its
// input can hold it for minutes, and the other panes must not wait for it.
func unsentText(p *Pane, d paneDrawn) (draft *string, ok bool) {
	if !d.alive || p.Emulator() == nil {
		return nil, true
	}
	rows, ok := tryScreenRows(p)
	if !ok {
		return nil, false
	}
	_, draft = paneBannerAndDraft(p, rows, d.cols, d.latched)
	return draft, true
}
