package rignumbers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/repocache"
)

func TestSlug_ReadsGitHubURLs(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/nmelo/initech":     "nmelo/initech",
		"https://github.com/nmelo/initech.git": "nmelo/initech",
		"git@github.com:nmelo/initech.git":     "nmelo/initech",
	} {
		if got, ok := Slug(url); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", url, got, ok, want)
		}
	}
	for _, url := range []string{"", "https://gitlab.com/a/b", "/local/path"} {
		if got, ok := Slug(url); ok {
			t.Errorf("%q gave %q", url, got)
		}
	}
}

// fakeGH answers the two repo reads from canned JSON and counts its calls.
type fakeGH struct {
	calls    []string
	commits  string
	runs     string
	failWith error
}

func (f *fakeGH) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	if f.failWith != nil {
		return nil, f.failWith
	}
	if len(args) > 1 && strings.Contains(args[1], "/commits?") {
		return []byte(okHeader + f.commits), nil
	}
	return []byte(okHeader + `{"workflow_runs":` + f.runs + "}"), nil
}

const okHeader = "HTTP/2.0 200 OK\r\n\r\n"

const commitsJSON = `[{"commit":{"message":"fix(tui): a thing (ini-aaa)\n\nbody","committer":{"date":"2026-11-04T17:55:00Z"}}},
{"commit":{"message":"docs: a sentence","committer":{"date":"2026-11-04T16:00:00Z"}}}]`

const runsJSON = `[{"conclusion":"success","created_at":"2026-11-04T17:50:00Z","updated_at":"2026-11-04T17:52:00Z"},
{"conclusion":"failure","created_at":"2026-11-04T17:40:00Z","updated_at":"2026-11-04T17:46:00Z"}]`

func TestGatherRepo_ReadsCommitsAndRunsInTwoCalls(t *testing.T) {
	isolateCache(t)
	f := &fakeGH{commits: commitsJSON, runs: runsJSON}
	in := Input{Now: now}
	if err := GatherRepo(context.Background(), f.run, repocache.Source{Slug: "nmelo/initech"}, &in); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 2 || !strings.Contains(f.calls[0], "repos/nmelo/initech/commits") || !strings.Contains(f.calls[1], "/actions/runs?branch=main&event=push&per_page=100") {
		t.Fatalf("calls %q", f.calls)
	}
	n := Compute(in)
	intIs(t, "merges/h", n.MergesPerHour, 1)
	intIs(t, "gate red", n.GateRed, 1)
	if in.Commits[0].Subject != "fix(tui): a thing (ini-aaa)" {
		t.Errorf("subject %q, want the first line only", in.Commits[0].Subject)
	}
}

// gh unreachable: an error to log once, both reads unknown.
func TestGatherRepo_GHUnreachableLeavesTheNumbersUnknown(t *testing.T) {
	isolateCache(t)
	f := &fakeGH{failWith: errors.New("could not resolve host")}
	in := Input{Now: now}
	err := GatherRepo(context.Background(), f.run, repocache.Source{Slug: "nmelo/initech"}, &in)
	if err == nil || !strings.Contains(err.Error(), "commits not read, CI runs not read") || strings.Contains(err.Error(), "could not resolve host") {
		t.Fatalf("err %v", err)
	}
	if in.CommitsKnown || in.RunsKnown || !in.HasRepo {
		t.Fatalf("input %+v", in)
	}
}

// A rig with no repo reads nothing.
func TestGatherRepo_NoSlugReadsNothing(t *testing.T) {
	f := &fakeGH{}
	in := Input{Now: now, HasRepo: true}
	if err := GatherRepo(context.Background(), f.run, repocache.Source{}, &in); err != nil || len(f.calls) != 0 || in.HasRepo {
		t.Fatalf("err %v calls %q input %+v", err, f.calls, in)
	}
}

func isolateCache(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "LocalAppData", "XDG_CACHE_HOME"} {
		t.Setenv(key, dir)
	}
}

func TestGatherRepo_SharedProgressHistoryAndOneRunListPerThreeMinutes(t *testing.T) {
	isolateCache(t)
	api, lists := 0, 0
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "git" {
			return nil, errors.New("no clone")
		}
		if strings.Contains(args[1], "/commits?") {
			api++
			if api == 1 {
				return []byte("HTTP/2.0 200 OK\r\nETag: \"fixture\"\r\n\r\n" + commitsJSON), nil
			}
			return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), nil
		}
		lists++
		return []byte(okHeader + `{"workflow_runs":` + runsJSON + "}"), nil
	}
	src := repocache.Source{Slug: "example/project"}
	if _, _, _, err := repocache.Read(t.Context(), run, src, now, now.Add(-6*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		in := Input{Now: now.Add(time.Duration(i) * time.Minute)}
		if err := GatherRepo(t.Context(), run, src, &in); err != nil {
			t.Errorf("minute %d: %v", i, err)
			break
		}
		if !in.CommitsKnown || len(in.Commits) != 2 || !in.RunsKnown || len(in.Runs) != 2 {
			t.Fatalf("minute %d: %+v", i, in)
		}
	}
	if api != 20 || lists != 20 {
		t.Fatalf("including initial progress read: %d commit questions, %d run lists, want 20 each", api, lists)
	}
}

func TestGatherRepo_UsesOnlyLatestHundredFromLongerHistory(t *testing.T) {
	isolateCache(t)
	row := `{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","commit":{"message":"latest","committer":{"date":"2026-11-04T17:55:00Z"}}}`
	first := strings.TrimSuffix(strings.Repeat(row+",", 100), ",")
	src := repocache.Source{Slug: "example/project"}
	reads := 0
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if strings.Contains(args[1], "/actions/runs?") {
			return []byte(okHeader + `{"workflow_runs":[]}`), nil
		}
		reads++
		if reads == 1 {
			return []byte("HTTP/2.0 200 OK\r\nLink: <next>; rel=\"next\"\r\n\r\n[" + first + "]"), nil
		}
		return []byte(okHeader + "[" + strings.Replace(row, "latest", "older", 1) + "]"), nil
	}
	h, _, _, err := repocache.Read(t.Context(), run, src, now, now.Add(-6*time.Hour))
	if err != nil || len(h.Commits) != 101 || h.Commits[100].Subject != "older" {
		t.Fatalf("progress: %d commits %v", len(h.Commits), err)
	}
	in := Input{Now: now}
	if err := GatherRepo(t.Context(), run, src, &in); err != nil || !in.CommitsKnown || len(in.Commits) != 100 || in.Commits[99].Subject != "latest" || reads != 2 {
		t.Fatalf("rig: %d commits, %d reads, %v", len(in.Commits), reads, err)
	}
}
