package repocache

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var start = time.Date(2026, 10, 31, 22, 0, 0, 0, time.UTC)

func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "LocalAppData", "XDG_CACHE_HOME"} {
		t.Setenv(key, dir)
	}
	return dir
}

func page(sha, link string, count int) []byte {
	row := fmt.Sprintf(`{"sha":%q,"commit":{"committer":{"date":"2026-10-31T21:40:00Z"},"message":"subject\nbody"}}`, sha)
	return []byte("HTTP/2.0 200 OK\r\nETag: \"tag\"\r\n" + link + "\r\n[" + strings.TrimSuffix(strings.Repeat(row+",", count), ",") + "]")
}

const more = "Link: <next>; rel=\"next\"\r\n"

func TestRepoCache_UnchangedHourThenOneMove(t *testing.T) {
	isolate(t)
	queries, full, pages := 0, 0, 0
	moved := false
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("unbounded read")
		}
		if name == "git" {
			return nil, errors.New("no git")
		}
		if strings.Contains(args[1], "page=2") {
			pages++
			if !strings.Contains(args[1], "sha="+strings.Repeat("b", 40)) || len(args) != 3 {
				t.Fatalf("page not pinned or carried first page condition: %v", args)
			}
			return page(strings.Repeat("c", 40), "", 2), nil
		}
		queries++
		if args[1] != "repos/example/project/commits?sha=main&per_page=100" || args[2] != "--include" {
			t.Fatalf("unstable endpoint: %v", args)
		}
		if queries > 1 && !strings.Contains(strings.Join(args, " "), `If-None-Match: "tag"`) {
			t.Fatalf("missing conditional: %v", args)
		}
		if queries > 1 && !moved {
			return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), nil
		}
		full++
		if moved {
			return page(strings.Repeat("b", 40), more, 100), nil
		}
		return page(strings.Repeat("a", 40), "", 1), nil
	}
	read := func(at time.Time, want int) {
		t.Helper()
		h, _, _, err := Read(t.Context(), run, Source{Slug: "example/project", URL: "example"}, at, at.Add(-6*time.Hour))
		if err != nil || len(h.Commits) != want || h.Commits[0].Subject != "subject" {
			t.Fatalf("at %v: %d commits %v", at, len(h.Commits), err)
		}
	}
	read(start, 1)
	for i := 1; i <= 60; i++ {
		read(start.Add(time.Duration(i)*time.Minute), 1)
	}
	if queries != 21 || full != 1 || pages != 0 {
		t.Fatalf("after cold + hour: queries %d full %d pages %d", queries, full, pages)
	}
	moved = true
	read(start.Add(63*time.Minute), 102)
	read(start.Add(64*time.Minute), 102)
	if queries != 22 || full != 2 || pages != 1 {
		t.Fatalf("after move: queries %d full %d pages %d", queries, full, pages)
	}
}

func TestRepoCache_ExactTipInRoleOrProductIsReadOnly(t *testing.T) {
	for _, product := range []bool{false, true} {
		root := isolate(t)
		t.Setenv("INITECH_AGENT", "")
		dir := filepath.Join(root, "peer", "src")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		src := LocalSources(root, []string{"peer"}, "")
		if product {
			src = LocalSources(root, nil, dir)
		}
		src.Slug, src.URL = "example/project", "https://github.com/example/project"
		tip := strings.Repeat("a", 40)
		var calls []string
		run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			if name == "git" && args[0] == "ls-remote" {
				return []byte(tip + "\trefs/heads/main\n"), nil
			}
			if name == "git" && len(args) > 3 && args[1] == dir && args[2] == "log" && args[3] == tip {
				return []byte("2026-10-31T21:00:00Z\tfrom clone"), nil
			}
			t.Fatalf("read changed refs or asked gh: %s", calls)
			return nil, nil
		}
		h, _, _, err := Read(t.Context(), run, src, start, start.Add(-time.Hour))
		if err != nil || len(h.Commits) != 1 || h.Commits[0].Subject != "from clone" || len(calls) != 2 {
			t.Fatalf("%+v %v calls %v", h, err, calls)
		}
	}
}

func TestRepoCache_ResetAndPartialPagePreserveLastCompleteAnswer(t *testing.T) {
	isolate(t)
	calls := 0
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls++
		switch calls {
		case 1:
			return page(strings.Repeat("a", 40), "", 1), nil
		case 2:
			return page(strings.Repeat("b", 40), more, 100), nil
		case 3:
			return []byte(fmt.Sprintf("HTTP/2.0 403 Forbidden\r\nx-ratelimit-remaining: 0\r\nx-ratelimit-reset: %d\r\n\r\nprivate", start.Add(time.Hour).Unix())), errors.New("private")
		default:
			return page(strings.Repeat("c", 40), "", 2), nil
		}
	}
	read := func(sec int) (History, time.Time, error) {
		h, at, _, err := Read(t.Context(), run, Source{Slug: "example/project"}, start.Add(time.Duration(sec)*time.Second), start.Add(-time.Hour))
		return h, at, err
	}
	if _, _, err := read(0); err != nil {
		t.Fatal(err)
	}
	for _, sec := range []int{180, 360, 3599} {
		h, at, err := read(sec)
		if err == nil || strings.Contains(err.Error(), "private") || !at.Equal(start) || len(h.Commits) != 1 || calls != 3 {
			t.Fatalf("second %d: %d calls, %d commits as of %v, %v", sec, calls, len(h.Commits), at, err)
		}
	}
	h, _, err := read(3600)
	if err != nil || calls != 4 || len(h.Commits) != 2 {
		t.Fatalf("after reset: calls %d, %+v, %v", calls, h, err)
	}
}

func TestRepoCache_OlderRequestAndPrivateDisposableFiles(t *testing.T) {
	isolate(t)
	calls := 0
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls++
		if calls == 1 {
			data := page(strings.Repeat("a", 40), more, 100)
			return []byte(strings.ReplaceAll(string(data), "21:40:00", "14:00:00")), nil
		}
		if calls == 2 {
			return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), nil
		}
		return page(strings.Repeat("a", 40), "", 1), nil
	}
	read := func(sec, hours int) error {
		_, _, _, err := Read(t.Context(), run, Source{Slug: "example/project"}, start.Add(time.Duration(sec)*time.Second), start.Add(-time.Duration(hours)*time.Hour))
		return err
	}
	if read(0, 6) != nil || read(179, 12) != ErrShortWindow || calls != 1 || read(180, 12) != nil || calls != 3 {
		t.Fatalf("older window: %d calls", calls)
	}
	root, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "initech", "repo")
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("files: %v %v", files, err)
	}
	for _, name := range []string{dir, filepath.Join(dir, files[0].Name()), filepath.Join(dir, files[1].Name())} {
		fi, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0600)
		if fi.IsDir() {
			mode = 0700
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != mode {
			t.Errorf("mode %v, want %v", fi.Mode(), mode)
		}
		if strings.HasSuffix(name, ".json") {
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
		}
	}
	if read(181, 6) != nil || calls != 4 {
		t.Fatalf("deleted answer: calls %d", calls)
	}
}

func TestRepoCache_OfflineCloneStillAnswersSecondReport(t *testing.T) {
	isolate(t)
	src := Source{Slug: "demo/product", URL: "https://github.com/demo/product", Own: "own", Clones: []string{"own"}}
	var fetches int
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name != "git" {
			t.Fatalf("git fallback reached %s", name)
		}
		switch {
		case args[0] == "ls-remote":
			return nil, errors.New("offline")
		case args[2] == "remote":
			return []byte(src.URL), nil
		case args[2] == "fetch":
			fetches++
			return nil, context.DeadlineExceeded
		case args[2] == "log" && args[3] == "origin/main":
			return []byte("2026-10-31T21:20:00Z\tkept work"), nil
		default:
			t.Fatalf("unexpected command %v", args)
			return nil, nil
		}
	}
	for _, offset := range []int{0, 10, 179} {
		h, _, note, err := Read(t.Context(), run, src, start.Add(time.Duration(offset)*time.Second), start.Add(-time.Hour))
		if err != nil || len(h.Commits) != 1 || h.Commits[0].Subject != "kept work" || !strings.Contains(note, "timed out") || fetches != 1 {
			t.Fatalf("second %d: %d commits, note %q, %v, %d fetches", offset, len(h.Commits), note, err, fetches)
		}
	}
}
