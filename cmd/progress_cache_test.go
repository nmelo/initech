package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/appserve"
)

func progressCacheHome(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "LocalAppData", "XDG_CACHE_HOME"} {
		t.Setenv(key, dir)
	}
}

func appProgressFixture(t *testing.T) (appserve.Rig, *progressFake, *time.Time) {
	t.Helper()
	progressCacheHome(t)
	dir := t.TempDir()
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", filepath.Join(dir, "dead.sock"))
	cfg := "project: demo\nroot: " + dir + "\nroles: [eng1]\n" + progressRepos
	if err := os.WriteFile(filepath.Join(dir, "initech.yaml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	now := progressFixtureNow
	old := progressNow
	t.Cleanup(func() { progressNow = old })
	progressNow = func() time.Time { return now }
	f := &progressFake{data: progressTestdata, list: `[{"id":"fx-1","status":"in_progress"}]`, comments: map[string]string{"fx-1": "[]"}}
	return appserve.Rig{Name: "demo", Root: dir}, f, &now
}

func TestAppServe_TenProgressReportsShareOneCommitRead(t *testing.T) {
	rig, f, now := appProgressFixture(t)
	for i := 0; i < 10; i++ {
		rep, err := (&appBackend{runner: f}).Progress(rig, "fx-")
		if err != nil || len(rep.Beads) != 1 || rep.Beads[0].Commits == nil || *rep.Beads[0].Commits != 2 {
			t.Fatalf("report %d: err %v, rows %+v, notes %v", i, err, rep.Beads, rep.Notes)
		}
		*now = now.Add(6 * time.Second)
	}
	if got := strings.Count(strings.Join(f.calls, "\n"), "|gh api "); got != 1 {
		t.Fatalf("ten reports made %d commit queries, want one", got)
	}
}

func TestAppServe_ReportsSharePendingRunAndRememberCompletion(t *testing.T) {
	rig, f, now := appProgressFixture(t)
	f.list = `[{"id":"fx-1","status":"waiting","updated_at":"2026-10-31T12:00:00Z","metadata":{"wait_on":"run:123"}}]`
	f.runs = map[string]string{"123": "in_progress"}
	check := func(over int) {
		t.Helper()
		rep, err := (&appBackend{runner: f}).Progress(rig, "fx-")
		if err != nil || rep.WaitingOver != over {
			t.Fatalf("waiting over %d, want %d, err %v, notes %v", rep.WaitingOver, over, err, rep.Notes)
		}
	}
	for i := 0; i < 10; i++ {
		check(0)
		*now = now.Add(6 * time.Second)
	}
	queries := func() int { return strings.Count(strings.Join(f.calls, "\n"), "/actions/runs/") }
	if queries() != 1 {
		t.Fatalf("ten reports made %d run queries, want one", queries())
	}
	*now = now.Add(2 * time.Minute)
	f.runs["123"] = "completed"
	check(1)
	*now = now.Add(24 * time.Hour)
	delete(f.runs, "123")
	check(1)
	if queries() != 2 {
		t.Fatalf("queried a completed run: %d reads", queries())
	}
}

func TestAppServe_RefusalKeepsCommitCountAndTimeWithoutPrivateOutput(t *testing.T) {
	rig, f, now := appProgressFixture(t)
	b := &appBackend{runner: f}
	if _, err := b.Progress(rig, "fx-"); err != nil {
		t.Fatal(err)
	}
	f.apiError = "HTTP/2.0 429 Too Many Requests\r\nRetry-After: 600\r\nX-Private: private\r\n\r\nprivate"
	*now = now.Add(180 * time.Second)
	for i := 0; i < 3; i++ {
		rep, err := b.Progress(rig, "fx-")
		notes := strings.Join(rep.Notes, " ")
		if err != nil || len(rep.Beads) != 1 || rep.Beads[0].Commits == nil || *rep.Beads[0].Commits != 2 || !strings.Contains(notes, "commits as of 6:00 PM") || strings.Contains(notes, "private") {
			t.Fatalf("stale report: %v, %+v, %s", err, rep.Beads, notes)
		}
		*now = now.Add(180 * time.Second)
	}
	if n := strings.Count(strings.Join(f.calls, "\n"), "|gh api "); n != 2 {
		t.Fatalf("got %d reads before reset", n)
	}
	progressCacheHome(t)
	rep, err := b.Progress(rig, "fx-")
	notes := strings.Join(rep.Notes, " ")
	if err != nil || len(rep.Beads) != 1 || rep.Beads[0].Commits != nil || !strings.Contains(notes, "commits not read") || strings.Contains(notes, "private") {
		t.Fatalf("no answer: %v %+v %s", err, rep.Beads, notes)
	}
}

func TestAppServe_CachedCommitsAgeOutOfTheReportWindow(t *testing.T) {
	rig, f, now := appProgressFixture(t)
	*now = time.Date(2026, 11, 1, 2, 14, 0, 0, time.UTC)
	for _, want := range []int{2, 1} {
		rep, err := (&appBackend{runner: f}).Progress(rig, "fx-")
		if err != nil || len(rep.Beads) != 1 || rep.Beads[0].Commits == nil || *rep.Beads[0].Commits != want {
			t.Fatalf("want %d commits, got %+v, %v", want, rep.Beads, err)
		}
		*now = now.Add(2 * time.Minute)
	}
	if n := strings.Count(strings.Join(f.calls, "\n"), "|gh api "); n != 1 {
		t.Fatalf("window slide made %d queries", n)
	}
}

func TestAppServe_RunWaitsRespectCommitRateReset(t *testing.T) {
	rig, f, now := appProgressFixture(t)
	f.list = `[{"id":"fx-1","status":"waiting","metadata":{"wait_on":"run:123"}}]`
	f.runs = map[string]string{"123": "in_progress"}
	f.apiError = "HTTP/2.0 429 Too Many Requests\r\nRetry-After: 600\r\n\r\n"
	initial := *now
	for _, sec := range []int{0, 180, 599, 600} {
		*now = initial.Add(time.Duration(sec) * time.Second)
		if sec == 600 {
			f.apiError = ""
		}
		if _, err := (&appBackend{runner: f}).Progress(rig, "fx-"); err != nil {
			t.Fatal(err)
		}
		calls := strings.Join(f.calls, "\n")
		views := strings.Count(calls, "/actions/runs/123")
		if sec < 600 && views != 0 || sec == 600 && views != 1 {
			t.Fatalf("second %d: %d waiting-run questions", sec, views)
		}
	}
}

func TestAppServe_RunWaitsShareARepositoryFile(t *testing.T) {
	rig, f, _ := appProgressFixture(t)
	for _, id := range []string{"123", "456", "789"} {
		f.list = `[{"id":"fx-1","status":"waiting","metadata":{"wait_on":"run:` + id + `"}}]`
		f.runs = map[string]string{id: "completed"}
		rep, err := (&appBackend{runner: f}).Progress(rig, "fx-")
		if err != nil || rep.WaitingOver != 1 {
			t.Fatalf("run %s: %d over, %v", id, rep.WaitingOver, err)
		}
	}
	root, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(filepath.Join(root, "initech", "repo"))
	if err != nil || len(files) != 2 {
		t.Fatalf("%d files for one repository, want answer + lock, %v", len(files), err)
	}
}
