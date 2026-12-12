package repocache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/progress"
)

// Source identifies a repository and the local object stores a rig can read.
// Only Own, the invoking agent's src, may be fetched.
type Source struct {
	Slug, URL, Own string
	Clones         []string
	OriginDir      string // use this product clone’s origin instead of a URL
}

// LocalSources lists the role and product clones without assuming that any
// particular branch or remote-tracking ref in them is up to date.
func LocalSources(root string, roles []string, product string) Source {
	var src Source
	if product != "" {
		src.Clones = append(src.Clones, product)
	}
	for _, role := range roles {
		dir := filepath.Join(root, role, "src")
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			src.Clones = append(src.Clones, dir)
			if role == os.Getenv("INITECH_AGENT") {
				src.Own = dir
			}
		}
	}
	return src
}

// History holds at least the latest 100 commits (or all of a shorter
// history), plus everything in the requested time window.
type History struct {
	Commits      []progress.Commit
	Tip, ETag    string
	CloneWarning string `json:",omitempty"`
	Since        time.Time
}

var (
	objectID    = regexp.MustCompile("^[a-f0-9]{40}([a-f0-9]{24})?$")
	slugPattern = regexp.MustCompile("^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$")
	// ErrShortWindow indicates a request beyond the history on hand.
	ErrShortWindow = errors.New("older commits not read")
)

// Read returns the shared history and its last successful check. A nonzero
// time with an error means the previous answer is still available. A clone
// fallback carries its warning on every read until main is verified.
func Read(ctx context.Context, run Runner, src Source, now, since time.Time) (History, time.Time, string, error) {
	// A non-GitHub product has no shared GitHub key or API fallback.
	if src.Slug == "" && src.OriginDir != "" {
		tip := src.mainTip(ctx, run)
		if tip == "" {
			return History{}, time.Time{}, "", errUnavailable
		}
		cs, err := localLog(ctx, run, src.OriginDir, tip, since)
		if err != nil {
			return History{}, time.Time{}, "", errUnavailable
		}
		return History{Tip: tip, Commits: cs, Since: since}, now, "", nil
	}
	e, err := openRepo(src.Slug, now)
	if err != nil {
		return History{}, time.Time{}, "", err
	}
	defer e.lock.Close()
	since = since.UTC().Truncate(time.Second)
	err = e.update(&e.check, now, func() error {
		previous := e.Value
		tip := src.mainTip(ctx, run)
		if tip != "" && previous.Tip == tip && !since.Before(previous.Since) {
			return nil
		}
		own, warning := src.fetchOwn(ctx, run)
		if own && warning == "" && tip == "" {
			tip = "origin/main"
		}
		if tip != "" {
			for _, dir := range src.Clones {
				if tip == "origin/main" && dir != src.Own {
					continue
				}
				cs, err := localLog(ctx, run, dir, tip, since)
				if err == nil {
					if tip == "origin/main" {
						tip = ""
					}
					e.Value = History{Commits: cs, Tip: tip, Since: since}
					if len(cs) < 100 {
						e.Value.Since = time.Time{}
					}
					return nil
				}
			}
		}
		if own && warning != "" && tip == "" && (e.AsOf.IsZero() || previous.CloneWarning != "") {
			if cs, err := localLog(ctx, run, src.Own, "origin/main", since); err == nil {
				e.Value = History{Commits: cs, Since: since, CloneWarning: warning}
				return nil
			}
		}
		next, reset, err := remoteHistory(ctx, run, src.Slug, previous, now, since)
		if reset.After(e.Reset) {
			e.Reset = reset
		}
		if err == nil {
			e.Value = next
		}
		return err
	})
	if err == nil && !e.AsOf.IsZero() && since.Before(e.Value.Since) {
		return e.Value, e.AsOf, "", ErrShortWindow
	}
	return e.Value, e.AsOf, e.Value.CloneWarning, err
}

func (s Source) mainTip(ctx context.Context, run Runner) string {
	if s.URL == "" && s.OriginDir == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, ReadBudget)
	defer cancel()
	args := []string{"ls-remote", "--", s.URL, "refs/heads/main"}
	if s.OriginDir != "" {
		args = []string{"-C", s.OriginDir, "ls-remote", "origin", "refs/heads/main"}
	}
	out, err := run(ctx, "git", args...)
	fields := strings.Fields(string(out))
	if err != nil || len(fields) != 2 || !objectID.MatchString(fields[0]) || fields[1] != "refs/heads/main" {
		return ""
	}
	return fields[0]
}

func (s Source) fetchOwn(ctx context.Context, run Runner) (bool, string) {
	if s.Own == "" {
		return false, ""
	}
	ctx, cancel := context.WithTimeout(ctx, ReadBudget)
	defer cancel()
	out, err := run(ctx, "git", "-C", s.Own, "remote", "get-url", "origin")
	url := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(string(out))), ".git")
	if err != nil || !strings.HasSuffix(url, "/"+strings.ToLower(s.Slug)) && !strings.HasSuffix(url, ":"+strings.ToLower(s.Slug)) {
		return false, ""
	}
	_, err = run(ctx, "git", "-C", s.Own, "fetch", "-q", "origin", "main")
	if errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		return true, "fetch of origin/main timed out; commits read from the clone as it stands"
	}
	if err != nil {
		return true, "fetch of origin/main failed; commits read from the clone as it stands"
	}
	return true, ""
}

func localLog(ctx context.Context, run Runner, dir, tip string, since time.Time) ([]progress.Commit, error) {
	ctx, cancel := context.WithTimeout(ctx, ReadBudget)
	defer cancel()
	read := func(limit string) ([]progress.Commit, error) {
		out, err := run(ctx, "git", "-C", dir, "log", tip, limit, "--format=%cI%x09%s")
		if err != nil {
			return nil, err
		}
		var commits []progress.Commit
		for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
			when, subject, ok := strings.Cut(line, "\t")
			t, err := time.Parse(time.RFC3339, when)
			if !ok || err != nil {
				return nil, errUnavailable
			}
			commits = append(commits, progress.Commit{When: t, Subject: subject})
		}
		return commits, nil
	}
	cs, err := read("-100")
	if err == nil && len(cs) == 100 && !cs[99].When.Before(since) {
		return read("--since=" + since.Format(time.RFC3339))
	}
	return cs, err
}
