// Package groklog says which files are a Grok conversation's and opens them,
// and nothing else in Grok's folder: that folder also holds its sign-in. Its
// callers are window 1, which names a seat's conversation, and the app
// service, which checks that name again before it reads.
//
// Grok keeps a folder for each conversation,
// ~/.grok/sessions/<the seat's folder, encoded>/<id>/. In it updates.jsonl is
// the conversation, a JSON object a line, and summary.json says what kind of
// conversation it is. A running Grok holds events.jsonl beside them open.
// Measured on Grok 1.0.116.
package groklog

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	conversation = "updates.jsonl"
	summary      = "summary.json"
	events       = "events.jsonl"
	// summaryMax bounds summary.json, about 1 KB.
	summaryMax = 1 << 20
)

// place is where a conversation's folder lies under the sessions folder: the
// one rule that says its files may be opened. The first part is the seat's
// folder, percent-encoded, or a slug of a long one; the second the id Grok
// gives, a version 7 UUID.
var place = regexp.MustCompile(`^[A-Za-z0-9%_~-][A-Za-z0-9%._~-]*/([0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})$`)

// ErrNotConversation is a path that is not a Grok conversation's.
var ErrNotConversation = errors.New("not a Grok conversation file")

// SessionsDir is Grok's default sessions folder. A seat with a GROK_HOME of its
// own keeps its conversations elsewhere, and they are not read.
func SessionsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".grok", "sessions")
}

// Within reports whether path lies in Grok's folder, by its spelling or by where
// its links lead, whatever it is and whether it is there: such a file is read by
// this package's rule or not at all.
func Within(path string) bool {
	root := filepath.Dir(SessionsDir())
	if rel, err := filepath.Rel(root, path); err == nil && inside(filepath.ToSlash(rel)) {
		return true
	}
	if _, ok := below(root, path); ok {
		return true
	}
	_, ok := below(SessionsDir(), path) // which can itself be a link
	return ok
}

// inside reports a relative path that does not lead out of where it starts.
func inside(rel string) bool { return rel != ".." && !strings.HasPrefix(rel, "../") }

// Held is the conversation whose events file a running Grok holds open at
// path, and whether it is written yet: a new seat's is not until it is begun.
// ok is false for any other file. known is false when path is an events file
// of a place this package does not read.
func Held(path string) (file string, written, known, ok bool) {
	if filepath.Base(path) != events {
		return "", false, false, false
	}
	if _, id := resolve(path, events); id == "" {
		return "", false, false, true
	}
	file = filepath.Join(filepath.Dir(path), conversation)
	_, err := os.Lstat(file)
	return file, err == nil, true, true
}

// ID is the conversation id of a file that may be opened, "" for any other
// path. Links are resolved first, so none leads out of the folder.
func ID(path string) string {
	_, id := resolve(path, conversation)
	return id
}

// below is path's place under root, both without links.
func below(root, path string) (rel string, ok bool) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return "", false
	}
	rel, err = filepath.Rel(root, path)
	rel = filepath.ToSlash(rel)
	return rel, err == nil && inside(rel)
}

// resolve is path without links and the id of its conversation, both "" unless
// it is that conversation's file called name.
func resolve(path, name string) (real, id string) {
	rel, ok := below(SessionsDir(), path)
	if !ok {
		return "", ""
	}
	dir, file := pathpkg.Split(rel)
	m := place.FindStringSubmatch(strings.TrimSuffix(dir, "/"))
	if m == nil || file != name {
		return "", ""
	}
	real, _ = filepath.EvalSymlinks(path)
	return real, m[1]
}

// Open opens the conversation at path: a regular file, placed and named as Grok
// does. Any other path is ErrNotConversation, and is not opened.
func Open(path string) (*os.File, error) {
	real, id := resolve(path, conversation)
	if id == "" {
		return nil, ErrNotConversation
	}
	return regular(real)
}

func regular(path string) (*os.File, error) {
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return nil, ErrNotConversation
	}
	return os.Open(path)
}

// Head is what Grok says of a conversation beside it.
type Head struct {
	// Own is a conversation held in a terminal, and not a subagent's.
	Own   bool
	Model string // the model it runs on now
}

// HeadOf reads what Grok says of the conversation at path.
func HeadOf(path string) (Head, error) {
	real, id := resolve(path, conversation)
	if id == "" {
		return Head{}, ErrNotConversation
	}
	f, err := regular(filepath.Join(filepath.Dir(real), summary))
	if err != nil {
		return Head{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, summaryMax))
	if err != nil {
		return Head{}, err
	}
	var s struct {
		Info struct {
			ID string `json:"id"`
		} `json:"info"`
		Kind  string `json:"session_kind"`
		Model string `json:"current_model_id"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return Head{}, err
	}
	if s.Info.ID != id {
		return Head{}, ErrNotConversation
	}
	return Head{Own: s.Kind != "subagent", Model: s.Model}, nil
}
