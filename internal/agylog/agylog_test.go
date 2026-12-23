package agylog

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const (
	idA = "01a2a32f-0000-4000-8000-00000000000a"
	idB = "01a2a32f-0000-4000-8000-00000000000b"
)

func home(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	return h
}

func put(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func link(t *testing.T, to, at string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
	return at
}

// Only a conversation by its place and name is opened. The sign-in lies in the
// folder above, every project's prompts and the databases beside it: never
// opened, under any disguise of path, and never left to another reader.
func TestOpen_OnlyAConversationByItsPlaceAndName(t *testing.T) {
	h := home(t)
	good := put(t, Path(idA))
	logs := filepath.Dir(good)
	auth := put(t, filepath.Join(h, ".gemini", "oauth_creds.json"))
	bad := map[string]string{
		"the sign-in":          auth,
		"a path back to it":    filepath.Join(Dir(), "brain", "..", "..", "oauth_creds.json"),
		"every prompt":         put(t, filepath.Join(Dir(), "history.jsonl")),
		"the database":         put(t, filepath.Join(Dir(), "conversations", idA+".db")),
		"the shortened one":    put(t, filepath.Join(logs, "transcript.jsonl")),
		"a copy beside it":     put(t, filepath.Join(logs, "transcript_full.jsonl.bak")),
		"a piece":              put(t, filepath.Join(logs, "chunks", "transcript_full", "00000000.jsonl")),
		"another id":           put(t, Path("notes")),
		"an id not agy's":      put(t, Path("01a2a32f-0000-7000-8000-00000000000a")),
		"deeper":               put(t, filepath.Join(Dir(), "brain", "x", idA, ".system_generated", "logs", "transcript_full.jsonl")),
		"missing in its place": Path(idB),
	}
	if runtime.GOOS != "windows" {
		bad["a link to the sign-in by a good name"] = link(t, auth, Path("01a2a32f-0000-4000-8000-00000000000c"))
		bad["a link into the folder"] = link(t, auth, filepath.Join(h, "notes.jsonl"))
		dir := Path("01a2a32f-0000-4000-8000-00000000000d")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		bad["a folder by a good name"] = dir
	}
	for name, path := range bad {
		if f, err := Open(path); err == nil {
			f.Close()
			t.Errorf("%s was opened", name)
		}
		if !Within(path) {
			t.Errorf("%s is left to another reader", name)
		}
	}
	f, err := Open(good)
	if err != nil || ID(good) != idA || !Within(good) {
		t.Fatalf("the conversation: %v, id %q, within %v", err, ID(good), Within(good))
	}
	f.Close()
	for _, path := range []string{"", put(t, filepath.Join(h, "elsewhere", idA, ".system_generated", "logs", "transcript_full.jsonl")), put(t, filepath.Join(h, ".gemini-notes", "x.jsonl"))} {
		if Within(path) || ID(path) != "" {
			t.Errorf("%q: within %v, id %q", path, Within(path), ID(path))
		}
	}
}

func TestOpen_ThroughALinkedBrain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege there")
	}
	h := home(t)
	kept := put(t, filepath.Join(h, "kept", idA, ".system_generated", "logs", "transcript_full.jsonl"))
	link(t, filepath.Join(h, "kept"), filepath.Join(Dir(), "brain"))
	for _, path := range []string{kept, Path(idA)} {
		f, err := Open(path)
		if err != nil || !Within(path) {
			t.Errorf("%s: %v, within %v", path, err, Within(path))
			continue
		}
		f.Close()
	}
}

// The lock a running agy holds names its conversation. One in another place is
// a conversation this package does not read; any other file is none.
func TestHeld_TheConversationOfALock(t *testing.T) {
	h := home(t)
	if id, ok := Held(put(t, filepath.Join(Dir(), "presence", idA+".lock"))); id != idA || !ok {
		t.Errorf("its lock names %q, %v", id, ok)
	}
	if id, ok := Held(put(t, filepath.Join(h, "own", "presence", idA+".lock"))); id != "" || !ok {
		t.Errorf("a lock elsewhere names %q, %v", id, ok)
	}
	for _, path := range []string{"", "/dev/ttys001", filepath.Join(Dir(), "presence"), put(t, filepath.Join(Dir(), "presence", "x.lock")),
		put(t, filepath.Join(Dir(), "conversations", idA+".lock")), put(t, filepath.Join(Dir(), "conversations", idA+".db"))} {
		if id, ok := Held(path); id != "" || ok {
			t.Errorf("%q names %q, %v", path, id, ok)
		}
		if got := Database(path); got != (filepath.Ext(path) == ".db") {
			t.Errorf("%q a database: %v", path, got)
		}
	}
	for _, path := range []string{filepath.Join(Dir(), "conversation_summaries.db"), filepath.Join(Dir(), "brain", idA+".db"), filepath.Join(Dir(), "conversations", "x.db")} {
		if Database(path) {
			t.Errorf("%q is taken for a conversation's database", path)
		}
	}
}
