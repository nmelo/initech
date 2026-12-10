package tui

import (
	"fmt"
	"strings"
	"testing"
)

// ini-rwci, qa2's F1: agy hard-splits a word longer than its box (a long
// path) over rows. Scrolled, the visible rows still end the message, a word
// split across two of them, or split across the top visible row, whose first
// part is hidden above it.

const rwciPathBody = "please review the change and run the tests in that folder before you push, then tell me what you found. " +
	"The file is /Users/someone/work/projects/very-long-directory-name/internal/tui/agent_screen_reader_test.go and nothing else."

// agyWrap breaks text into rows of at most width characters as agy draws its
// box: at a space where it can, hard through a word longer than the row.
func agyWrap(text string, width int) []string {
	var rows []string
	for len(text) > width {
		cut := strings.LastIndex(text[:width+1], " ")
		if cut <= 0 {
			rows = append(rows, text[:width])
			text = text[width:]
			continue
		}
		rows = append(rows, text[:cut])
		text = strings.TrimLeft(text[cut:], " ")
	}
	return append(rows, text)
}

// rwciScrolledScreen is the w48 capture's frame around body, wrapped at the
// box's width, with its first hidden rows scrolled out behind the marker.
func rwciScrolledScreen(t *testing.T, body string, hidden int) (string, []string) {
	t.Helper()
	rows := strings.Split(agentCapture(t, rwciScrolled), "\n")
	wrapped := agyWrap(body, 44)
	if hidden < 1 || hidden >= len(wrapped) {
		t.Fatalf("hidden %d of %d rows", hidden, len(wrapped))
	}
	box := []string{fmt.Sprintf("> ↑ %d more lines", hidden)}
	for _, r := range wrapped[hidden:] {
		box = append(box, "  "+r)
	}
	screen := append(append(append([]string{}, rows[:8]...), box...), rows[19:]...)
	return strings.Join(screen, "\n"), wrapped
}

// F1, red first (at 2ea0cad: false): the path split inside the visible rows,
// and split across the top visible row, both read as the message.
func TestAgyScrolledBox_AWordSplitAcrossRowsStillMatches(t *testing.T) {
	_, wrapped := rwciScrolledScreen(t, rwciPathBody, 1)
	top := -1
	for i, r := range wrapped {
		if i > 0 && !strings.HasPrefix(r, " ") && !strings.HasSuffix(wrapped[i-1], " ") &&
			strings.Contains(rwciPathBody, wrapped[i-1]+r) {
			top = i // the row starts inside a word the row above began
			break
		}
	}
	if top < 0 {
		t.Fatalf("fixture: no word split across rows in %q", wrapped)
	}
	for _, hidden := range []int{1, top} {
		t.Run(fmt.Sprintf("hidden %d (split at the top: %v)", hidden, hidden == top), func(t *testing.T) {
			screen, _ := rwciScrolledScreen(t, rwciPathBody, hidden)
			f := agyReader.read(strings.Split(screen, "\n"))
			if !f.box || f.draftHidden != hidden {
				t.Fatalf("frame %+v", f)
			}
			if !f.matchesDraft(rwciPathBody) {
				t.Errorf("the scrolled box did not match the message it shows:\n%s", screen)
			}
			// The negative twins: another path at the end, and nothing hidden.
			if f.matchesDraft(strings.Replace(rwciPathBody, "reader_test.go", "writer_test.go", 1)) {
				t.Error("matched a message with another path")
			}
			visible := strings.Join(f.draftRows, "")
			if f.matchesDraft(visible) {
				t.Error("matched the visible rows alone, nothing hidden above them")
			}
		})
	}
}
