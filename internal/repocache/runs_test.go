package repocache

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRepoCache_RateLimitOnRunHoldsAllQuestionsUntilReset(t *testing.T) {
	isolate(t)
	const slug = "example/product"
	calls := 0
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing bound")
		}
		if calls == 1 {
			return []byte(fmt.Sprintf("HTTP/2.0 403 Forbidden\r\nX-RateLimit-Remaining: 0\r\nX-RateLimit-Reset: %d\r\n\r\nprivate", start.Add(time.Hour).Unix())), errors.New("private")
		}
		return []byte("HTTP/2.0 200 OK\r\n\r\n" + `{"status":"completed"}`), nil
	}
	for _, sec := range []int{0, 180, 3599} {
		at := start.Add(time.Duration(sec) * time.Second)
		done, exists, err := RunCompleted(t.Context(), run, slug, "7", at)
		if done || !exists || err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("on refusal: %v %v %v", done, exists, err)
		}
		if _, err := PushRuns(t.Context(), run, slug, at); err == nil {
			t.Fatal("list unexpectedly available")
		}
		if _, _, _, err := Read(t.Context(), run, Source{Slug: slug}, at, at.Add(-time.Hour)); err == nil {
			t.Fatal("commits unexpectedly available")
		}
		if calls != 1 {
			t.Fatalf("%d questions before reset", calls)
		}
	}
	done, exists, err := RunCompleted(t.Context(), run, slug, "7", start.Add(time.Hour))
	if !done || !exists || err != nil || calls != 2 {
		t.Fatalf("after reset: %v %v %v calls=%d", done, exists, err, calls)
	}
}

func TestRepoCache_ListFailureIsUnknownAndPendingIDsExpire(t *testing.T) {
	isolate(t)
	const slug = "example/product"
	calls := 0
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls++
		if strings.HasSuffix(args[1], "/1") {
			return []byte("HTTP/2.0 200 OK\r\n\r\n" + `{"status":"in_progress"}`), nil
		}
		if calls == 2 {
			return []byte("HTTP/2.0 429 Too Many Requests\r\nRetry-After: 600\r\n\r\nprivate"), errors.New("private")
		}
		return []byte("HTTP/2.0 200 OK\r\n\r\n" + `{"workflow_runs":[]}`), nil
	}
	if done, exists, err := RunCompleted(t.Context(), run, slug, "1", start); done || !exists || err != nil {
		t.Fatalf("pending: %v %v %v", done, exists, err)
	}
	for _, sec := range []int{0, 180, 599} {
		list, err := PushRuns(t.Context(), run, slug, start.Add(time.Duration(sec)*time.Second))
		if err == nil || list != nil || calls != 2 || strings.Contains(err.Error(), "private") {
			t.Fatalf("refusal: list=%v error=%v calls=%d", list, err, calls)
		}
	}
	at := start.Add(600 * time.Second)
	if list, err := PushRuns(t.Context(), run, slug, at); err != nil || len(list) != 0 || calls != 3 {
		t.Fatalf("after reset: list=%v error=%v calls=%d", list, err, calls)
	}
	r, err := openRepo(slug, at)
	if err != nil {
		t.Fatal(err)
	}
	defer r.lock.Close()
	data, err := os.ReadFile(r.path)
	if err != nil || strings.Contains(string(data), `"1":`) || strings.Contains(string(data), "private") {
		t.Fatal("expired run or command text on disk")
	}
}

func TestRepoCache_ExhaustedPageStopsBeforeNextPage(t *testing.T) {
	isolate(t)
	n := 0
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		n++
		if n > 1 {
			t.Fatal("requested another page after the last allowed call")
		}
		return page(strings.Repeat("a", 40), more+fmt.Sprintf("X-RateLimit-Remaining: 0\r\nX-RateLimit-Reset: %d\r\n", start.Add(time.Hour).Unix()), 100), nil
	}
	h, at, _, err := Read(t.Context(), run, Source{Slug: "example/product"}, start, start.Add(-time.Hour))
	if n != 1 || err == nil || len(h.Commits) != 0 || !at.IsZero() {
		t.Fatalf("partial history published: %d %v %v", len(h.Commits), at, err)
	}
}
