package beadcomments

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	iexec "github.com/nmelo/initech/internal/exec"
)

// fakeBd answers sql and export, and records each start.
type fakeBd struct {
	sql, export       string
	sqlErr, exportErr error
	calls             []string
	left              time.Duration // of the time bound, at the last start
	max               int
}

func (f *fakeBd) Run(string, ...string) (string, error) { return "", errors.New("not in a folder") }

func (f *fakeBd) RunInDir(string, string, ...string) (string, error) {
	return "", errors.New("run without its bounds")
}

func (f *fakeBd) OutputInDir(ctx context.Context, dir string, maxBytes int, name string, args ...string) (string, error) {
	end, _ := ctx.Deadline()
	f.left, f.max = time.Until(end), maxBytes
	f.calls = append(f.calls, dir+"|"+name+" "+strings.Join(args, " "))
	if slices.Contains(args, "sql") {
		return f.sql, f.sqlErr
	}
	return f.export, f.exportErr
}

var errRefused = errors.New("bd --readonly sql: exit status 1\nError: 'bd sql' is not yet supported in embedded mode")

const (
	selectText   = "select issue_id, id, author, text, created_at, 1 as n from comments where issue_id in "
	selectClosed = "select issue_id, '' as id, author, '' as text, max(created_at) as created_at, count(*) as n from comments"
	byAuthor     = " group by issue_id, author"
)

// The one statement: whole comments of the beads not closed, a row an author
// for the closed ones, plain IN lists joined by UNION ALL.
func TestStatement_TextForTheUnfinishedAndAuthorsForTheClosed(t *testing.T) {
	a, b, c, d := Need{ID: "x-a"}, Need{ID: "x-b.1"}, Need{ID: "x-c", Closed: true}, Need{ID: "x-d", Closed: true}
	for _, tc := range []struct {
		name  string
		needs []Need
		rest  bool
		want  string
	}{
		{"unfinished", []Need{a, b}, false, selectText + "('x-a','x-b.1')"},
		{"closed", []Need{c, d}, false, selectClosed + " where issue_id in ('x-c','x-d')" + byAuthor},
		{"both", []Need{c, a}, false, selectText + "('x-a') union all " + selectClosed + " where issue_id in ('x-c')" + byAuthor},
		{"a rig", []Need{c, a, d}, true, selectText + "('x-a') union all " + selectClosed + " where issue_id not in ('x-a')" + byAuthor},
		{"a rig all closed", []Need{c, d}, true, selectClosed + byAuthor},
		{"a rig none closed", []Need{a}, true, selectText + "('x-a')"},
	} {
		if got := statement(tc.needs, tc.rest); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

// An id is store data: one that is not an id's shape never stands in a
// statement, and its bead is not read, also when it was swept up with the rest.
func TestRead_AnIDOfAnotherShapeIsNotAskedForAndNotRead(t *testing.T) {
	bad := "x') or 1=1 -- "
	f := &fakeBd{sql: fmt.Sprintf(`[{"issue_id":"x-a","id":"1","n":1},{"issue_id":%q,"id":"","n":1}]`, bad)}
	needs := []Need{{ID: "x-a", Count: 1}, {ID: bad, Count: 1}, {ID: "x-c", Closed: true}}
	all, err := (&Reader{Runner: f}).Rig(context.Background(), needs)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := all[bad]; ok || len(all["x-a"]) != 1 {
		t.Errorf("read %v, want x-a and not the other", all)
	}
	if strings.Contains(f.calls[0], "1=1") {
		t.Errorf("the id is in the statement: %s", f.calls[0])
	}
	f.calls = nil
	if all, err := (&Reader{Runner: f}).Beads(context.Background(), needs[1:2]); err != nil || len(all) != 0 || len(f.calls) != 0 {
		t.Errorf("only that id: %v, %v, starts %q; want no answer and no start", all, err, f.calls)
	}
}

// bd's ids are random, so its order is by time, then id within a second.
func TestRead_CommentsAreInTimeOrderThenByID(t *testing.T) {
	f := &fakeBd{sql: `[{"issue_id":"x","id":"a","author":"3rd","text":"","created_at":"2026-12-01T10:00:02Z","n":1},
{"issue_id":"y","id":"0","author":"other","text":"","created_at":"2026-12-01T10:00:01Z","n":1},
{"issue_id":"x","id":"c","author":"2nd","text":"line\nbreak \"q\" it's \ud83d\udea7","created_at":"2026-12-01T10:00:00Z","n":1},
{"issue_id":"x","id":"b","author":"1st","text":"","created_at":"2026-12-01T10:00:00Z","n":1}]`}
	all, err := (&Reader{Runner: f, Dir: "/rig"}).Beads(context.Background(), []Need{{ID: "x", Count: 3}, {ID: "y", Count: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range all["x"] {
		got = append(got, c.Author)
	}
	if strings.Join(got, " ") != "1st 2nd 3rd" {
		t.Errorf("order %v, want by time, then id", got)
	}
	if c := all["x"][1]; c.Text != "line\nbreak \"q\" it's \U0001F6A7" || !c.CreatedAt.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("the comment reads %+v", c)
	}
}

// The list before the read decides, bead by bead: fewer comments than it
// counted is not read, more is (one came between the two), none of none is
// none. A closed bead's rows count for the comments they stand for.
func TestRead_ShortOfTheListsCountIsNotReadNeverNoComments(t *testing.T) {
	needs := []Need{{ID: "short", Count: 2}, {ID: "absent", Count: 1}, {ID: "none"}, {ID: "more", Count: 1},
		{ID: "old", Count: 7, Closed: true}, {ID: "oldshort", Count: 8, Closed: true}}
	sql := &fakeBd{sql: `[{"issue_id":"short","id":"1","n":1},{"issue_id":"more","id":"1","n":1},{"issue_id":"more","id":"2","n":1},
{"issue_id":"old","id":"","author":"eng1","n":5},{"issue_id":"old","id":"","author":"qa1","n":2},{"issue_id":"oldshort","id":"","n":7}]`}
	export := &fakeBd{sqlErr: errRefused, export: `{"id":"short","comments":[{}]}` + "\n" + `{"id":"none"}` + "\n" + `{"id":"more","comments":[{},{}]}` + "\n" +
		`{"id":"old","comments":[{},{},{},{},{},{},{}]}` + "\n" + `{"id":"oldshort","comments":[{}]}` + "\n" + `{"_type":"memory","key":"k"}`}
	for name, f := range map[string]*fakeBd{"sql": sql, "export": export} {
		all, err := (&Reader{Runner: f}).Beads(context.Background(), needs)
		if err != nil {
			t.Fatal(err)
		}
		for id, want := range map[string]bool{"short": false, "absent": false, "none": true, "more": true, "old": true, "oldshort": false} {
			if _, ok := all[id]; ok != want {
				t.Errorf("%s: %s read %v, want %v", name, id, ok, want)
			}
		}
	}
}

// Only bd's refusal of SQL leads to the export, and only once a rig.
func TestRead_ARefusalOfSQLIsRememberedForTheRig(t *testing.T) {
	f := &fakeBd{sqlErr: errRefused, export: `{"id":"x","comments":[{}]}`}
	r := &Reader{Runner: f, Dir: "/rig"}
	for range 3 {
		if all, err := r.Beads(context.Background(), []Need{{ID: "x", Count: 1}}); err != nil || len(all["x"]) != 1 {
			t.Fatalf("%v, %v", all, err)
		}
	}
	var kinds []string
	for _, c := range f.calls {
		kinds = append(kinds, strings.Fields(c)[2])
	}
	if strings.Join(kinds, " ") != "sql export export export" {
		t.Errorf("starts %v, want one refused sql, then exports", kinds)
	}
}

// A read that fails, runs out of time, is over the cap, is cut off or is not
// what was asked for is no answer, from one start, by either way.
func TestRead_AFailureIsNoAnswerAndNoSecondCommand(t *testing.T) {
	needs := []Need{{ID: "x"}}
	for name, f := range map[string]*fakeBd{
		"locked":        {sqlErr: errors.New("exit status 1: database is locked")},
		"wrong column":  {sqlErr: errors.New(`exit status 1: column "text" could not be found in any table in scope`)},
		"slow":          {sqlErr: context.DeadlineExceeded},
		"over the cap":  {sqlErr: iexec.ErrTooMuchOutput},
		"cut off":       {sql: `[{"issue_id":"x","id":"1","text":"cut`},
		"empty":         {sql: ""},
		"another shape": {sql: `{"error":"no"}`},
	} {
		if all, err := (&Reader{Runner: f}).Beads(context.Background(), needs); err == nil || all != nil || len(f.calls) != 1 {
			t.Errorf("sql %s: %v, %v, %d starts; want an error, no answer, one start", name, all, err, len(f.calls))
		}
	}
	for name, f := range map[string]*fakeBd{
		"locked":  {exportErr: errors.New("database is locked")},
		"cut off": {export: `{"id":"x","comments":[]}` + "\n" + `{"id":"y","comm`},
	} {
		r := &Reader{Runner: f, embedded: true}
		if all, err := r.Beads(context.Background(), needs); err == nil || all != nil || len(f.calls) != 1 {
			t.Errorf("export %s: %v, %v, %d starts; want an error, no answer, one start", name, all, err, len(f.calls))
		}
	}
}

// Both ways are read only and bounded; nothing asked for starts nothing.
func TestRead_IsBoundedAndReadOnly(t *testing.T) {
	f := &fakeBd{sql: "[]"}
	r := &Reader{Runner: f, Dir: "/rig"}
	for _, embedded := range []bool{false, true} {
		r.embedded, f.calls = embedded, nil
		if _, err := r.Beads(context.Background(), []Need{{ID: "x"}}); err != nil {
			t.Fatal(err)
		}
		if len(f.calls) != 1 || !strings.HasPrefix(f.calls[0], "/rig|bd --readonly ") || f.max != MaxOutput || f.left <= 0 || f.left > ReadBudget {
			t.Errorf("asked %q, at most %d bytes, %v left; want one read-only bd, %d and up to %v", f.calls, f.max, f.left, MaxOutput, ReadBudget)
		}
	}
	f.calls = nil
	if all, err := r.Rig(context.Background(), nil); err != nil || all == nil || len(f.calls) != 0 {
		t.Errorf("no beads: %v, %v, starts %q", all, err, f.calls)
	}
}
