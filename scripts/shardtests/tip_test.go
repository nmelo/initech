package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ini-2jrh: a scheduled tip run does the work only when main has moved since
// the previous tip run; every other event always does.
func TestTipGo_RunsOnlyWhenMainMoved(t *testing.T) {
	const self, sha = int64(9), "aaaaaaaa11111111"
	prev := func(id int64, head string) apiRun { return apiRun{ID: id, HeadSHA: head} }
	cases := []struct {
		name      string
		event     string
		scheduled []apiRun
		want      bool
	}{
		{"main still since the last tip run", "schedule", []apiRun{prev(self, sha), prev(8, sha)}, false},
		{"main moved", "schedule", []apiRun{prev(self, sha), prev(8, "bbbbbbbb")}, true},
		{"the first tip run", "schedule", []apiRun{prev(self, sha)}, true},
		{"nothing listed", "schedule", nil, true},
		{"only the newest other run counts", "schedule", []apiRun{prev(8, "bbbbbbbb"), prev(7, sha)}, true},
		{"a release gate push at the same sha", "push", []apiRun{prev(8, sha)}, true},
		{"a dispatch", "workflow_dispatch", []apiRun{prev(8, sha)}, true},
		{"a pull request", "pull_request", nil, true},
	}
	for _, c := range cases {
		got, why := tipGo(c.event, sha, self, c.scheduled)
		if got != c.want || why == "" {
			t.Errorf("%s: go=%v (%q), want %v", c.name, got, why, c.want)
		}
	}
}

// The tip step refuses to guess: with no token it cannot read the previous
// tip run, so a schedule run fails, and writes no answer.
func TestRunTip_AScheduleRunThatCannotReadThePreviousRunFails(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	out := filepath.Join(t.TempDir(), "output")
	t.Setenv("GITHUB_OUTPUT", out)
	err := runTip([]string{"-repo", "o/r", "-event", "schedule", "-sha", "abc", "-run-id", "1"})
	if err == nil || !strings.Contains(err.Error(), "previous tip run") {
		t.Fatalf("runTip with no token: %v, want a failure naming the previous tip run", err)
	}
	if b, _ := os.ReadFile(out); len(b) != 0 {
		t.Fatalf("wrote %q to GITHUB_OUTPUT on a failure", b)
	}
	// The twin: a push needs no API and always writes go=true.
	if err := runTip([]string{"-repo", "o/r", "-event", "push", "-sha", "abc", "-run-id", "1"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != "go=true\n" {
		t.Fatalf("GITHUB_OUTPUT = %q, want go=true", b)
	}
}

func TestTimingReport_QueueWaitRunTimeAndEachJob(t *testing.T) {
	at := func(s int) time.Time { return time.Date(2026, 12, 12, 16, 0, s, 0, time.UTC) }
	run := apiRun{CreatedAt: at(0), RunStartedAt: at(0)}
	jobs := []apiJob{
		{Name: "full-suite-1", CreatedAt: at(20), StartedAt: at(50), CompletedAt: at(140)},
		{Name: "gate", CreatedAt: at(0), StartedAt: at(12), CompletedAt: at(20)},
		{Name: "full-suite-census", CreatedAt: at(140), StartedAt: at(141)},
		{Name: "full-suite-2", CreatedAt: at(20)}, // never started: not listed
	}
	got, err := timingReport(run, jobs, at(150))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"- queue wait: 12s", "- run time: 138s",
		"| gate | 12s | 8s |", "| full-suite-1 | 30s | 90s |", "| full-suite-census | 1s | running |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "full-suite-2") {
		t.Errorf("a job that never started is listed:\n%s", got)
	}
	if strings.Index(got, "| gate |") > strings.Index(got, "| full-suite-1 |") {
		t.Errorf("jobs are not in start order:\n%s", got)
	}
	// Feed it nothing: no started job is an error, never a report of zeros.
	if _, err := timingReport(run, nil, at(150)); err == nil {
		t.Error("a run with no started job gave a report")
	}
}

// (c) of ini-2jrh, end to end: a shard that runs a failing test records it by
// name, a package that fails with no failing test is named as a package, and
// the census lists every failure in the run summary, and says none when none.
func TestFailures_AShardRecordsThemAndTheCensusListsThemInTheSummary(t *testing.T) {
	mod := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(mod, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/fx\n\ngo 1.21\n")
	write("a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestGood(t *testing.T) {}\n\nfunc TestBad(t *testing.T) { t.Fatal(\"red on purpose\") }\n")
	// b fails as a package with every test passing: its TestMain exits 3 after
	// a real run (never under -list, which the shard runs first).
	write("b/b_test.go", "package b\n\nimport (\n\t\"flag\"\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) {\n\tm.Run()\n\tif flag.Lookup(\"test.list\").Value.String() == \"\" {\n\t\tos.Exit(3)\n\t}\n}\n\nfunc TestFine(t *testing.T) {}\n")
	t.Chdir(mod)
	t.Setenv("GOFLAGS", "")
	rec := filepath.Join(t.TempDir(), "rec")
	if err := os.MkdirAll(rec, 0o755); err != nil {
		t.Fatal(err)
	}
	err := runShard([]string{"-shards", "1", "-shard", "1", "-out", rec, "example.com/fx/a", "example.com/fx/b"})
	if err == nil || !strings.Contains(err.Error(), "failing package(s)") {
		t.Fatalf("a shard with a failing test: %v, want failing package(s)", err)
	}
	got, err := readIDs(filepath.Join(rec, "failed.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"example.com/fx/a TestBad": true, "example.com/fx/b " + packageFailure: true}
	if len(got) != len(want) {
		t.Fatalf("failed.txt = %v, want %v", got, want)
	}
	for _, id := range got {
		if !want[id.String()] {
			t.Fatalf("failed.txt = %v, want %v", got, want)
		}
	}
	summary := filepath.Join(t.TempDir(), "summary")
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	if err := runCensus([]string{"-shards", "1", rec}); err != nil {
		t.Fatalf("census of one honest shard: %v", err)
	}
	b, _ := os.ReadFile(summary)
	for _, w := range []string{"### Failed tests: 2", "- `example.com/fx/a TestBad`", "- `example.com/fx/b (package)`"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("summary lacks %q:\n%s", w, b)
		}
	}
	// The green twin: no failures says so.
	var none strings.Builder
	summarize(&none, nil)
	if none.String() != "### Failed tests: none\n" {
		t.Errorf("summary of no failures = %q", none.String())
	}
}

// Bisect (ini-2jrh (a)): the first failing commit after a passing good one,
// and no answer it cannot stand behind.
func TestFirstBad_NamesTheFirstFailingCommitOrRefuses(t *testing.T) {
	s := func(sha string, failed bool) step { return step{sha: sha, subject: "s " + sha, failed: failed} }
	got, err := firstBad([]step{s("g", false), s("a", false), s("b", true), s("c", true)})
	if err != nil || got.sha != "b" {
		t.Errorf("first bad = %v (%v), want b", got.sha, err)
	}
	for name, steps := range map[string][]step{
		"the good commit fails too": {s("g", true), s("a", true)},
		"nothing fails (a flake)":   {s("g", false), s("a", false), s("b", false)},
		"no commit after good":      {s("g", false)},
		"nothing at all":            nil,
	} {
		if got, err := firstBad(steps); err == nil {
			t.Errorf("%s: named %v, want a refusal", name, got.sha)
		}
	}
}

func TestRunBisect_RefusesInputsThatAreNotNamesAndPaths(t *testing.T) {
	ok := []string{"-good", "abcdef1", "-bad", "1234567", "-tests", "TestA|TestB", "./internal/tui"}
	for name, mutate := range map[string]func([]string) []string{
		"a shell word in -tests": func(a []string) []string { a[5] = "TestA;rm"; return a },
		"a regex in -tests":      func(a []string) []string { a[5] = "Test.*"; return a },
		"a non-hex good":         func(a []string) []string { a[1] = "main"; return a },
		"a package not ./":       func(a []string) []string { a[6] = "/etc"; return a },
		"no package":             func(a []string) []string { return a[:6] },
	} {
		args := mutate(append([]string(nil), ok...))
		if err := runBisect(args); err == nil || strings.Contains(err.Error(), "ancestor") {
			t.Errorf("%s: %v, want an input refusal", name, err)
		}
	}
}
