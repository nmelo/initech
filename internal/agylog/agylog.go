// Package agylog says which files are an Antigravity (agy) conversation's and
// opens them, and nothing else in its folder: that folder also holds its
// sign-in, and history.jsonl, what was typed in every project. Its callers are
// window 1, which names a seat's conversation, and the app service, which
// checks that name again before it reads.
//
// agy keeps a conversation's text in
// ~/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript_full.jsonl,
// a JSON object a line. A running agy holds presence/<id>.lock open for the
// conversation it is in, and for no other. Measured on agy 1.6.3.
package agylog

import (
	"errors"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strings"
)

const idPattern = `([0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})`

var (
	// place is where a conversation lies under the brain folder: the one rule
	// that says a file may be opened.
	place    = regexp.MustCompile(`^` + idPattern + `/\.system_generated/logs/transcript_full\.jsonl$`)
	lock     = regexp.MustCompile(`^` + idPattern + `\.lock$`)
	database = regexp.MustCompile(`^` + idPattern + `\.db$`)
)

// ErrNotConversation is a path that is not an agy conversation's.
var ErrNotConversation = errors.New("not an Antigravity conversation file")

// Dir is agy's folder, "" when there is no home folder.
func Dir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

func brain() string { return filepath.Join(Dir(), "brain") }

// Path is where the conversation with this id has its text, there or not.
func Path(id string) string {
	return filepath.Join(brain(), id, ".system_generated", "logs", "transcript_full.jsonl")
}

// Within reports whether path lies in the folder agy and its sign-in share, by
// its spelling or by where its links lead, whatever it is and whether it is
// there: such a file is read by this package's rule or not at all.
func Within(path string) bool {
	root := filepath.Dir(Dir())
	if rel, err := filepath.Rel(root, path); err == nil && inside(filepath.ToSlash(rel)) {
		return true
	}
	if _, ok := below(root, path); ok {
		return true
	}
	_, ok := below(brain(), path) // which can itself be a link
	return ok
}

// Held is the id of the conversation a running agy is in, by the lock file at
// path that it holds open. ok is false for any other file. id is "" for a lock
// in a folder this package does not read.
func Held(path string) (id string, ok bool) {
	m := lock.FindStringSubmatch(filepath.Base(path))
	if m == nil || filepath.Base(filepath.Dir(path)) != "presence" {
		return "", false
	}
	if rel, in := below(filepath.Join(Dir(), "presence"), path); !in || rel != m[0] {
		return "", true
	}
	return m[1], true
}

// Database reports whether path is named as the database of a conversation. agy
// holds that of each conversation it was in. It is never opened.
func Database(path string) bool {
	return database.MatchString(filepath.Base(path)) && filepath.Base(filepath.Dir(path)) == "conversations"
}

// ID is the conversation id of a file that may be opened, "" for any other
// path. Links are resolved first, so none leads out of the folder.
func ID(path string) string {
	_, id := resolve(path)
	return id
}

// Open opens the conversation at path: a regular file, placed and named as agy
// does. Any other path is ErrNotConversation, and is not opened.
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

func resolve(path string) (real, id string) {
	rel, ok := below(brain(), path)
	if !ok {
		return "", ""
	}
	m := place.FindStringSubmatch(pathpkg.Clean(rel))
	if m == nil {
		return "", ""
	}
	real, _ = filepath.EvalSymlinks(path)
	return real, m[1]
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

// inside reports a relative path that does not lead out of where it starts.
func inside(rel string) bool { return rel != ".." && !strings.HasPrefix(rel, "../") }
