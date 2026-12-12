package repocache

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Start the second reader inside the first reader's gh call. Its lock probe
// makes a missing lock observable even if the scheduler serializes the reads.
func TestRepoCache_TwoProcessesOneQuestion(t *testing.T) {
	src := Source{Slug: "example/project"}
	ask := func(run Runner) {
		h, _, _, err := Read(t.Context(), run, src, start, start.Add(-time.Hour))
		if err != nil || len(h.Commits) != 1 {
			t.Fatalf("reader: %+v %v", h, err)
		}
	}
	if os.Getenv("SECOND_REPO_READER") == "yes" {
		root, err := os.UserCacheDir()
		if err != nil {
			t.Fatal(err)
		}
		paths, _ := filepath.Glob(filepath.Join(root, "initech", "repo", "*.lock"))
		if len(paths) != 1 {
			t.Fatal("no lock")
		}
		f, err := os.OpenFile(paths[0], os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := exclusive(f, false); !errors.Is(err, errBusy) {
			t.Fatalf("first reader lacks exclusive lock: %v", err)
		}
		fmt.Println("ready")
		ask(func(context.Context, string, ...string) ([]byte, error) {
			t.Fatal("duplicate question")
			return nil, nil
		})
		return
	}
	isolate(t)
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRepoCache_TwoProcessesOneQuestion$")
	child.Env = append(os.Environ(), "SECOND_REPO_READER=yes")
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(out)
	ask(func(context.Context, string, ...string) ([]byte, error) {
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		if !scanner.Scan() || scanner.Text() != "ready" {
			t.Errorf("child failed lock probe: %s", scanner.Text())
		}
		return page(strings.Repeat("a", 40), "", 1), nil
	})
	for scanner.Scan() {
		t.Log(scanner.Text())
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
}
