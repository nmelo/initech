package beadcomments

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	iexec "github.com/nmelo/initech/internal/exec"
)

type fakeRunner struct {
	out   string
	err   error
	calls []string
}

func (f *fakeRunner) Run(name string, args ...string) (string, error) {
	return f.RunInDir("", name, args...)
}

func (f *fakeRunner) RunInDir(dir, name string, args ...string) (string, error) {
	f.calls = append(f.calls, dir+"|"+name+" "+strings.Join(args, " "))
	return f.out, f.err
}

const twoBeads = `{"_type":"issue","id":"x-1","comments":[{"id":"1","author":"eng1","text":"line\nbreak \"q\" it's \ud83d\udea7","created_at":"2026-12-01T10:00:00Z"},{"id":"0","author":"qa2","text":"same second","created_at":"2026-12-01T10:00:00Z"}]}
{"_type":"issue","id":"x-2"}
{"_type":"memory","key":"k","value":"v"}
`

func TestRead_OneExportHoldsEveryBeadsCommentsInOrder(t *testing.T) {
	f := &fakeRunner{out: twoBeads}
	all, err := Read(context.Background(), f, "/rig")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls, []string{"/rig|bd --readonly export"}) {
		t.Errorf("calls %q, want one read-only export in the rig's folder", f.calls)
	}
	cs, ok := all.Of("x-1", 2)
	if !ok || len(cs) != 2 || cs[0].Author != "eng1" || cs[0].Text != "line\nbreak \"q\" it's \U0001F6A7" || cs[1].Text != "same second" ||
		!cs[0].CreatedAt.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("x-1 reads %+v, %v", cs, ok)
	}
	if len(all) != 2 {
		t.Errorf("%d beads read, want 2: a record with no id is not a bead", len(all))
	}
}

// The list taken before the export decides: fewer comments than it counted is
// not read, more is (a comment came between the two), none of none is none.
func TestOf_ShortOfTheListsCountIsNotReadNeverNoComments(t *testing.T) {
	all, err := Read(context.Background(), &fakeRunner{out: twoBeads}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id    string
		count int
		n     int
		ok    bool
	}{{"x-1", 2, 2, true}, {"x-1", 1, 2, true}, {"x-1", 3, 0, false}, {"x-2", 0, 0, true}, {"x-2", 1, 0, false}, {"gone", 0, 0, true}, {"gone", 4, 0, false}} {
		if cs, ok := all.Of(c.id, c.count); ok != c.ok || len(cs) != c.n {
			t.Errorf("%s with %d counted: %d comments, read %v; want %d, %v", c.id, c.count, len(cs), ok, c.n, c.ok)
		}
	}
	if _, ok := All(nil).Of("x-1", 0); ok {
		t.Error("a failed read says a bead has no comments")
	}
}

func TestRead_AFailedOrCutOffExportIsNoAnswer(t *testing.T) {
	for name, f := range map[string]*fakeRunner{
		"failed":           {err: errors.New("database is locked"), out: twoBeads},
		"out of time":      {err: context.DeadlineExceeded},
		"cut off mid-line": {out: twoBeads[:len(twoBeads)-20]},
		"an error object":  {out: "{\n  \"error\": \"x\"\n}\n"},
	} {
		if all, err := Read(context.Background(), f, ""); err == nil || all != nil {
			t.Errorf("%s: %v, %v, want an error and no answer", name, all, err)
		}
		if len(f.calls) != 1 {
			t.Errorf("%s: %d commands %q, want no second one", name, len(f.calls), f.calls)
		}
	}
}

// Feed it nothing: a rig with no beads.
func TestRead_AnEmptyExportIsAnAnswer(t *testing.T) {
	all, err := Read(context.Background(), &fakeRunner{}, "")
	if err != nil || all == nil || len(all) != 0 {
		t.Errorf("%v, %v, want an empty answer", all, err)
	}
}

// bounds is a runner that can bound a command: it records how it was asked.
type bounds struct {
	iexec.Runner // nil: the unbounded run is never used
	left         time.Duration
	max          int
	call         string
}

func (b *bounds) OutputInDir(ctx context.Context, dir string, maxBytes int, name string, args ...string) (string, error) {
	end, _ := ctx.Deadline()
	b.left, b.max, b.call = time.Until(end), maxBytes, dir+": "+name+" "+strings.Join(args, " ")
	return `{"id":"a","comments":[]}` + "\n", nil
}

// The one command is read only and bounded in time and size, by the runner
// that keeps stderr apart when it is given one.
func TestRead_IsBoundedAndReadOnly(t *testing.T) {
	b := &bounds{}
	if _, err := Read(context.Background(), b, "/rig"); err != nil {
		t.Fatal(err)
	}
	if b.call != "/rig: bd --readonly export" || b.max != MaxOutput || b.left <= 0 || b.left > ReadBudget {
		t.Errorf("asked %q, at most %d bytes, %v left; want bd --readonly export, %d and up to %v", b.call, b.max, b.left, MaxOutput, ReadBudget)
	}
}
