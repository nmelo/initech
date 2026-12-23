package exec

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
)

func TestOutputInDir_StdoutAloneInTheFolder(t *testing.T) {
	skipNoSh(t)
	dir := t.TempDir()
	r := &DefaultRunner{}
	out, err := r.OutputInDir(context.Background(), dir, 1<<20, "sh", "-c", "echo warning >&2; printf ' a\\n'; basename \"$PWD\"")
	if err != nil || !strings.HasPrefix(out, " a\n") || strings.Contains(out, "warning") {
		t.Errorf("%q, %v, want stdout as printed and no stderr", out, err)
	}
	if _, err = r.OutputInDir(context.Background(), dir, 1<<20, "sh", "-c", "exit 3", strings.Repeat("x", 5000)); err == nil || len(err.Error()) > 300 {
		t.Errorf("a long command's failure is %d bytes, want one log line", len(err.Error()))
	}
	if want := dir[strings.LastIndexByte(dir, '/')+1:]; !strings.HasSuffix(strings.TrimSpace(out), want) {
		t.Errorf("ran in %q, want %q", out, want)
	}
	if _, err = r.OutputInDir(context.Background(), dir, 1<<20, "sh", "-c", "echo why >&2; exit 3"); err == nil || !strings.Contains(err.Error(), "why") {
		t.Errorf("a failure reads %v, want its stderr", err)
	}
}

// A command that prints without end is stopped at the cap.
func TestOutputInDir_StopsAtTheCapAndWhenTheContextEnds(t *testing.T) {
	skipNoSh(t)
	r := &DefaultRunner{}
	if out, err := r.OutputInDir(context.Background(), "", 1000, "sh", "-c", "while :; do echo 0123456789; done"); !errors.Is(err, ErrTooMuchOutput) || out != "" {
		t.Errorf("%d bytes, %v, want none and the cap's error", len(out), err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.OutputInDir(ctx, "", 1000, "sh", "-c", "while :; do :; done"); err == nil {
		t.Error("a run whose context ended has no error")
	}
}

func skipNoSh(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("runs sh")
	}
}
