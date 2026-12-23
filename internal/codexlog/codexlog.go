// Package codexlog says which files are Codex conversations and opens them,
// and nothing else in Codex's folder: that folder also holds its sign-in. Its
// callers are window 1, which names a seat's conversation, and the app
// service, which checks that name again before it reads.
//
// Codex keeps one file for each conversation, at
// ~/.codex/sessions/<yyyy>/<mm>/<dd>/rollout-<time>-<id>.jsonl, a JSON object
// a line. The first line says whose it is: a seat's own, a subagent's or a
// headless run's. Measured on Codex 0.177.3.
package codexlog

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// firstLineMax bounds the first line. It carries Codex's instructions, about
// 20 KB.
const firstLineMax = 4 << 20

var (
	// place is where a conversation lies under the sessions folder, and its
	// name: the one rule that says a file may be opened.
	place = regexp.MustCompile(`^\d{4}/\d{2}/\d{2}/rollout-\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}-([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.jsonl$`)
	name  = regexp.MustCompile(`^rollout-.*\.jsonl$`)
	idRE  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// ErrNotConversation is a path that is not a Codex conversation's.
var ErrNotConversation = errors.New("not a Codex conversation file")

// SessionsDir is Codex's default sessions folder. A seat with a CODEX_HOME of
// its own keeps its conversations elsewhere, and they are not read.
func SessionsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex", "sessions")
}

// Named reports whether path has a Codex conversation's file name, wherever it
// lies. It opens nothing and is no leave to open.
func Named(path string) bool { return name.MatchString(filepath.Base(path)) }

// ID is the conversation id in the name of a file that may be opened, "" for
// any other path. Links are resolved first, so none leads out of the folder.
func ID(path string) string {
	_, id := resolve(path)
	return id
}

func resolve(path string) (real, id string) {
	root, err := filepath.EvalSymlinks(SessionsDir())
	if err != nil {
		return "", ""
	}
	if real, err = filepath.EvalSymlinks(path); err != nil {
		return "", ""
	}
	rel, err := filepath.Rel(root, real)
	if err != nil {
		return "", ""
	}
	m := place.FindStringSubmatch(filepath.ToSlash(rel))
	if m == nil {
		return "", ""
	}
	return real, m[1]
}

// Open opens the conversation at path: a regular file, placed and named as
// Codex does. Any other path is ErrNotConversation, and is not opened.
func Open(path string) (*os.File, error) {
	real, id := resolve(path)
	if id == "" {
		return nil, ErrNotConversation
	}
	if st, err := os.Lstat(real); err != nil || !st.Mode().IsRegular() {
		return nil, ErrNotConversation
	}
	return os.Open(real)
}

// Find is the file of the conversation with this id, "" when there is none. It
// reads folder names alone.
func Find(id string) string {
	if !idRE.MatchString(id) {
		return ""
	}
	found, _ := filepath.Glob(filepath.Join(SessionsDir(), "*", "*", "*", "rollout-*-"+id+".jsonl"))
	for _, path := range found {
		if ID(path) == id {
			return path
		}
	}
	return ""
}

// Head is what a conversation's first line says of it.
type Head struct {
	ID  string
	Cwd string // the folder it was started in
	// Own is a conversation held in a terminal by a person or initech, and not
	// a subagent's or a headless run's.
	Own bool
	// Base is the conversation this one was forked from, nil for none: this
	// file holds only what came after.
	Base *Base
}

// Base is the start of another conversation: its first End bytes.
type Base struct {
	ID  string
	End int64
}

// ReadHead reads the first line of an open conversation.
func ReadHead(r io.Reader) (Head, error) {
	line, err := bufio.NewReader(io.LimitReader(r, firstLineMax)).ReadBytes('\n')
	if err != nil {
		return Head{}, fmt.Errorf("its first line is not whole: %w", err)
	}
	var first struct {
		Type    string `json:"type"`
		Payload struct {
			ID           string          `json:"id"`
			Cwd          string          `json:"cwd"`
			Source       json.RawMessage `json:"source"`
			ThreadSource string          `json:"thread_source"`
			HistoryBase  *struct {
				ThreadID string `json:"thread_id"`
				End      int64  `json:"end_byte_offset"`
			} `json:"history_base"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(line, &first); err != nil || first.Type != "session_meta" || !idRE.MatchString(first.Payload.ID) {
		return Head{}, errors.New("its first line does not say whose it is")
	}
	p := first.Payload
	h := Head{ID: p.ID, Cwd: p.Cwd, Own: string(p.Source) == `"cli"` && p.ThreadSource == "user"}
	if b := p.HistoryBase; b != nil && idRE.MatchString(b.ThreadID) && b.End > 0 {
		h.Base = &Base{ID: b.ThreadID, End: b.End}
	}
	return h, nil
}

// HeadOf is the head of the conversation at path.
func HeadOf(path string) (Head, error) {
	f, err := Open(path)
	if err != nil {
		return Head{}, err
	}
	defer f.Close()
	return ReadHead(f)
}
