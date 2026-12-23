// Package beadcomments reads the comments of the beads a caller needs with one
// bd program, so what it costs does not grow with the beads. Window 1's bead
// poll, initech progress and app-serve read comments only here.
//
// On a rig whose bd runs a server it is one read-only SQL statement: every
// comment of the beads not closed, and for the closed ones, whose text nothing
// uses and which hold most of a large rig's comments, only who wrote on them,
// when last and how many times. bd refuses SQL in its embedded mode; only that
// refusal leads to bd export, which reads the whole rig, and it is remembered.
//
// An answer is judged against the bd list taken BEFORE it: a bead with fewer
// comments than the list counted was not read and is not in the answer, and is
// never taken for a bead with none. When the read fails there is no second
// command. The SQL names bd's comments table, which bd does not promise: if
// that changes the read fails, and says so.
package beadcomments

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/progress"
)

const (
	// ReadBudget bounds one read.
	ReadBudget = 30 * time.Second
	// MaxOutput bounds what one bd program of a read may print.
	MaxOutput = 64 << 20
)

// refusal is how bd says its embedded mode has no SQL.
const refusal = "not yet supported in embedded mode"

// validID is the shape of a bead id that may stand in a statement, the one
// internal/beadkind holds ids to: an id is store data. A bead whose id has
// another shape is not read.
var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Need is a bead whose comments a caller needs, as bd's list showed it.
type Need struct {
	ID     string
	Count  int  // comment_count
	Closed bool // its authors, newest times and count are enough
}

// All is an answer: the comments of each bead that was read, oldest first and
// by id within a second, as bd comments gives them. A bead that is not here
// was not read. A closed bead may have one comment for each author, the
// newest, without its text.
type All map[string][]progress.Comment

// Reader reads one rig's comments. It remembers that the rig's bd refuses SQL,
// so keep one for each rig. Safe for use from several goroutines.
type Reader struct {
	Runner iexec.Runner
	Dir    string // the rig's folder

	mu       sync.Mutex
	embedded bool
}

// Beads reads the beads in needs, and starts nothing for none.
func (r *Reader) Beads(ctx context.Context, needs []Need) (All, error) {
	return r.read(ctx, needs, false)
}

// Rig reads the beads in needs, which are most of the rig's: the closed ones
// are asked for as every bead not named, so the statement stays short.
func (r *Reader) Rig(ctx context.Context, needs []Need) (All, error) {
	return r.read(ctx, needs, true)
}

func (r *Reader) read(ctx context.Context, needs []Need, rest bool) (All, error) {
	if len(needs) == 0 {
		return All{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, ReadBudget)
	defer cancel()
	r.mu.Lock()
	embedded := r.embedded
	r.mu.Unlock()
	if !embedded {
		stmt := statement(needs, rest)
		if stmt == "" {
			return All{}, nil // no id that may be asked for
		}
		out, err := r.run(ctx, "--readonly", "sql", stmt, "--json")
		if err == nil {
			got, err := parseRows(out)
			return got.whole(needs), err
		}
		if !strings.Contains(err.Error(), refusal) {
			return nil, err
		}
		r.mu.Lock()
		r.embedded = true
		r.mu.Unlock()
	}
	out, err := r.run(ctx, "--readonly", "export")
	if err != nil {
		return nil, err
	}
	got, err := parseExport(out)
	return got.whole(needs), err
}

// boundedRunner is a Runner that can bound a command's time and output and
// keep its stderr apart; exec.DefaultRunner is one.
type boundedRunner interface {
	OutputInDir(ctx context.Context, dir string, maxBytes int, name string, args ...string) (string, error)
}

func (r *Reader) run(ctx context.Context, args ...string) (string, error) {
	if br, ok := r.Runner.(boundedRunner); ok {
		return br.OutputInDir(ctx, r.Dir, MaxOutput, "bd", args...)
	}
	return r.Runner.RunInDir(r.Dir, "bd", args...)
}

// statement is the one SELECT for needs, or "" when none has an id that may
// stand in it. The two parts are a UNION and the ids plain IN lists on
// purpose: a CASE over an IN list in one SELECT ran for 25 s on a large rig.
func statement(needs []Need, rest bool) string {
	var text, closed []string
	for _, n := range needs {
		switch {
		case !validID.MatchString(n.ID):
		case n.Closed:
			closed = append(closed, "'"+n.ID+"'")
		default:
			text = append(text, "'"+n.ID+"'")
		}
	}
	var parts []string
	if len(text) > 0 {
		parts = append(parts, "select issue_id, id, author, text, created_at, 1 as n from comments where issue_id in ("+strings.Join(text, ",")+")")
	}
	if len(closed) > 0 {
		where := " where issue_id in (" + strings.Join(closed, ",") + ")"
		if rest && len(text) == 0 {
			where = ""
		} else if rest {
			where = " where issue_id not in (" + strings.Join(text, ",") + ")"
		}
		parts = append(parts, "select issue_id, '' as id, author, '' as text, max(created_at) as created_at, count(*) as n from comments"+where+" group by issue_id, author")
	}
	return strings.Join(parts, " union all ")
}

// read is what an answer holds of one bead: comments, and how many the bead
// has in all.
type read struct {
	cs []progress.Comment
	n  int
}

type reads map[string]read

// whole keeps the beads of needs that got holds every counted comment of. An
// id that could not be asked for is not kept: nothing it has here was asked
// for as it was needed.
func (got reads) whole(needs []Need) All {
	if got == nil {
		return nil
	}
	all := make(All, len(needs))
	for _, n := range needs {
		if b := got[n.ID]; b.n >= n.Count && validID.MatchString(n.ID) {
			all[n.ID] = b.cs
		}
	}
	return all
}

// row is one row of the statement's answer: a comment, or an author's newest
// time on a closed bead and how many comments it stands for.
type row struct {
	Bead string `json:"issue_id"`
	ID   string `json:"id"`
	N    int    `json:"n"`
	progress.Comment
}

// parseRows reads the statement's answer, one JSON array.
func parseRows(out string) (reads, error) {
	var rows []row
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, fmt.Errorf("bd sql: the answer is not a list of comments: %w", err)
	}
	slices.SortStableFunc(rows, func(a, b row) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	got := reads{}
	for _, c := range rows {
		b := got[c.Bead]
		b.cs, b.n = append(b.cs, c.Comment), b.n+c.N
		got[c.Bead] = b
	}
	return got, nil
}

// parseExport reads an export's lines, a JSON object each. A record that is
// not a bead (it has no id) is passed over.
func parseExport(out string) (reads, error) {
	got := reads{}
	in := bufio.NewReader(strings.NewReader(out))
	for n := 1; ; n++ {
		line, err := in.ReadString('\n')
		if strings.TrimSpace(line) != "" {
			var b struct {
				ID       string             `json:"id"`
				Comments []progress.Comment `json:"comments"`
			}
			if jerr := json.Unmarshal([]byte(line), &b); jerr != nil {
				return nil, fmt.Errorf("bd export: line %d is not a bead: %w", n, jerr)
			}
			if b.ID != "" {
				got[b.ID] = read{cs: b.Comments, n: len(b.Comments)}
			}
		}
		if err != nil {
			return got, nil // the end of the string: nothing else ends it
		}
	}
}
