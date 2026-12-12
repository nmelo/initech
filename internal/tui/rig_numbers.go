package tui

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nmelo/initech/internal/config"
	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/repocache"
	"github.com/nmelo/initech/internal/rignumbers"
)

// rigNumbersEvery is how often window 1 reads the repo and computes the rig's
// numbers. gh and git never run more often; status and the board read the
// cached result.
const rigNumbersEvery = time.Minute

// rigRun runs the repo reads (gh) for the rig numbers. A package variable so
// tests stand in for gh and count its calls.
var rigRun rignumbers.Runner = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	return iexec.ReadCommand(ctx, "", name, args...).Output()
}

// rigNumbersState is window 1's rig numbers: the last result, the crossing
// state of each threshold, and the once-a-minute gate.
type rigNumbersState struct {
	last time.Time   // main loop only: when the last gather started
	busy atomic.Bool // a gather is running; a second never starts beside it

	mu      sync.Mutex
	numbers *rignumbers.Numbers

	// The gather goroutine only; busy keeps it to one at a time.
	alarm  rignumbers.Alarm
	ghDown bool // the last repo read failed and was logged
}

// GatherRigRepo reads the rig's repo numbers into in. With product_repo set
// they are that clone's (its origin’s main and push runs); a
// product_repo that is not a clone reads them as unknown, never the first
// repo's. Without it they are the first repo's, by slug.
func GatherRigRepo(ctx context.Context, run rignumbers.Runner, p *config.Project, slug string, in *rignumbers.Input) error {
	src := repocache.Source{Slug: slug}
	if p != nil && p.ProductRepo != "" {
		dir, ok := p.ProductRepoDir()
		if !ok {
			in.HasRepo = true
			return fmt.Errorf("product_repo is not a git clone")
		}
		src = repocache.LocalSources(p.Root, p.Roles, dir)
		src.OriginDir = dir
	} else if p != nil && slug != "" && len(p.Repos) > 0 {
		src = repocache.LocalSources(p.Root, p.Roles, "")
		src.Slug, src.URL = slug, p.Repos[0].URL
	}
	return rignumbers.GatherRepo(ctx, run, src, in)
}

// rigSlug is the owner/repo of the rig's first repo, or "" when it has none
// on GitHub.
func rigSlug(p *config.Project) string {
	if p == nil || len(p.Repos) == 0 {
		return ""
	}
	slug, _ := rignumbers.Slug(p.Repos[0].URL)
	return slug
}

// rigInput is what the main loop knows now: the beads of the last answered
// poll (no bd call of its own) and the panes' states.
func (t *TUI) rigInput(now time.Time) rignumbers.Input {
	in := rignumbers.Input{Now: now, Panes: t.panePaceStates(), StaleAfter: t.staleWindow()}
	if t.paceAnswered {
		in.BeadsKnown = true
		for _, b := range t.paceBeads {
			in.Beads = append(in.Beads, rignumbers.Bead{
				ID: b.ID, Status: b.Status, Assignee: b.Assignee,
				CreatedAt: b.CreatedAt, ClosedAt: b.ClosedAt,
				LastMoved: t.paceBead(b, now).LastMoved(), Parent: b.Parent,
			})
		}
	}
	return in
}

// refreshRigNumbers runs from the main loop's tick. In window 1, at most once
// a minute and never beside a gather still running, it reads the repo on its
// own goroutine, computes the numbers, keeps them for status and the board,
// and sends super one line for each threshold crossed from inside to outside.
func (t *TUI) refreshRigNumbers(now time.Time) {
	if !t.isFleetAuthority() || t.project == nil {
		return
	}
	r := &t.rig
	if !r.last.IsZero() && now.Sub(r.last) < rigNumbersEvery {
		return
	}
	if !r.busy.CompareAndSwap(false, true) {
		return
	}
	r.last = now
	in := t.rigInput(now)
	slug := rigSlug(t.project)
	th := t.project.Numbers.Thresholds()
	t.safeGo(func() {
		defer r.busy.Store(false)
		err := GatherRigRepo(context.Background(), rigRun, t.project, slug, &in)
		if err != nil && !r.ghDown {
			LogWarn("rig-numbers", "unavailable repo numbers print as ?", "err", err)
		}
		r.ghDown = err != nil
		n := rignumbers.Compute(in)
		r.mu.Lock()
		r.numbers = &n
		r.mu.Unlock()
		for _, line := range r.alarm.Check(n, th) {
			t.sendInitechLine(line)
		}
	})
}

// RigNumbersSnapshot is window 1's last numbers, or nil before the first
// gather finishes. Safe from any goroutine.
func (t *TUI) RigNumbersSnapshot() *rignumbers.Numbers {
	t.rig.mu.Lock()
	defer t.rig.mu.Unlock()
	if t.rig.numbers == nil {
		return nil
	}
	n := *t.rig.numbers
	return &n
}

// rigRowPrefix starts the board's rig numbers row.
const rigRowPrefix = "rig: "

// boardRows are the board's rows under its columns: the effort rows, then
// the rig numbers as the last row once window 1 has them.
func (t *TUI) boardRows() []string {
	n := t.RigNumbersSnapshot()
	if n == nil {
		return t.paceRows
	}
	rows := make([]string, 0, len(t.paceRows)+1)
	rows = append(rows, t.paceRows...)
	line := rigRowPrefix + n.Line()
	if f := t.FleetSnapshot(); f != nil && f.Awake != nil {
		line += fmt.Sprintf(" · fleet %d awake", *f.Awake)
	}
	return append(rows, line)
}
