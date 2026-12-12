package rignumbers

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/progress"
	"github.com/nmelo/initech/internal/repocache"
)

// ReadBudget bounds each read of the repo, so a hung gh never holds a caller.
const ReadBudget = repocache.ReadBudget

// Runner runs one command and returns its standard output. Callers pass the real
// one (exec.CommandContext) or a fake in tests.
type Runner = repocache.Runner

// slugRe reads owner/repo from a GitHub URL, https or ssh.
var slugRe = regexp.MustCompile(`github\.com[:/]([^/\s]+)/([^/\s]+?)(?:\.git)?/?$`)

// Slug returns the owner/repo of a GitHub URL, or false for anything else.
func Slug(url string) (string, bool) {
	m := slugRe.FindStringSubmatch(strings.TrimSpace(url))
	if m == nil {
		return "", false
	}
	return m[1] + "/" + m[2], true
}

// GatherRepo shares main history with progress, but uses only the latest
// 100 commits for landing depth and merges. The product clone's origin takes
// precedence over the first configured repository. A failed read leaves that
// number unknown, so stale data cannot trigger an alarm.
func GatherRepo(ctx context.Context, run Runner, src repocache.Source, in *Input) error {
	in.HasRepo = src.OriginDir != "" || src.Slug != ""
	in.Commits, in.Runs = nil, nil
	in.CommitsKnown, in.RunsKnown = false, false
	if !in.HasRepo {
		return nil
	}
	if src.OriginDir != "" {
		cctx, cancel := context.WithTimeout(ctx, ReadBudget)
		out, err := run(cctx, "git", "-C", src.OriginDir, "remote", "get-url", "origin")
		cancel()
		if err != nil || len(out) == 0 {
			return fmt.Errorf("product repo: origin not read")
		}
		src.Slug, _ = Slug(string(out))
	}
	var errs []string
	h, _, note, err := repocache.Read(ctx, run, src, in.Now, in.Now.Add(-6*time.Hour))
	// A shorter time window still contains the most recent 100 commits.
	if err == repocache.ErrShortWindow && len(h.Commits) >= 100 {
		err = nil
	}
	if err != nil || note != "" {
		errs = append(errs, "commits not read")
	} else {
		for _, c := range h.Commits[:min(len(h.Commits), 100)] {
			in.Commits = append(in.Commits, Commit(c))
		}
		in.CommitsKnown = true
	}
	if src.Slug == "" {
		return fmt.Errorf("product repo: origin is not on GitHub")
	}
	runs, err := repocache.PushRuns(ctx, run, src.Slug, in.Now)
	if err != nil {
		errs = append(errs, "CI runs not read")
	} else {
		for _, r := range runs {
			in.Runs = append(in.Runs, Run(r))
		}
		in.RunsKnown = true
	}
	if len(errs) > 0 {
		return fmt.Errorf("repository: %s", strings.Join(errs, ", "))
	}
	return nil
}

// BeadJSON is one bead as bd list --json gives it, the fields the numbers read.
type BeadJSON struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	Assignee  string    `json:"assignee"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	ClosedAt  time.Time `json:"closed_at"`
	Parent    string    `json:"parent"`
}

// GatherBeads reads every bead with one bd list, for a caller that has no bead
// poll of its own. A bead's last move is bd's updated_at.
func GatherBeads(ctx context.Context, run Runner, in *Input) error {
	cctx, cancel := context.WithTimeout(ctx, ReadBudget)
	defer cancel()
	out, err := run(cctx, "bd", "list", "--all", "--limit", "0", "--json")
	if err != nil {
		return fmt.Errorf("bd: %w", err)
	}
	var raw []BeadJSON
	if err := json.Unmarshal(out, &raw); err != nil {
		return fmt.Errorf("bd: %w", err)
	}
	in.Beads = in.Beads[:0]
	for _, b := range raw {
		// The last move as the TUI's poll reads it (progress.Bead.LastMoved),
		// with nothing beyond updated_at known to a single read.
		moved := progress.Bead{UpdatedAt: b.UpdatedAt}.LastMoved()
		in.Beads = append(in.Beads, Bead{ID: b.ID, Status: b.Status, Assignee: b.Assignee, CreatedAt: b.CreatedAt, ClosedAt: b.ClosedAt, LastMoved: moved, Parent: b.Parent})
	}
	in.BeadsKnown = true
	return nil
}
