package appserve

import (
	"errors"
	"fmt"
	"strings"
)

// errNoTranscript is a pane with no conversation file.
var errNoTranscript = errors.New("no transcript")

// pageScreenLines is how much of a pane's screen its page shows.
const pageScreenLines = 60

// The two entries of a screen page keep these ids at every read, so a page
// read again replaces them in the app and never adds a copy.
const (
	screenSaidID = "initech-screen-said"
	screenTextID = "initech-screen-text"
)

// screenPage is the page of a pane whose conversation initech cannot read: one
// line that says so and when, on this Mac's clock, then the pane's screen. It
// is a picture, so it is never sent on the feed. A screen that is blank or
// cannot be read leaves the line alone, without the program's own error.
func (s *Server) screenPage(r Rig, pane string) Page {
	now := s.cfg.Now()
	pg := Page{Messages: []Message{{ID: screenSaidID, At: now, Kind: KindSystem}}, StartReached: true}
	lines, _ := s.cfg.Backend.Screen(r, pane, pageScreenLines) // none with an error
	text := strings.Join(lines, "\n")
	if strings.TrimSpace(text) == "" {
		pg.Messages[0].Text = "initech cannot read this agent's conversation, and has no screen of it to show."
		return pg
	}
	pg.Messages[0].Text = fmt.Sprintf("initech cannot read this agent's conversation. This is its screen at %s; open the pane again for a newer one.", now.Local().Format("15:04"))
	pg.Messages = append(pg.Messages, Message{ID: screenTextID, At: now, Kind: KindScreen, Text: text})
	return pg
}
