// Command cigreen answers "is <sha> green": whether a FULL run of ci.yml
// passed on a commit that contains it (ini-2jrh).
//
// A push to main runs no full suite any more; ci.yml runs it on main's tip at
// most every ten minutes. So a change is green once a full run on its own
// commit or on a later one that contains it (git merge-base --is-ancestor)
// passed. Only a full run counts: its jobs are exactly the job keys of ci.yml
// at the run's own commit, and every one ran (success or failure). A run with
// a skipped, cancelled or missing job -- a tip run that skipped its work, a
// filtered or partial run -- never counts, for green or for red. Pull-request
// runs never count: their sha is the branch head, not the merge that ran.
//
// Usage, from a clone that has fetched main (git fetch origin):
//
//	go run ./scripts/cigreen <sha>
//
// Exit 0 only when green. Otherwise the last line says which: red (a full run
// containing the change failed and none passed; names it), not yet (no full
// run contains it, with incomplete tip counts and causes when known), or
// on stderr why it could not answer. The built binary
// exits 1, 2 and 3 for those; go run turns every one into 1. It reads the GitHub API with
// GH_TOKEN, GITHUB_TOKEN or `gh auth token`.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nmelo/initech/scripts/internal/cirun"
)

// Job is a CI job, checked by both the waiter and cigreen.
type Job = cirun.Job

// Run is one completed ci.yml run, with what cigreen learned about it.
type Run struct {
	ID           int64     `json:"id"`
	Event        string    `json:"event"`
	HeadBranch   string    `json:"head_branch"`
	DisplayTitle string    `json:"display_title"`
	HeadSHA      string    `json:"head_sha"`
	Conclusion   string    `json:"conclusion"`
	CreatedAt    time.Time `json:"created_at"`
	HTMLURL      string    `json:"html_url"`

	Contains bool     `json:"-"` // its head contains the asked sha
	Expected []string `json:"-"` // ci.yml's job keys at its head
	Jobs     []Job    `json:"-"`
}

// Verdict is the answer.
type Verdict int

const (
	Green Verdict = iota
	Red
	NotYet
)

// counted reports whether a run's event can make a full run.
func counted(event string) bool {
	return event == "push" || event == "schedule" || event == "workflow_dispatch"
}

func full(r Run) (bool, string) {
	return cirun.Full(r.Expected, r.Jobs)
}

// decide answers from runs (newest first): green from the newest full,
// passed run that contains the sha; else red from the newest full run that
// contains it; else not yet. The lines say which runs counted and why the
// others did not.
func decide(runs []Run) (Verdict, []string) {
	var lines []string
	var red *Run
	var incomplete int
	var causes []string
	for i := range runs {
		r := runs[i]
		if !counted(r.Event) || !r.Contains {
			continue
		}
		ok, why := full(r)
		if !ok {
			if r.Event == "workflow_dispatch" && r.HeadBranch == "main" && r.DisplayTitle == cirun.TipTitle {
				incomplete++
				cause := incompleteCause(r)
				if !slices.Contains(causes, cause) {
					causes = append(causes, cause)
				}
			}
			lines = append(lines, fmt.Sprintf("not full, not counted: run %d (%s at %s): %s", r.ID, r.Event, short(r.HeadSHA), why))
			continue
		}
		passed := r.Conclusion == "success"
		for _, j := range r.Jobs {
			passed = passed && j.Conclusion == "success"
		}
		if passed {
			return Green, append(lines, fmt.Sprintf("green: full run %d (%s at %s) passed and contains it %s", r.ID, r.Event, short(r.HeadSHA), r.HTMLURL))
		}
		if red == nil {
			red = &runs[i]
		}
	}
	if red != nil {
		return Red, append(lines, fmt.Sprintf("red: full run %d (%s at %s) contains it and failed; no full run containing it passed; its summary lists the failed tests %s", red.ID, red.Event, short(red.HeadSHA), red.HTMLURL))
	}
	if incomplete > 0 {
		noun := "runs"
		if incomplete == 1 {
			noun = "run"
		}
		return NotYet, append(lines, fmt.Sprintf("not yet: %d tip %s did not finish (%s)", incomplete, noun, strings.Join(causes, ", ")))
	}
	return NotYet, append(lines, "not yet: no full run contains it")
}

func incompleteCause(r Run) string {
	if r.Conclusion == "cancelled" {
		return "cancelled"
	}
	for _, j := range r.Jobs {
		if j.Name == "gate" && j.Conclusion == "failure" {
			for _, step := range j.Steps {
				if step.Conclusion == "failure" {
					if strings.Contains(strings.ToLower(step.Name), "load gate") {
						return "load gate"
					}
					return "gate setup"
				}
			}
			return "gate"
		}
	}
	return "incomplete jobs"
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func git(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	return strings.TrimSpace(string(out)), err
}

func token() (string, error) {
	for _, v := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if t := os.Getenv(v); t != "" {
			return t, nil
		}
	}
	out, err := exec.Command("gh", "auth", "token").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return "", errors.New("no GH_TOKEN, GITHUB_TOKEN or gh login to read the GitHub API with")
	}
	return strings.TrimSpace(string(out)), nil
}

func apiGet(tok, path string, v any) error {
	req, err := http.NewRequest("GET", "https://api.github.com/"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Message string `json:"message"`
		}
		json.Unmarshal(body, &e)
		msg := e.Message
		if i := strings.Index(msg, ". "); i > 0 {
			msg = msg[:i] // GitHub's first sentence: "API rate limit exceeded for user ID ..."
		}
		return fmt.Errorf("GET %s: %s %s", path, resp.Status, msg)
	}
	return json.Unmarshal(body, v)
}

func run() (Verdict, error) {
	repo := flag.String("repo", "nmelo/initech", "owner/name")
	limit := flag.Int("limit", 50, "how many recent completed ci.yml runs to read")
	flag.Parse()
	if flag.NArg() != 1 {
		return 0, errors.New("usage: cigreen [-repo owner/name] [-limit N] <sha>")
	}
	sha, err := git("rev-parse", "--verify", flag.Arg(0)+"^{commit}")
	if err != nil {
		return 0, fmt.Errorf("%s is not a commit in this clone (git fetch origin first)", flag.Arg(0))
	}
	tok, err := token()
	if err != nil {
		return 0, err
	}
	var page struct {
		Runs []Run `json:"workflow_runs"`
	}
	if err := apiGet(tok, fmt.Sprintf("repos/%s/actions/workflows/ci.yml/runs?status=completed&per_page=%d", *repo, *limit), &page); err != nil {
		return 0, err
	}
	runs := page.Runs
	sort.SliceStable(runs, func(a, b int) bool { return runs[a].CreatedAt.After(runs[b].CreatedAt) })
	var missing []string
	for i := range runs {
		r := &runs[i]
		if !counted(r.Event) {
			continue
		}
		if _, err := git("cat-file", "-e", r.HeadSHA+"^{commit}"); err != nil {
			missing = append(missing, short(r.HeadSHA))
			continue
		}
		if exec.Command("git", "merge-base", "--is-ancestor", sha, r.HeadSHA).Run() != nil {
			continue
		}
		r.Contains = true
		ci, err := git("show", r.HeadSHA+":.github/workflows/ci.yml")
		if err != nil {
			return 0, fmt.Errorf("read ci.yml at %s: %w", short(r.HeadSHA), err)
		}
		if r.Expected, err = cirun.ExpectedJobs([]byte(ci)); err != nil {
			return 0, fmt.Errorf("parse ci.yml at %s: %w", short(r.HeadSHA), err)
		}
		var jobs struct {
			Jobs []Job `json:"jobs"`
		}
		if err := apiGet(tok, fmt.Sprintf("repos/%s/actions/runs/%d/jobs?per_page=100", *repo, r.ID), &jobs); err != nil {
			return 0, err
		}
		r.Jobs = jobs.Jobs
		// Newest first: the first full passing run that contains it answers,
		// so no older run's jobs are read (each costs an API call).
		if ok, _ := full(*r); ok && r.Conclusion == "success" {
			if v, _ := decide(runs[:i+1]); v == Green {
				break
			}
		}
	}
	v, lines := decide(runs)
	fmt.Printf("cigreen %s:\n", short(sha))
	if len(missing) > 0 {
		fmt.Printf("  (%d run(s) at commits this clone lacks were not read: git fetch origin)\n", len(missing))
	}
	for _, l := range lines {
		fmt.Println("  " + l)
	}
	return v, nil
}

func main() {
	v, err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "cigreen:", err)
		os.Exit(3)
	}
	os.Exit(int(v))
}
