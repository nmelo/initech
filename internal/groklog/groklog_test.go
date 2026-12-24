package groklog

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

const (
	idA = "01a2a32f-0000-7000-8000-00000000000a"
	idB = "01a2a32f-0000-7000-8000-00000000000b"
)

func home(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	return h
}

func put(t *testing.T, path, text string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func folder(h, id string) string {
	return filepath.Join(h, ".grok", "sessions", "%2Fwork%2Fdemo", id)
}

// Only a conversation by its place and name is opened. Beside it lie the
// sign-in and Grok's other files, under every disguise of path: never opened.
func TestOpen_OnlyAConversationByItsPlaceAndName(t *testing.T) {
	h := home(t)
	dir := folder(h, idA)
	good := put(t, filepath.Join(dir, "updates.jsonl"), "{}\n")
	grok := filepath.Join(h, ".grok")
	auth := put(t, filepath.Join(grok, "auth.json"), "the sign-in")
	bad := map[string]string{
		"the sign-in":             auth,
		"a path back to it":       filepath.Join(dir, "..", "..", "..", "auth.json"),
		"what went to the model":  put(t, filepath.Join(dir, "chat_history.jsonl"), "x"),
		"its events":              put(t, filepath.Join(dir, "events.jsonl"), "x"),
		"no id":                   put(t, filepath.Join(grok, "sessions", "%2Fwork%2Fdemo", "notes", "updates.jsonl"), "x"),
		"deeper":                  put(t, filepath.Join(dir, "subagents", idB, "updates.jsonl"), "x"),
		"straight in the folder":  put(t, filepath.Join(grok, "sessions", idB, "updates.jsonl"), "x"),
		"outside Grok's sessions": put(t, filepath.Join(h, "elsewhere", idA, "updates.jsonl"), "x"),
		"a hidden folder":         put(t, filepath.Join(grok, "sessions", ".trash", idA, "updates.jsonl"), "x"),
		"a folder with spaces":    put(t, filepath.Join(grok, "sessions", "my notes", idA, "updates.jsonl"), "x"),
		"an id not Grok's":        put(t, filepath.Join(folder(h, "01a2a32f-0000-4000-8000-00000000000a"), "updates.jsonl"), "x"),
		"missing":                 filepath.Join(folder(h, idB), "updates.jsonl"),
		"empty":                   "",
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(folder(h, "01a2a32f-0000-7000-8000-00000000000c"), "updates.jsonl")
		os.MkdirAll(filepath.Dir(link), 0o700)
		if err := os.Symlink(auth, link); err != nil {
			t.Fatal(err)
		}
		bad["a link to the sign-in by a good name"] = link
		sub := filepath.Join(folder(h, "01a2a32f-0000-7000-8000-00000000000d"), "updates.jsonl")
		if err := os.MkdirAll(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		bad["a folder by a good name"] = sub
	}
	for name, path := range bad {
		if f, err := Open(path); err == nil {
			f.Close()
			t.Errorf("%s was opened", name)
		}
	}
	f, err := Open(good)
	if err != nil || ID(good) != idA {
		t.Fatalf("the conversation: %v, id %q", err, ID(good))
	}
	f.Close()
}

// An events file held open names its conversation, begun or not. One in another
// place is a conversation this package does not read; any other file is none.
func TestHeld_TheConversationOfAnEventsFile(t *testing.T) {
	h := home(t)
	dir := folder(h, idA)
	mine := put(t, filepath.Join(dir, "events.jsonl"), "x")
	file := filepath.Join(dir, "updates.jsonl")
	if got, written, known, ok := Held(mine); got != file || written || !known || !ok {
		t.Errorf("not begun: %q, %v, %v, %v", got, written, known, ok)
	}
	put(t, file, "{}\n")
	if got, written, known, ok := Held(mine); got != file || !written || !known || !ok {
		t.Errorf("begun: %q, %v, %v, %v", got, written, known, ok)
	}
	away := put(t, filepath.Join(h, "own-home", "sessions", "%2Fwork", idA, "events.jsonl"), "x")
	if got, _, known, ok := Held(away); got != "" || known || !ok {
		t.Errorf("a home of its own: %q, known %v, ok %v", got, known, ok)
	}
	for _, path := range []string{"", "/dev/ttys001", put(t, filepath.Join(dir, "events.jsonl.lock"), "x"), file} {
		if got, _, _, ok := Held(path); ok || got != "" {
			t.Errorf("%q names %q", path, got)
		}
	}
}

func TestWithin_AllOfGroksFolderAndNothingElse(t *testing.T) {
	h := home(t)
	for path, want := range map[string]bool{
		put(t, filepath.Join(folder(h, idA), "updates.jsonl"), "x"):                            true,
		put(t, filepath.Join(h, ".grok", "auth.json"), "x"):                                    true,
		put(t, filepath.Join(h, ".grok-notes", idA, "updates.jsonl"), "x"):                     false,
		put(t, filepath.Join(h, ".claude", "projects", "sessions", idA, "updates.jsonl"), "x"): false,
		filepath.Join(h, ".grok", "missing"):                                                   true,
		filepath.Join(h, ".claude", "..", ".grok", "auth.json"):                                true,
		filepath.Join(h, ".grok", "..", "missing"):                                             false,
		"": false,
	} {
		if got := Within(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	outside := put(t, filepath.Join(h, "outside.jsonl"), "x")
	out, in := filepath.Join(h, ".grok", "leads-out.jsonl"), filepath.Join(h, "leads-in.jsonl")
	for link, to := range map[string]string{out: outside, in: filepath.Join(h, ".grok", "auth.json")} {
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
		if !Within(link) {
			t.Errorf("a link at %s is not Grok's", link)
		}
		if f, err := Open(link); err == nil {
			f.Close()
			t.Errorf("a link at %s was opened", link)
		}
	}
}

// A sessions folder that is a link to another place is Grok's all the same, by
// either name of a file in it.
func TestWithin_ALinkedSessionsFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege there")
	}
	h := home(t)
	kept := put(t, filepath.Join(h, "kept", "%2Fwork%2Fdemo", idA, "updates.jsonl"), "x")
	if err := os.Mkdir(filepath.Join(h, ".grok"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(h, "kept"), SessionsDir()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{kept, filepath.Join(folder(h, idA), "updates.jsonl")} {
		if !Within(path) || ID(path) != idA {
			t.Errorf("%s: within %v, id %q", path, Within(path), ID(path))
		}
	}
}

func TestHeadOf_WhoseItIsAndItsModel(t *testing.T) {
	h := home(t)
	path := put(t, filepath.Join(folder(h, idA), "updates.jsonl"), "{}\n")
	sum := filepath.Join(folder(h, idA), "summary.json")
	if _, err := HeadOf(path); err == nil {
		t.Error("read a head with no summary beside it")
	}
	for kind, own := range map[string]bool{"": true, `,"session_kind":"fork"`: true, `,"session_kind":"subagent"`: false} {
		put(t, sum, `{"info":{"id":"`+idA+`"},"current_model_id":"grok-4.5"`+kind+`}`)
		if got, err := HeadOf(path); err != nil || got != (Head{Own: own, Model: "grok-4.5"}) {
			t.Errorf("%s: %+v, %v", kind, got, err)
		}
	}
	for name, text := range map[string]string{"broken": "{", "another's": `{"info":{"id":"` + idB + `"}}`} {
		put(t, sum, text)
		if got, err := HeadOf(path); err == nil {
			t.Errorf("%s summary gives %+v", name, got)
		}
	}
	if runtime.GOOS != "windows" {
		os.Remove(sum)
		if err := os.Symlink(put(t, filepath.Join(h, ".grok", "auth.json"), `{"info":{"id":"`+idA+`"}}`), sum); err != nil {
			t.Fatal(err)
		}
		if _, err := HeadOf(path); err == nil {
			t.Error("followed a summary that is a link")
		}
	}
}
