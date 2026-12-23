package appserve

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"time"
)

// pane_text.go puts a pane's list strip and unsent text on the feed within
// seconds of a change (ini-py2b). They change without the pane's state
// changing, so the pane poll does not see them. Neither is ever logged.

// PaneTextEvery is how often a rig is asked whose texts changed, while a phone
// listens, and so the least time between two pane_text events of one pane.
const PaneTextEvery = 2 * time.Second

// ErrNoPaneText is a TUI too old to answer PaneTexts.
var ErrNoPaneText = errors.New("this initech does not say whose texts changed")

// PaneText is a pane's list strip and the text left unsent in its box, as GET
// /v1/status gives them: each whole, and null when it was not read.
type PaneText struct {
	Name  string    `json:"name"`
	Strip *[]string `json:"strip"`
	Draft *string   `json:"draft"`
}

// PaneTextEvent is the data of a pane_text event.
type PaneTextEvent struct {
	Rig   string    `json:"rig"`
	Pane  string    `json:"pane"`
	Strip *[]string `json:"strip"`
	Draft *string   `json:"draft"`
}

// paneTextState is what the feed last said of each rig's panes. It is kept
// while no phone listens, so one that comes back hears of what changed since.
type paneTextState struct {
	mu   sync.Mutex
	rigs map[string]*rigTexts // by rig root
}

type rigTexts struct {
	asking bool
	mark   string
	old    bool // its TUI does not know the question: the pane poll compares
	said   map[string]PaneText
}

func (st *paneTextState) rig(root string) *rigTexts {
	if st.rigs == nil {
		st.rigs = map[string]*rigTexts{}
	}
	if st.rigs[root] == nil {
		st.rigs[root] = &rigTexts{}
	}
	return st.rigs[root]
}

// RunPaneText asks every running rig whose texts changed, every PaneTextEvery
// while at least one phone is on the feed and at once when one joins, until
// ctx ends.
func (s *Server) RunPaneText(ctx context.Context) {
	var last time.Time
	for {
		if now := s.cfg.Now(); s.feed.Listeners() > 0 && now.Sub(last) >= PaneTextEvery {
			last = now
			s.askPaneTexts()
		}
		select {
		case <-ctx.Done():
			return
		case <-s.feed.joined:
		case <-s.cfg.After(PaneTextEvery):
		}
	}
}

// askPaneTexts asks each running rig once, side by side: one that does not
// answer holds up none of the others, and is not asked again meanwhile.
func (s *Server) askPaneTexts() *sync.WaitGroup {
	s.mu.Lock()
	rigs := append([]Rig(nil), s.rigs...)
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, rg := range rigs {
		st := &s.texts
		st.mu.Lock()
		r := st.rig(rg.Root)
		busy, mark := r.asking, r.mark
		r.asking = true
		st.mu.Unlock()
		if busy {
			continue
		}
		wg.Go(func() {
			next, panes, err := s.cfg.Backend.PaneTexts(rg, mark)
			st.mu.Lock()
			defer st.mu.Unlock()
			r.asking = false
			r.old = errors.Is(err, ErrNoPaneText)
			if err == nil {
				r.mark = next
				s.sayTexts(rg, r, panes)
			}
		})
	}
	return &wg
}

// comparePolledTexts does for a rig whose TUI is too old for the question what
// the question does, from the pane list the poll has read anyway.
func (s *Server) comparePolledTexts(rg Rig, panes []PaneState) {
	s.texts.mu.Lock()
	defer s.texts.mu.Unlock()
	r := s.texts.rig(rg.Root)
	if !r.old {
		return
	}
	texts := make([]PaneText, len(panes))
	for i, ps := range panes {
		texts[i] = PaneText{Name: ps.Name, Strip: ps.Strip, Draft: ps.Draft}
	}
	s.sayTexts(rg, r, texts)
}

// sayTexts publishes each pane whose texts differ from what was last said. The
// first texts of a rig are what later ones are compared with, and say nothing.
// s.texts.mu is held.
func (s *Server) sayTexts(rg Rig, r *rigTexts, panes []PaneText) {
	first := r.said == nil
	if first {
		r.said = map[string]PaneText{}
	}
	for _, p := range panes {
		if was, known := r.said[p.Name]; known && reflect.DeepEqual(was, p) {
			continue
		}
		r.said[p.Name] = p
		if !first {
			s.feed.Publish("pane_text", PaneTextEvent{Rig: rg.Name, Pane: p.Name, Strip: p.Strip, Draft: p.Draft})
		}
	}
}
