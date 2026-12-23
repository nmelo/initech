package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/appserve"
)

// ini-s4uv: initech progress and app-serve's progress pass start a number of
// bd programs that does not grow with the beads (it was one bd comments per
// bead), and print what they printed before, byte for byte. The pins under
// testdata/s4uv were written by v3.6.0; S4UV_WRITE_PINS=1 rewrites them,
// only on purpose.

var s4uvNow = time.Date(2026, 10, 31, 22, 0, 0, 0, time.UTC)

// s4uvTexts are comments as rigs write them: AC lines, waits, line breaks,
// quotes, emoji, bytes SQL and JSON quote, and one longer than a pipe's buffer.
var s4uvTexts = []string{
	"AC 1 proven: \"quoted\" and it's 'fine'; -- not sql",
	"WAIT: the shared test cluster\nsecond line\twith a tab",
	"waiting on the build Mac \U0001F6A7 ☾ é \\ backslash \\n not a break",
	"PLAN: " + strings.Repeat("a long line of text. ", 4000),
	"DONE: landed",
}

type s4uvComment struct {
	ID        string    `json:"id"`
	IssueID   string    `json:"issue_id"`
	Author    string    `json:"author"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

// s4uvBd is a rig's bd: it answers a comment read for one bead (as v3.6.0
// asked) and an export of all, and counts each start.
type s4uvBd struct {
	list     string
	order    []string
	comments map[string][]s4uvComment
	mode     string // "", "fail", "slow", "unreadable" or "short": how a comment read ends

	mu     sync.Mutex
	starts map[string]int // by bd subcommand
}

// newS4uvBd is n beads past open in the given number of dotted efforts, every
// fifth one undotted (an effort of its own), each with comments except every
// seventh, which has none.
func newS4uvBd(t *testing.T, n, efforts int) *s4uvBd {
	t.Helper()
	f := &s4uvBd{comments: map[string][]s4uvComment{}, starts: map[string]int{}}
	statuses := []string{"in_progress", "waiting", "ready_for_qa", "closed", "in_progress"}
	var beads []map[string]any
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("s-%c.%d", 'a'+rune(i%efforts), i)
		if i%5 == 4 {
			id = fmt.Sprintf("s-solo%d", i)
		}
		at := s4uvNow.Add(-time.Duration(2+i%9) * time.Hour)
		b := map[string]any{"id": id, "title": fmt.Sprintf("bead %d", i), "status": statuses[i%len(statuses)],
			"description": "Story.\n\n### Acceptance Criteria\n- AC1 one\n- AC2 two\n",
			"assignee":    fmt.Sprintf("eng%d", i%4+1), "created_at": at.Add(-time.Hour), "updated_at": at}
		if b["status"] == "closed" {
			b["closed_at"] = at
		}
		if i%7 != 6 {
			for k := 0; k <= i%len(s4uvTexts); k++ {
				// k 0 and 1 share a second: their order is bd's.
				f.comments[id] = append(f.comments[id], s4uvComment{ID: fmt.Sprintf("%04d-%d", i, k), IssueID: id,
					Author: fmt.Sprintf("eng%d", k%4+1), Text: s4uvTexts[(i+k)%len(s4uvTexts)],
					CreatedAt: at.Add(time.Duration(k/2) * time.Minute)})
			}
		}
		b["comment_count"] = len(f.comments[id])
		f.order = append(f.order, id)
		beads = append(beads, b)
	}
	raw, err := json.Marshal(beads)
	if err != nil {
		t.Fatal(err)
	}
	f.list = string(raw)
	if n == 0 {
		f.list = "[]"
	}
	return f
}

func (f *s4uvBd) RunInDir(dir, name string, args ...string) (string, error) {
	if name != "bd" {
		return "", errors.New("unexpected call: " + name)
	}
	if len(args) > 0 && args[0] == "--readonly" {
		args = args[1:]
	}
	f.mu.Lock()
	f.starts[args[0]]++
	f.mu.Unlock()
	switch args[0] {
	case "list":
		return f.list, nil
	case "config":
		return "ready_for_qa,in_qa,qa_passed,waiting_on_nelson,waiting", nil
	case "comments", "export":
	default:
		return "", errors.New("unexpected call: bd " + strings.Join(args, " "))
	}
	switch f.mode {
	case "fail":
		return "", errors.New("bd: exit status 1: database is locked")
	case "slow":
		return "", context.DeadlineExceeded
	case "unreadable":
		return `[{"id": "x", "text": "cut off`, nil
	}
	if args[0] == "export" {
		var out strings.Builder
		for _, id := range f.order {
			if f.mode == "short" && len(f.comments[id]) > 0 {
				continue // an export that leaves out beads the list counted comments on
			}
			raw, err := json.Marshal(map[string]any{"_type": "issue", "id": id, "comments": f.comments[id]})
			if err != nil {
				return "", err
			}
			out.Write(append(raw, '\n'))
		}
		return out.String(), nil
	}
	out := []any{}
	for _, c := range f.comments[args[1]] {
		out = append(out, c)
	}
	raw, err := json.Marshal(out)
	return string(raw), err
}

func (f *s4uvBd) Run(name string, args ...string) (string, error) {
	return f.RunInDir("", name, args...)
}

func (f *s4uvBd) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.starts {
		n += c
	}
	return n
}

// s4uvProject is a rig folder with no repo, so only bd is read.
func s4uvProject(t *testing.T) string {
	t.Helper()
	progressCacheHome(t)
	dir := t.TempDir()
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", filepath.Join(dir, "none.sock"))
	if err := os.WriteFile(filepath.Join(dir, "initech.yaml"), []byte("project: demo\nroot: "+dir+"\nroles:\n  - eng1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := progressNow
	progressNow = func() time.Time { return s4uvNow }
	t.Cleanup(func() { progressNow = old })
	return dir
}

func s4uvProgress(t *testing.T, f *s4uvBd, asJSON bool) string {
	t.Helper()
	dir := s4uvProject(t)
	defer chdirForTest(t, dir)()
	oldR, oldH, oldJ := progressRunner, progressHours, progressJSON
	defer func() { progressRunner, progressHours, progressJSON = oldR, oldH, oldJ }()
	progressRunner, progressHours, progressJSON = f, 6, asJSON
	var out strings.Builder
	progressCmd.SetOut(&out)
	defer progressCmd.SetOut(nil)
	if err := runProgress(progressCmd, nil); err != nil {
		t.Fatalf("progress: %v", err)
	}
	return out.String()
}

// s4uvPin compares got with what v3.6.0 wrote for the same data.
func s4uvPin(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join(filepath.Dir(progressTestdata), "s4uv", name)
	if os.Getenv("S4UV_WRITE_PINS") == "1" {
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
		t.Errorf("%s is not what v3.6.0 printed.\n--- got:\n%s\n--- v3.6.0:\n%s", name, got, want)
	}
}

// Red at v3.6.0: 3, 38 and 215 starts or so, one more for each bead.
func TestProgress_BdStartsDoNotGrowWithTheBeads(t *testing.T) {
	first := 0
	for _, n := range []int{1, 50, 300} {
		f := newS4uvBd(t, n, 1)
		s4uvProgress(t, f, false)
		if first == 0 {
			first = f.total()
		}
		if got := f.total(); got != first || got > 3 {
			t.Errorf("%d beads: %d bd starts %v, want %d at every size and at most 3", n, got, f.starts, first)
		}
	}
}

func TestProgress_PrintsWhatV360Printed(t *testing.T) {
	s4uvPin(t, "progress-50.txt", s4uvProgress(t, newS4uvBd(t, 50, 3), false))
	s4uvPin(t, "progress-50.json", s4uvProgress(t, newS4uvBd(t, 50, 3), true))
}

// A comment read that fails, runs out of time or cannot be read gives what
// a failed read gave: the note, and never a bead that reads as having none.
func TestProgress_AFailedCommentReadSaysSo(t *testing.T) {
	for _, mode := range []string{"fail", "slow", "unreadable"} {
		t.Run(mode, func(t *testing.T) {
			f := newS4uvBd(t, 12, 1)
			f.mode = mode
			s4uvPin(t, "progress-12-failed.txt", s4uvProgress(t, f, false))
		})
	}
}

// An export that leaves out beads the list counted comments on says so for
// each, and only for those: a bead with none counted has none.
func TestProgress_AnExportShortOfTheListIsNotReadAsNoComments(t *testing.T) {
	f := newS4uvBd(t, 14, 1)
	f.mode = "short"
	if out := s4uvProgress(t, f, false); !strings.Contains(out, "note: comments not read for 12 bead(s);") {
		t.Errorf("14 beads, 2 with no comments, and an export without the 12:\n%s", out)
	}
}

// Open beads have no use for comments: a rig of them starts no read, and none
// is counted as not read.
func TestProgress_OpenBeadsAskForNoComments(t *testing.T) {
	f := newS4uvBd(t, 1, 1)
	f.list = strings.Replace(f.list, `"status":"in_progress"`, `"status":"open"`, 1)
	f.mode = "fail"
	if out := s4uvProgress(t, f, false); strings.Contains(out, "not read for") || f.starts["export"] != 0 {
		t.Errorf("one open bead: %d exports\n%s", f.starts["export"], out)
	}
}

// Feed it nothing: no beads, and one bead with no comments.
func TestProgress_NoBeadsAndNoCommentsPrintAsBefore(t *testing.T) {
	s4uvPin(t, "progress-0.txt", s4uvProgress(t, newS4uvBd(t, 0, 1), false))
	f := newS4uvBd(t, 3, 1)
	f.comments = map[string][]s4uvComment{}
	f.list = strings.NewReplacer(`"comment_count":1`, `"comment_count":0`, `"comment_count":2`, `"comment_count":0`, `"comment_count":3`, `"comment_count":0`).Replace(f.list)
	s4uvPin(t, "progress-3-no-comments.txt", s4uvProgress(t, f, false))
}

// s4uvBackend is app-serve's own backend over one running rig.
type s4uvBackend struct {
	*appBackend
	rig appserve.Rig
}

func (b *s4uvBackend) FindRigs() []appserve.Rig                         { return []appserve.Rig{b.rig} }
func (b *s4uvBackend) Panes(appserve.Rig) ([]appserve.PaneState, error) { return nil, nil }

// s4uvPass runs app-serve's progress pass once and returns what the phone
// reads from GET /v1/progress.
func s4uvPass(t *testing.T, f *s4uvBd) string {
	t.Helper()
	dir := s4uvProject(t)
	token := "s4uv-fixture-token"
	s := appserve.New(appserve.Config{Backend: &s4uvBackend{appBackend: &appBackend{runner: f}, rig: appserve.Rig{Name: "demo", Root: dir}},
		Digest: sha256.Sum256([]byte(token)), HasToken: true, Now: func() time.Time { return s4uvNow },
		After: func(time.Duration) <-chan time.Time { return nil }})
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the first read runs at once; then the loop ends
	s.RunProgress(ctx)
	req := httptest.NewRequest(http.MethodGet, "/v1/progress", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/progress: %d %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// Red at v3.6.0: a list, a config read and one comments read per bead for
// every effort, every five minutes.
func TestAppServe_AProgressPassStartsAFixedNumberOfBd(t *testing.T) {
	first := 0
	for _, c := range []struct{ beads, efforts int }{{1, 1}, {50, 3}, {300, 6}} {
		f := newS4uvBd(t, c.beads, c.efforts)
		s4uvPass(t, f)
		if first == 0 {
			first = f.total()
		}
		t.Logf("%d beads in %d efforts: %d bd starts %v", c.beads, c.efforts, f.total(), f.starts)
		if got := f.total(); got != first || got > 4 {
			t.Errorf("%d beads in %d efforts: %d bd starts %v, want %d at every size and at most 4", c.beads, c.efforts, got, f.starts, first)
		}
	}
}

func TestAppServe_AProgressPassReadsWhatV360Read(t *testing.T) {
	s4uvPin(t, "app-progress-60.json", s4uvPass(t, newS4uvBd(t, 60, 3)))
}
