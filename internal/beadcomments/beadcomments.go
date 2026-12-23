// Package beadcomments reads every bead's comments with one bd program, bd
// --readonly export, so what it costs does not grow with the beads. Window
// 1's bead poll, initech progress and app-serve read comments only here.
//
// An answer is judged against the bd list taken BEFORE it: a bead with fewer
// comments than the list counted was not read (All.Of), and is never taken
// for a bead with none. When the one read fails there is no second command.
package beadcomments

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/progress"
)

const (
	// ReadBudget bounds one read. An export of a large rig in bd's embedded
	// mode takes a few seconds.
	ReadBudget = 30 * time.Second
	// MaxOutput bounds what one read may print.
	MaxOutput = 64 << 20
)

// Args is the one bd command: every regular bead with its comments, a JSON
// object per line, on stdout. It takes no bead id and works in bd's server
// and embedded modes.
var Args = []string{"--readonly", "export"}

// All is one answer: each exported bead's comments, in bd's order.
type All map[string][]progress.Comment

// Of is bead id's comments when the list before the read counted count of
// them; ok is false when the answer holds fewer, so the bead was not read.
func (a All) Of(id string, count int) (cs []progress.Comment, ok bool) {
	if cs = a[id]; a == nil || len(cs) < count {
		return nil, false
	}
	return cs, true
}

// boundedRunner is a Runner that can bound a command's time and output and
// keep its stderr apart; exec.DefaultRunner is one.
type boundedRunner interface {
	OutputInDir(ctx context.Context, dir string, maxBytes int, name string, args ...string) (string, error)
}

// Read exports the comments of every bead of the rig at dir, within
// ReadBudget and MaxOutput. An export that fails, runs over or holds a line
// it cannot read is an error and no answer, never part of one.
func Read(ctx context.Context, r iexec.Runner, dir string) (All, error) {
	ctx, cancel := context.WithTimeout(ctx, ReadBudget)
	defer cancel()
	var out string
	var err error
	if br, ok := r.(boundedRunner); ok {
		out, err = br.OutputInDir(ctx, dir, MaxOutput, "bd", Args...)
	} else {
		out, err = r.RunInDir(dir, "bd", Args...)
	}
	if err != nil {
		return nil, err
	}
	return parse(out)
}

// parse reads an export's lines. A record that is not a bead (it has no id)
// is passed over.
func parse(out string) (All, error) {
	all := All{}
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
				all[b.ID] = b.Comments
			}
		}
		if err != nil {
			return all, nil // the end of the string: nothing else ends it
		}
	}
}
