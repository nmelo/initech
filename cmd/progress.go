package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nmelo/initech/internal/beadcomments"
	"github.com/nmelo/initech/internal/config"
	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/lifecycle"
	"github.com/nmelo/initech/internal/progress"
	"github.com/nmelo/initech/internal/repocache"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var (
	progressHours int
	progressJSON  bool
	// progressStuckAfter is --stuck-after: empty means the rig's yaml value.
	progressStuckAfter string
)

var progressCmd = &cobra.Command{
	Use:   "progress [<prefix>]",
	Short: "Show how an effort is moving: beads in flight, closes, the critical path, what quiet beads wait on",
	Long: `initech progress reads bd, main's commits and the agents' panes and prints,
for the beads whose id starts with <prefix> (an epic's children such as
ini-wra., or a molecule), or for the whole rig without one:

  a table of the beads past open and not closed: stage, owner, acceptance
  items proven (AC n/m, from "AC <n> proven" comments), commits on main in
  the window that name the bead, and the last move (a status change, a
  comment or a commit) and who made it;
  closed of total, split into beads an engineer worked and writing or
  review only, with the stuck beads (in the rig's working chain, no move for
  the stuck-after value, owner pane idle, waiting or pending), named, and the
  blocked ones (blocked, or waiting on Nelson, which reads "blocked (Nelson)");
  beads per stage; the closes in the window; the critical path (open beads
  with the most dependents); the engineers on it;
  for every bead with no move for that value, what it waits on: "working,
  unrecorded" when its owner's pane is running or background, waiting on
  the thing its last comment names, else stalled.

The stuck-after value is --stuck-after, else beads.stuck_after in initech.yaml,
else one hour; the header and the JSON name the value in effect.

With --json it prints the same report as one JSON object instead of the
table: the rows, the effort counts, the closes in the window, the critical
path, the engineers, the quiet beads and their waits, and the notes.

A deferred bead is left out of every row and count. With no bead past open
and not closed the table is the line "no bead in flight".

It is read-only and never prints a finish time, an estimate or an actual.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runProgress,
}

func init() {
	progressCmd.Flags().IntVar(&progressHours, "hours", 6, "the window, in hours, for commits and closes")
	progressCmd.Flags().BoolVar(&progressJSON, "json", false, "print the report as one JSON object instead of the table")
	progressCmd.Flags().StringVar(&progressStuckAfter, "stuck-after", "", "how long a bead may sit before it reads stuck, for this run (a duration such as 20m; default the rig's beads.stuck_after, else 1h)")
	rootCmd.AddCommand(progressCmd)
}

// Seams for tests: the runner every read goes through, and the clock.
var (
	progressRunner iexec.Runner = &iexec.DefaultRunner{}
	progressNow                 = time.Now
)

// progressExitError is a failure that ends initech progress with exit 1
// and one line.
type progressExitError struct{ msg string }

func (e *progressExitError) Error() string { return e.msg }
func (e *progressExitError) ExitCode() int { return 1 }

// contextRunner is a Runner that can bound a command; DefaultRunner is one.
type contextRunner interface {
	RunContext(ctx context.Context, name string, args ...string) (string, error)
}

func runProgress(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	if progressHours <= 0 {
		return fmt.Errorf("--hours must be at least 1")
	}
	prefix := ""
	if len(args) == 1 {
		prefix = args[0]
	}
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	cfgPath, err := config.Discover(wd)
	if err != nil {
		return fmt.Errorf("no initech.yaml found. Run 'initech init' first")
	}
	p, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	after := p.Beads.Value()
	if progressStuckAfter != "" {
		after, err = config.ParseStuckAfter(progressStuckAfter)
		if err != nil {
			return fmt.Errorf("--stuck-after: %w", err)
		}
	}
	out := cmd.OutOrStdout()
	rep, err := progressReport(progressRunner, p, prefix, progressHours, after, progressNow().UTC())
	if err != nil {
		return err
	}
	if progressJSON {
		data, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(data))
		return err
	}
	if rep.Total == 0 {
		if prefix == "" {
			fmt.Fprintf(out, "no beads in %s\n", p.Name)
		} else {
			fmt.Fprintf(out, "no beads with prefix %s in %s\n", prefix, p.Name)
		}
		return nil
	}
	fmt.Fprint(out, progress.RenderReport(rep))
	return nil
}

// progressReport reads bd, main's commits and the panes for p through r and
// builds the report for the beads whose id starts with prefix, counting stuck
// after after. A rig with no such bead is a report with Total 0. initech
// app-serve calls it too, with the rig's yaml value.
func progressReport(r iexec.Runner, p *config.Project, prefix string, hours int, after time.Duration, now time.Time) (progress.Report, error) {
	rd, err := readProgress(r, p, &beadcomments.Reader{Runner: r, Dir: p.Root})
	if err != nil {
		return progress.Report{}, err
	}
	return rd.report(prefix, hours, after, now), nil
}

// progressRead is what reports need from bd, read once for any number of
// them: every bead at once; the rig's working chain and every bead's comments
// when the first report needs them. Three bd starts at most, whatever the
// number of beads or reports (ini-s4uv), and a fourth where bd refuses SQL.
type progressRead struct {
	r        iexec.Runner
	p        *config.Project
	all      []progress.Bead
	chain    func() ([]string, []string) // the working chain, and its read's notes
	comments func() beadcomments.All
}

// readProgress lists the rig's beads; comments is the rig's reader, kept by a
// caller that reads the rig again.
func readProgress(r iexec.Runner, p *config.Project, comments *beadcomments.Reader) (*progressRead, error) {
	rd := &progressRead{r: r, p: p}
	raw, err := r.RunInDir(p.Root, "bd", "list", "--all", "--limit", "0", "--json")
	if err == nil {
		err = json.Unmarshal([]byte(raw), &rd.all)
	}
	if err != nil {
		return nil, &progressExitError{fmt.Sprintf("bd unreachable: %s", firstLine(err.Error()))}
	}
	rd.chain = sync.OnceValues(func() ([]string, []string) {
		var notes []string
		chain := progressWorkingChain(r, p.Root, &notes)
		return chain, notes
	})
	rd.comments = sync.OnceValue(func() beadcomments.All {
		var needs []beadcomments.Need
		for _, b := range rd.all {
			if b.Status != "open" { // a report has no use for an open bead's
				needs = append(needs, beadcomments.Need{ID: b.ID, Count: b.CommentCount, Closed: b.Status == "closed"})
			}
		}
		all, _ := comments.Rig(context.Background(), needs) // after a failure every bead reads as not read
		return all
	})
	return rd, nil
}

// report builds one report from what was read.
func (rd *progressRead) report(prefix string, hours int, after time.Duration, now time.Time) progress.Report {
	r, p := rd.r, rd.p
	chain, notes := rd.chain()
	in := progress.Input{Rig: p.Name, Prefix: prefix, Hours: hours, Now: now, Notes: slices.Clone(notes)}
	in.Rule = progress.NewRule(after, chain)
	in.Rule.IdleAfter = p.Beads.IdleValue()
	for _, b := range rd.all {
		if strings.HasPrefix(b.ID, prefix) {
			in.Beads = append(in.Beads, b)
		}
	}
	if len(in.Beads) == 0 {
		return progress.Build(in)
	}

	in.Comments = rd.commentsOf(in.Beads, &in.Notes)
	for i := range in.Beads {
		// A waiting bead's stated wait is in its comments (WAIT: ...).
		in.Beads[i].WaitComments = in.Comments[in.Beads[i].ID]
	}
	since := now.Add(-time.Duration(hours) * time.Hour)
	in.Commits, in.CommitsKnown = progressCommits(r, p, now, since, &in.Notes)
	if world := newProgressWorld(r, p, now, &in.Notes); world != nil {
		in.Beads = progress.JudgeAll(in.Beads, now, world)
	} else {
		in.Beads = progress.JudgeAll(in.Beads, now, nil)
	}
	var idle map[string]time.Duration
	in.Panes, idle, in.PanesKnown = progressPanes(p)
	for i, b := range in.Beads {
		in.Beads[i].OwnerIdle = idle[b.Assignee]
	}
	if !in.PanesKnown {
		in.Notes = append(in.Notes, "owner panes not read (no initech answering): no quiet bead reads working")
	}
	return progress.Build(in)
}

// progressWorkingChain is the rig's working chain, from its own bd config.
// When it cannot be read, only in_progress can read stuck, and the report says so.
func progressWorkingChain(r iexec.Runner, root string, notes *[]string) []string {
	raw, err := r.RunInDir(root, "bd", "config", "get", "status.custom")
	if err != nil {
		*notes = append(*notes, "bd status.custom not read: only in_progress beads can read stuck")
		return lifecycle.Parse("").Working()
	}
	return lifecycle.Parse(strings.TrimSpace(raw)).Working()
}

// commentsOf is the comments of every bead the report uses (those past open,
// and the closed ones for the engineer split). A bead that was not read is
// counted in the note.
func (rd *progressRead) commentsOf(beads []progress.Bead, notes *[]string) map[string][]progress.Comment {
	out := make(map[string][]progress.Comment, len(beads))
	failed := 0
	for _, b := range beads {
		if b.Status == "open" {
			continue
		}
		cs, ok := rd.comments()[b.ID]
		if !ok {
			failed++
			continue
		}
		out[b.ID] = cs
	}
	if failed > 0 {
		*notes = append(*notes, fmt.Sprintf("comments not read for %d bead(s); their last move and AC count may be short", failed))
	}
	return out
}

// progressCommits filters the shared history to the report's own window.
func progressCommits(r iexec.Runner, p *config.Project, now, since time.Time, notes *[]string) (commits []progress.Commit, known bool) {
	if len(p.Repos) == 0 {
		return nil, false
	}
	run := func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if cr, ok := r.(contextRunner); ok {
			out, err := cr.RunContext(ctx, name, args...)
			return []byte(out), err
		}
		out, err := r.Run(name, args...)
		return []byte(out), err
	}
	product, ok := p.ProductRepoDir()
	if !ok {
		product = ""
	}
	src := repocache.LocalSources(p.Root, p.Roles, product)
	for _, repo := range p.Repos {
		src.Slug, src.URL = repoSlug(repo.URL), repo.URL
		if src.Slug == "" {
			*notes = append(*notes, "commits not read: cannot tell the GitHub owner/repo")
			continue
		}
		h, asOf, note, err := repocache.Read(context.Background(), run, src, now, since)
		switch {
		case err == repocache.ErrShortWindow:
			*notes = append(*notes, "commits not read for "+src.Slug+": older window not yet available")
			continue
		case err != nil && asOf.IsZero():
			*notes = append(*notes, "commits not read for "+src.Slug)
			continue
		case err != nil:
			*notes = append(*notes, src.Slug+": commits as of "+progress.CommitTime(asOf))
		case note != "":
			*notes = append(*notes, note)
		}
		known = true
		for _, c := range h.Commits {
			if !c.When.Before(since.Truncate(time.Second)) {
				commits = append(commits, c)
			}
		}
	}
	return commits, known
}

// repoSlug is "owner/repo" from a repos.url in any of the forms initech.yaml
// takes, "" when it has none.
func repoSlug(url string) string {
	u := strings.TrimSuffix(strings.TrimSpace(url), ".git")
	for _, pre := range []string{"https://", "http://", "ssh://"} {
		u = strings.TrimPrefix(u, pre)
	}
	u = strings.TrimPrefix(u, "git@")
	if i := strings.IndexAny(u, ":/"); i >= 0 {
		u = u[i+1:]
	} else {
		return ""
	}
	parts := strings.Split(strings.Trim(u, "/"), "/")
	if len(parts) < 2 {
		return ""
	}
	return strings.ToLower(parts[len(parts)-2] + "/" + parts[len(parts)-1])
}

// progressPanes is each role's pane activity from the running initech, and
// how long each idle one has been idle where the TUI said (idle_sec; absent
// is not known, so no entry); known is false when none answers. Panes on
// another machine are left out of both.
func progressPanes(p *config.Project) (map[string]string, map[string]time.Duration, bool) {
	sock := os.Getenv("INITECH_SOCKET")
	if sock == "" {
		sock = tui.SocketPath(p.Root, p.Name)
	}
	resp, err := ipcCallSocket(sock, tui.IPCRequest{Action: "list"})
	if err != nil || resp == nil || !resp.OK {
		return nil, nil, false
	}
	var panes []paneInfo
	if json.Unmarshal([]byte(resp.Data), &panes) != nil {
		return nil, nil, false
	}
	out := make(map[string]string, len(panes))
	idle := map[string]time.Duration{}
	for _, pi := range panes {
		if pi.Host != "" {
			continue
		}
		out[pi.Name] = pi.Activity
		if pi.IdleSec != nil {
			idle[pi.Name] = time.Duration(*pi.IdleSec) * time.Second
		}
	}
	return out, idle, true
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}
