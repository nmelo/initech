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
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/appserve"
	"github.com/nmelo/initech/internal/beadcomments"
	iexec "github.com/nmelo/initech/internal/exec"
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
// asked), the reader's SQL and an export of all, and counts each start.
type s4uvBd struct {
	list     string
	order    []string
	comments map[string][]s4uvComment
	mode     string // "", "fail", "slow", "unreadable" or "short": how a comment read ends
	embedded bool   // bd refuses SQL
	stmt     string // the last statement answered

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
	case "sql":
		if f.embedded {
			return "", errors.New("bd: exit status 1\nError: 'bd sql' is not yet supported in embedded mode")
		}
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
	if args[0] == "sql" {
		return f.sql(args[1])
	}
	out := []any{}
	for _, c := range f.comments[args[1]] {
		out = append(out, c)
	}
	raw, err := json.Marshal(out)
	return string(raw), err
}

// OutputInDir is RunInDir held to its cap, as exec.DefaultRunner holds a real bd.
func (f *s4uvBd) OutputInDir(_ context.Context, dir string, maxBytes int, name string, args ...string) (string, error) {
	out, err := f.RunInDir(dir, name, args...)
	if err == nil && len(out) > maxBytes {
		return "", iexec.ErrTooMuchOutput
	}
	return out, err
}

// growClosed makes the closed beads' comments long, so that an export of
// everything is over the cap while the beads at work stay as they were: a
// large rig's bulk is in its closed beads (ini-s4uv).
func (f *s4uvBd) growClosed(t *testing.T) {
	t.Helper()
	var beads []struct{ ID, Status string }
	if err := json.Unmarshal([]byte(f.list), &beads); err != nil {
		t.Fatal(err)
	}
	size := 0
	for _, b := range beads {
		if cs := f.comments[b.ID]; b.Status == "closed" && len(cs) > 0 {
			cs[0].Text = strings.Repeat("long ago ", 1<<20)
			size += len(cs[0].Text)
		}
	}
	if size <= beadcomments.MaxOutput {
		t.Fatalf("the closed beads hold %d bytes, want over the cap of %d", size, beadcomments.MaxOutput)
	}
}

func (f *s4uvBd) Run(name string, args ...string) (string, error) {
	return f.RunInDir("", name, args...)
}

// s4uvPart is one SELECT of the statement: whole comments, or a row an author.
var s4uvPart = regexp.MustCompile(`^select issue_id, (?:id, author, text, created_at, 1 as n from comments where issue_id in \(([^)]*)\)|'' as id, author, '' as text, max\(created_at\) as created_at, count\(\*\) as n from comments(?: where issue_id (in|not in) \(([^)]*)\))? group by issue_id, author)$`)

// sql answers the reader's statement as Dolt does, rows in no order, and
// refuses any other.
func (f *s4uvBd) sql(stmt string) (string, error) {
	f.stmt = stmt
	rows := []map[string]any{}
	for _, part := range strings.Split(stmt, " union all ") {
		m := s4uvPart.FindStringSubmatch(part)
		if m == nil {
			return "", errors.New("unexpected statement: " + part)
		}
		in := func(list, id string) bool { return slices.Contains(strings.Split(list, ","), "'"+id+"'") }
		for _, id := range f.order {
			cs := f.comments[id]
			if f.mode == "short" && len(cs) > 0 {
				continue // an answer without beads the list counted comments on
			}
			if m[1] != "" {
				for k := len(cs) - 1; k >= 0 && in(m[1], id); k-- {
					rows = append(rows, map[string]any{"issue_id": id, "id": cs[k].ID, "author": cs[k].Author, "text": cs[k].Text, "created_at": cs[k].CreatedAt, "n": 1})
				}
				continue
			}
			if m[2] != "" && in(m[3], id) != (m[2] == "in") {
				continue
			}
			by := map[string]map[string]any{}
			for _, c := range cs {
				r := by[c.Author]
				if r == nil {
					r = map[string]any{"issue_id": id, "id": "", "author": c.Author, "text": "", "created_at": c.CreatedAt, "n": 0}
					by[c.Author], rows = r, append(rows, r)
				}
				r["n"] = r["n"].(int) + 1
				if at := r["created_at"].(time.Time); c.CreatedAt.After(at) {
					r["created_at"] = c.CreatedAt
				}
			}
		}
	}
	raw, err := json.Marshal(rows)
	return string(raw), err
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
	for _, n := range []int{1, 50, 300} {
		for want, embedded := range map[int]bool{3: false, 4: true} {
			f := newS4uvBd(t, n, 1)
			f.embedded = embedded
			s4uvProgress(t, f, false)
			if got := f.total(); got != want {
				t.Errorf("%d beads, SQL refused %v: %d bd starts %v, want %d at every size", n, embedded, got, f.starts, want)
			}
		}
	}
}

func TestProgress_PrintsWhatV360Printed(t *testing.T) {
	for _, embedded := range []bool{false, true} {
		f := newS4uvBd(t, 50, 3)
		f.embedded = embedded
		s4uvPin(t, "progress-50.txt", s4uvProgress(t, f, false))
		s4uvPin(t, "progress-50.json", s4uvProgress(t, f, true))
	}
}

// A comment read that fails, runs out of time or cannot be read gives what
// a failed read gave: the note, and never a bead that reads as having none.
func TestProgress_AFailedCommentReadSaysSo(t *testing.T) {
	for _, mode := range []string{"fail", "slow", "unreadable"} {
		t.Run(mode, func(t *testing.T) {
			f := newS4uvBd(t, 12, 1)
			f.mode = mode
			s4uvPin(t, "progress-12-failed.txt", s4uvProgress(t, f, false))
			if f.total() != 3 {
				t.Errorf("starts %v, want no second command after the failure", f.starts)
			}
		})
	}
}

// An answer that leaves out beads the list counted comments on says so for
// each, and only for those: a bead with none counted has none.
func TestProgress_AnAnswerShortOfTheListIsNotReadAsNoComments(t *testing.T) {
	f := newS4uvBd(t, 14, 1)
	f.mode = "short"
	if out := s4uvProgress(t, f, false); !strings.Contains(out, "note: comments not read for 12 bead(s);") {
		t.Errorf("14 beads, 2 with no comments, and an answer without the 12:\n%s", out)
	}
}

// A rig whose comments are over the read's cap has the report it had at
// v3.6.0, not one with its comments not read.
func TestProgress_ARigOverTheCapPrintsWhatV360Printed(t *testing.T) {
	f := newS4uvBd(t, 50, 3)
	f.growClosed(t)
	s4uvPin(t, "progress-50.txt", s4uvProgress(t, f, false))
	if f.total() != 3 {
		t.Errorf("%d bd starts %v, want 3", f.total(), f.starts)
	}
}

func TestAppServe_ARigOverTheCapReadsWhatV360Read(t *testing.T) {
	f := newS4uvBd(t, 60, 3)
	f.growClosed(t)
	s4uvPin(t, "app-progress-60.json", s4uvPass(t, f))
}

// Open beads have no use for comments: a rig of them starts no read, and none
// is counted as not read.
func TestProgress_OpenBeadsAskForNoComments(t *testing.T) {
	f := newS4uvBd(t, 1, 1)
	f.list = strings.Replace(f.list, `"status":"in_progress"`, `"status":"open"`, 1)
	f.mode = "fail"
	if out := s4uvProgress(t, f, false); strings.Contains(out, "not read for") || f.starts["sql"] != 0 {
		t.Errorf("one open bead: %d reads\n%s", f.starts["sql"], out)
	}
}

// Beside other beads an open one is not asked for either.
func TestProgress_AnOpenBeadIsNotAskedForAmongOthers(t *testing.T) {
	f := newS4uvBd(t, 3, 1)
	f.list = strings.Replace(f.list, `"status":"in_progress"`, `"status":"open"`, 1)
	s4uvProgress(t, f, false)
	if strings.Contains(f.stmt, "'"+f.order[0]+"'") || !strings.Contains(f.stmt, "'"+f.order[1]+"'") {
		t.Errorf("asked %s; want %s and not the open %s", f.stmt, f.order[1], f.order[0])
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
	for _, c := range []struct{ beads, efforts int }{{1, 1}, {50, 3}, {300, 6}} {
		f := newS4uvBd(t, c.beads, c.efforts)
		s4uvPass(t, f)
		if got := f.total(); got != 3 {
			t.Errorf("%d beads in %d efforts: %d bd starts %v, want 3 at every size", c.beads, c.efforts, got, f.starts)
		}
	}
}

// s4uvRigs is one runner over several rigs, by folder.
type s4uvRigs map[string]*s4uvBd

func (r s4uvRigs) RunInDir(dir, name string, args ...string) (string, error) {
	return r[dir].RunInDir(dir, name, args...)
}

func (r s4uvRigs) Run(name string, args ...string) (string, error) {
	return "", errors.New("run outside a rig: " + name)
}

// One service reads rigs whose bd answers SQL and rigs whose bd refuses it:
// each refusal is remembered for its own rig, and asked for once.
func TestAppServe_ARefusalOfSQLIsRememberedForItsRigAlone(t *testing.T) {
	server, embedded := s4uvProject(t), s4uvProject(t)
	rigs := s4uvRigs{server: newS4uvBd(t, 20, 2), embedded: newS4uvBd(t, 20, 2)}
	rigs[embedded].embedded = true
	b := &appBackend{runner: rigs}
	for range 2 {
		for _, dir := range []string{embedded, server} {
			if reps, err := b.ActiveProgress(appserve.Rig{Name: "demo", Root: dir}); err != nil || len(reps) == 0 {
				t.Fatalf("%d reports, %v", len(reps), err)
			}
		}
	}
	if s, e := rigs[server].starts, rigs[embedded].starts; s["sql"] != 2 || s["export"] != 0 || e["sql"] != 1 || e["export"] != 2 {
		t.Errorf("two passes: server %v, embedded %v; want 2 sql, and 1 refused sql then 2 exports", s, e)
	}
}

func TestAppServe_AProgressPassReadsWhatV360Read(t *testing.T) {
	s4uvPin(t, "app-progress-60.json", s4uvPass(t, newS4uvBd(t, 60, 3)))
}
