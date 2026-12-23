package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/watch"
)

// ini-s4uv: one bead poll starts a number of bd programs that does not grow
// with the beads that are stuck, waiting or watched (it was one bd comments
// for each), and the panel, the waits and the watches read as they did. A
// fake bd first on PATH logs every start, so a list, a config read, an events
// read and a comments read all count, by whatever route the window asks. The
// pins under testdata/s4uv were written by v3.6.0 (-update-golden).

var s4uvT0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

const s4uvFakeBd = `#!/bin/sh
D="$S4UV_DIR"
[ "$1" = "--readonly" ] && shift
echo "$1" >> "$D/starts"
case "$1" in
list) cat "$D/list.json" ;;
config) case "$3" in
  events-journal) echo true ;;
  *) echo "ready_for_qa,in_qa,qa_passed,waiting" ;;
  esac ;;
events) ;;
comments | export)
  case "$(cat "$D/mode")" in
  fail) echo "database is locked" >&2; exit 1 ;;
  unreadable) echo '[{"id": "x", "text": "cut' ; exit 0 ;;
  esac
  case "$1" in
  comments) cat "$D/comments/$2.json" ;;
  export) cat "$D/export.jsonl" ;;
  esac ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`

// s4uvWindow is a window over n beads, a third each stuck, waiting on a
// comment's stated wait and watched for a comment, all with comments but every
// seventh. mode is how a comment read ends.
func s4uvWindow(t *testing.T, n int, mode string) (*TUI, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake bd is a POSIX sh script")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	root := filepath.Join(dir, "rig")
	for _, d := range []string{bin, filepath.Join(root, ".beads"), filepath.Join(dir, "comments")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string, v any) {
		raw, ok := v.(string)
		if !ok {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			raw = string(b)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(raw), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	beads := []map[string]any{}
	var export strings.Builder
	var watched []string
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("s-%c.%d", 'a'+rune(i%2), i)
		at := s4uvT0.Add(-time.Duration(3+i%5) * time.Hour)
		status := []string{"in_progress", "waiting", "ready_for_qa"}[i%3]
		cs := []map[string]any{}
		add := func(author, text string, after time.Duration) {
			c := map[string]any{"id": fmt.Sprintf("%04d-%d", i, len(cs)), "issue_id": id, "author": author, "text": text, "created_at": at.Add(after)}
			cs = append(cs, c)
		}
		if i%7 != 6 {
			add("eng1", "PLAN: \"quoted\" it's 'fine'\n\U0001F6A7 ☾ é \\ "+strings.Repeat("long ", 2000), time.Minute)
			add("super", []string{"WAIT: s-a.0 lands", "WAIT: the build Mac", "WAIT: 2026-12-02"}[i/3%3], 2*time.Minute)
			add("qa2", "PASS", 2*time.Minute) // the same second as the one before
		}
		beads = append(beads, map[string]any{"id": id, "title": fmt.Sprintf("bead %d", i), "status": status, "assignee": fmt.Sprintf("eng%d", i%4+1),
			"created_at": at.Add(-time.Hour), "updated_at": at, "comment_count": len(cs)})
		line, err := json.Marshal(map[string]any{"_type": "issue", "id": id, "comments": cs})
		if err != nil {
			t.Fatal(err)
		}
		if mode != "short" || len(cs) == 0 {
			export.Write(append(line, '\n'))
		}
		write(filepath.Join("comments", id+".json"), cs)
		if i%3 == 2 {
			watched = append(watched, id)
		}
	}
	write("list.json", beads)
	write("export.jsonl", export.String())
	write("mode", mode)
	write("starts", "")
	write(filepath.Join("bin", "bd"), s4uvFakeBd)
	t.Setenv("S4UV_DIR", dir)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	isolateRepoCache(t)
	stubAfter(t)
	recordInitechLines(t)

	// No super pane, so a line for super is logged and not sent: no send
	// outlives the test.
	tui := newTestTUI(testPane("eng1"), testPane("eng2"), testPane("eng3"), testPane("eng4"))
	tui.project, tui.projectRoot = e4cProject(t, "15m"), root
	store, note := watch.Open(filepath.Join(dir, "watches.yaml"), s4uvT0)
	if note != "" {
		t.Fatal(note)
	}
	store.WaitingLimit = len(watched) + 1
	for _, id := range watched {
		if _, err := store.Add(watch.Watch{Owner: "eng1", Kind: watch.KindBeadComment, Why: "verdict", Deadline: s4uvT0.Add(24 * time.Hour),
			Params: map[string]string{"bead": id, "author": "qa2"}}, s4uvT0.Add(-24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	tui.watches = store
	tui.startPanelKinds()
	tui.kinds.spawn = func(f func()) { f() }
	return tui, dir
}

// s4uvStarts returns the bd starts since the last call, by subcommand.
func s4uvStarts(t *testing.T, dir string) (int, string) {
	t.Helper()
	path := filepath.Join(dir, "starts")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	by := map[string]int{}
	lines := strings.Fields(string(b))
	for _, l := range lines {
		by[l]++
	}
	return len(lines), fmt.Sprint(by)
}

// s4uvShows is what the panel, the waits and the watches read after a poll.
func s4uvShows(tui *TUI, now time.Time) string {
	tui.paceAt = time.Time{}
	tui.refreshPaceLines(now)
	var out []string
	for _, r := range tui.paceRows {
		out = append(out, "row "+r)
	}
	for who, ids := range tui.paceStuckIDs {
		out = append(out, "stuck "+who+" "+strings.Join(ids, " "))
	}
	for who, ids := range tui.paceWaitingIDs {
		out = append(out, "waiting "+who+" "+strings.Join(ids, " "))
	}
	for id, w := range tui.paceWaits {
		out = append(out, fmt.Sprintf("wait %s on %s over %v %q", id, w.Target, w.Over, w.Event))
	}
	for id, r := range tui.paceReads {
		out = append(out, fmt.Sprintf("read %s moved %s by %s at %s", id, r.at.UTC().Format(time.RFC3339), r.by, r.checkedAt.UTC().Format(time.RFC3339)))
	}
	for id := range tui.paceUnread {
		out = append(out, "unread "+id)
	}
	for _, w := range tui.watches.Snapshot(now) {
		out = append(out, fmt.Sprintf("watch %s %s %s", w.Params["bead"], w.State, w.Detail))
	}
	sort.Strings(out)
	return strings.Join(out, "\n") + "\n"
}

// Red at v3.6.0: the first poll starts one bd comments per bead, and a
// minute later, nothing changed, one more per waiting bead.
func TestBeadPoll_BdStartsDoNotGrowWithTheBeads(t *testing.T) {
	polls := []time.Duration{0, beadPollInterval, 70 * time.Second}
	var first []int
	for _, n := range []int{1, 50, 300} {
		tui, dir := s4uvWindow(t, n, "")
		for i, after := range polls {
			tui.pollBeadsOnce(s4uvT0.Add(after))
			got, by := s4uvStarts(t, dir)
			t.Logf("%d beads, poll at %s: %d bd starts %s", n, after, got, by)
			if n == 1 {
				first = append(first, got)
			}
			if got != first[i] || got > 6 {
				t.Errorf("%d beads, poll at %s: %d bd starts %s, want %d at every size and at most 6", n, after, got, by, first[i])
			}
		}
	}
}

func s4uvPin(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "s4uv", name)
	if updateGolden() {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s is not what v3.6.0 showed.\n--- got:\n%s--- v3.6.0:\n%s", name, got, want)
	}
}

func TestBeadPoll_ShowsWhatV360Showed(t *testing.T) {
	tui, _ := s4uvWindow(t, 24, "")
	var out strings.Builder
	for _, after := range []time.Duration{0, beadPollInterval, 70 * time.Second} {
		now := s4uvT0.Add(after)
		tui.pollBeadsOnce(now)
		fmt.Fprintf(&out, "== poll at %s\n%s", after, s4uvShows(tui, now))
	}
	s4uvPin(t, "window-24.txt", out.String())
}

// A comment read that fails or cannot be read leaves what a failed read
// left: the crossings read by the poll, the waits unknown and not over, the
// watches waiting; never a bead that reads as having no comments.
func TestBeadPoll_AFailedCommentReadShowsWhatItDid(t *testing.T) {
	for _, mode := range []string{"fail", "unreadable", "short"} {
		t.Run(mode, func(t *testing.T) {
			tui, _ := s4uvWindow(t, 12, mode)
			tui.pollBeadsOnce(s4uvT0)
			s4uvPin(t, "window-12-failed.txt", s4uvShows(tui, s4uvT0))
		})
	}
}

// Feed it nothing: a rig with no beads.
func TestBeadPoll_NoBeadsStartsNoCommentRead(t *testing.T) {
	tui, dir := s4uvWindow(t, 0, "")
	tui.pollBeadsOnce(s4uvT0)
	if _, by := s4uvStarts(t, dir); strings.Contains(by, "comments") || strings.Contains(by, "export") {
		t.Errorf("no beads, yet comments were read: %s", by)
	}
	s4uvPin(t, "window-0.txt", s4uvShows(tui, s4uvT0))
}
