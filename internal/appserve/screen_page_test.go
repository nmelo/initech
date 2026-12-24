package appserve

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// ini-k5he: a seat whose conversation initech cannot read is shown by its
// screen, and says that this is what it is. An empty page is only for a seat
// known to have said nothing.

// screenBackend is a fakeBackend whose screen can fail.
type screenBackend struct {
	fakeBackend
	screenErr error
}

func (b *screenBackend) Screen(r Rig, pane string, lines int) ([]string, error) {
	got, err := b.fakeBackend.Screen(r, pane, lines)
	if b.screenErr != nil {
		return nil, b.screenErr
	}
	return got, err
}

func screenPage(t *testing.T, b *screenBackend, now time.Time, pane, query string) Page {
	t.Helper()
	s := New(Config{Backend: b, Digest: shaToken(), HasToken: true, Now: func() time.Time { return now }})
	code, body := get(t, s.Handler(), "/v1/conversation/alpha/"+pane+query, "Bearer "+testToken)
	var pg Page
	if code != 200 || json.Unmarshal([]byte(body), &pg) != nil {
		t.Fatalf("%s: %d %s", pane, code, body)
	}
	return pg
}

func enginePanes(screen string, ps ...PaneState) *screenBackend {
	b := &screenBackend{}
	b.rigs = []Rig{{Name: "alpha", Root: "/r/alpha"}}
	b.panes, b.screen = map[string][]PaneState{"/r/alpha": ps}, screen
	return b
}

// at1405 is 14:05 on this Mac's clock, whatever its zone.
var at1405 = time.Date(2026, 12, 1, 14, 5, 30, 0, time.Local)

const screenWords = "initech cannot read this agent's conversation. This is its screen at 14:05; open the pane again for a newer one."

func TestConversation_AnUnreadableSeatShowsItsScreenAndSaysSo(t *testing.T) {
	for engine, file := range map[string]string{"no file": "", "a file that is gone": "/nowhere/rollout.jsonl"} {
		b := enginePanes("  a line\n\n  └ indented\n\n\n", PaneState{Name: "eng1", State: "idle", OtherEngine: true, SessionFile: file})
		pg := screenPage(t, b, at1405, "eng1", "")
		if len(pg.Messages) != 2 || !pg.StartReached || pg.Before != 0 || pg.Skipped != 0 {
			t.Fatalf("%s: %+v, want two entries, at the start", engine, pg)
		}
		said, screen := pg.Messages[0], pg.Messages[1]
		if said.Kind != "system" || said.Text != screenWords || !said.At.Equal(at1405) {
			t.Errorf("%s: %+v, want kind system saying %q", engine, said, screenWords)
		}
		if screen.Kind != "screen" || screen.Text != "  a line\n\n  └ indented" || !screen.At.Equal(at1405) {
			t.Errorf("%s: %+v, want kind screen with the screen's text, spaces kept", engine, screen)
		}

		// Opened again: the newer screen under the same ids, so the app
		// replaces both and never adds a copy.
		b.screen = "a newer line"
		again := screenPage(t, b, at1405.Add(3*time.Minute), "eng1", "")
		if len(again.Messages) != 2 || again.Messages[0].ID != said.ID || again.Messages[1].ID != screen.ID || said.ID == "" || said.ID == screen.ID {
			t.Errorf("%s: ids %+v then %+v, want the same two", engine, pg.Messages, again.Messages)
		}
		if again.Messages[1].Text != "a newer line" || !strings.Contains(again.Messages[0].Text, "at 14:08;") {
			t.Errorf("%s: opened again: %+v, want the newer screen and its time", engine, again.Messages)
		}
	}
}

// A screen that cannot be read, or is blank, still says what is known, in
// plain words: never an empty page, never the program's error.
func TestConversation_AnUnreadableSeatWithNoScreenStillSaysSo(t *testing.T) {
	for name, b := range map[string]*screenBackend{
		"blank":  enginePanes("\n  \n", PaneState{Name: "eng1", OtherEngine: true}),
		"failed": enginePanes("x", PaneState{Name: "eng1", OtherEngine: true}),
	} {
		if name == "failed" {
			b.screenErr = errors.New("dial unix /x.sock: connection refused")
		}
		pg := screenPage(t, b, at1405, "eng1", "")
		if len(pg.Messages) != 1 || pg.Messages[0].Kind != "system" || !strings.HasPrefix(pg.Messages[0].Text, "initech cannot read this agent's conversation") ||
			strings.Contains(pg.Messages[0].Text, "unix") || strings.Contains(pg.Messages[0].Text, "This is its screen") {
			t.Errorf("%s: %+v, want one system entry in plain words", name, pg.Messages)
		}
	}
}

// Claude seats, and seats of a TUI too old to name the engine, show what they
// showed: with no transcript, the empty page, and no screen is read.
func TestConversation_AClaudeSeatWithNoTranscriptStaysEmpty(t *testing.T) {
	for name, file := range map[string]string{"no transcript": "", "a transcript that is gone": "/nowhere/s1.jsonl"} {
		b := enginePanes("a line", PaneState{Name: "eng1", SessionFile: file})
		pg := screenPage(t, b, at1405, "eng1", "")
		if len(pg.Messages) != 0 || !pg.StartReached || b.screenCalls != 0 {
			t.Errorf("%s: %+v after %d screen reads, want the empty page and none", name, pg, b.screenCalls)
		}
	}
}

// The conversation asked for is named to the TUI, which looks for a stopped
// seat's only then; a poll names none.
func TestConversation_TellsTheTUIWhoseIsWanted(t *testing.T) {
	b := enginePanes("s", PaneState{Name: "eng1", OtherEngine: true}, PaneState{Name: "eng2", OtherEngine: true})
	screenPage(t, b, at1405, "eng2", "")
	if strings.Join(b.wanted, " ") != "eng2" {
		t.Errorf("asked for %q, want eng2 alone", b.wanted)
	}
}

// The screen is a page's, never the feed's: however it changes, no transcript
// event is sent for it.
func TestTail_NeverSendsAScreen(t *testing.T) {
	s, b := tailServer(t, []PaneState{{Name: "eng1", State: "idle", OtherEngine: true}})
	for _, screen := range []string{"one", "two", "three"} {
		b.screen = screen
		s.Poll()
		s.tailOnce()
	}
	if got := eventsOf(s, 0, "transcript"); len(got) != 0 {
		t.Errorf("transcript events for a seat with no conversation: %+v", got)
	}
	if b.screenCalls != 0 {
		t.Errorf("the tail read the screen %d times", b.screenCalls)
	}
}
