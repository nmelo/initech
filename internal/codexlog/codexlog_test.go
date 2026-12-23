package codexlog

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	idA = "01a2a32f-200b-7ec1-9868-e6d30f696ebf"
	idB = "01a2a332-2daa-7c30-92eb-7de54a63b9ef"
)

// home is an empty home folder for Codex.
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

func rollout(h, id string) string {
	return filepath.Join(h, ".codex", "sessions", "2026", "12", "01", "rollout-2026-12-01T08-55-04-"+id+".jsonl")
}

// Only a file placed and named as a conversation is opened. Beside it lie the
// sign-in and other files, under every disguise of path: never opened.
func TestOpen_OnlyAConversationByItsPlaceAndName(t *testing.T) {
	h := home(t)
	good := put(t, rollout(h, idA), "{}\n")
	codex := filepath.Join(h, ".codex")
	auth := put(t, filepath.Join(codex, "auth.json"), "the sign-in")
	day := filepath.Dir(good)
	bad := map[string]string{
		"the sign-in":            auth,
		"a path back to it":      filepath.Join(day, "..", "..", "..", "..", "auth.json"),
		"sign-in in the folder":  put(t, filepath.Join(day, "auth.json"), "the sign-in"),
		"another name":           put(t, filepath.Join(day, "rollout-notes.jsonl"), "x"),
		"compressed":             put(t, good+".zst", "x"),
		"no id":                  put(t, filepath.Join(day, "rollout-2026-12-01T08-55-04-.jsonl"), "x"),
		"outside the folder":     put(t, filepath.Join(h, "elsewhere", filepath.Base(good)), "x"),
		"archived":               put(t, filepath.Join(codex, "archived_sessions", filepath.Base(good)), "x"),
		"straight in the folder": put(t, filepath.Join(codex, "sessions", filepath.Base(good)), "x"),
		"missing":                rollout(h, idB),
		"empty":                  "",
	}
	if runtime.GOOS != "windows" {
		link := rollout(h, "01a2a332-2daa-7c30-92eb-000000000001")
		if err := os.Symlink(auth, link); err != nil {
			t.Fatal(err)
		}
		bad["a link to the sign-in by a good name"] = link
		dir := rollout(h, "01a2a332-2daa-7c30-92eb-000000000002")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		bad["a folder by a good name"] = dir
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

// A home reached through a link is the same folder.
func TestOpen_ThroughALinkedHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege there")
	}
	real := home(t)
	put(t, rollout(real, idA), "{}\n")
	link := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", link)
	for _, h := range []string{real, link} {
		f, err := Open(rollout(h, idA))
		if err != nil {
			t.Errorf("under %s: %v", h, err)
			continue
		}
		f.Close()
	}
}

func TestFind_TheConversationWithAnID(t *testing.T) {
	h := home(t)
	good := put(t, rollout(h, idA), "{}\n")
	if got := Find(idA); got != good {
		t.Errorf("found %q, want %q", got, good)
	}
	for _, id := range []string{idB, "", "*", "../../auth", strings.ToUpper(idA)} {
		if got := Find(id); got != "" {
			t.Errorf("id %q found %q", id, got)
		}
	}
}

// The first line tells a seat's own conversation from a subagent's and a
// headless run's, and names what a fork was forked from.
func TestReadHead_SaysWhoseItIs(t *testing.T) {
	line := func(rest string) string {
		return fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":"/w",%s}}`, idA, rest) + "\n" + `{"type":"event_msg"}`
	}
	for name, c := range map[string]struct {
		text string
		own  bool
		base string
	}{
		"a seat":     {line(`"source":"cli","thread_source":"user"`), true, ""},
		"a subagent": {line(`"source":{"subagent":{"thread_spawn":{"depth":1}}},"thread_source":"subagent"`), false, ""},
		"marked cli": {line(`"source":"cli","thread_source":"subagent"`), false, ""},
		"headless":   {line(`"source":"exec","thread_source":"user"`), false, ""},
		"not said":   {line(`"source":"cli"`), false, ""},
		"a fork":     {line(`"source":"cli","thread_source":"user","history_base":{"thread_id":"` + idB + `","end_byte_offset":42}`), true, idB},
		"a bad base": {line(`"source":"cli","thread_source":"user","history_base":{"thread_id":"../x","end_byte_offset":42}`), true, ""},
	} {
		h, err := ReadHead(strings.NewReader(c.text))
		if err != nil || h.ID != idA || h.Cwd != "/w" || h.Own != c.own {
			t.Errorf("%s: %+v, %v; want own %v", name, h, err, c.own)
		}
		if got := h.Base; (got == nil) != (c.base == "") || got != nil && (got.ID != c.base || got.End != 42) {
			t.Errorf("%s: base %+v, want %q", name, got, c.base)
		}
	}
	for name, text := range map[string]string{
		"empty": "", "still being written": `{"type":"session_meta","payload":{"id":"` + idA, "not JSON": "rollout\n",
		"another line first": `{"type":"event_msg","payload":{"id":"` + idA + `"}}` + "\n", "no id": `{"type":"session_meta","payload":{}}` + "\n",
	} {
		if h, err := ReadHead(strings.NewReader(text)); err == nil {
			t.Errorf("%s reads %+v", name, h)
		}
	}
}
