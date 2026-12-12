package main

// The tip run and the run's timing (ini-2jrh).
//
// A push to main does not run the full suite. It starts tip.yml, one small job
// on a GitHub-hosted runner: `shardtests starttip` waits until ten minutes
// after the last tip run was created, then dispatches ci.yml on main with
// tip=true, unless main has not moved since. A GitHub schedule is not used:
// this repository's schedules start hours late. ci.yml's gate job checks once
// more (`shardtests tip`) before the load gate, and every job doing the work
// waits on its answer. A tip run that skips does no work and has skipped
// jobs, so it is never a full run for anything (scripts/cigreen).
//
// `shardtests timing` records, for every run from the first, its queue wait
// and its run time in the run's summary, so the next change to this is made
// on numbers.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// apiRun is one workflow run as the GitHub API reports it.
type apiRun struct {
	ID           int64     `json:"id"`
	HeadSHA      string    `json:"head_sha"`
	Event        string    `json:"event"`
	DisplayTitle string    `json:"display_title"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	RunStartedAt time.Time `json:"run_started_at"`
}

// apiJob is one job of a run attempt.
type apiJob struct {
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	Conclusion  string    `json:"conclusion"`
	CreatedAt   time.Time `json:"created_at"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
}

// tipTitle is ci.yml's run-name for a tip run: how one is told from a
// dispatch an engineer made on main.
const tipTitle = "Tip run"

// tipEvery is the least time between two tip runs' creation (the
// full suite on main's tip at most every ten minutes).
const tipEvery = 10 * time.Minute

// lastTip is the newest tip run in runs (newest first) other than self.
func lastTip(runs []apiRun, self int64) (apiRun, bool) {
	for _, r := range runs {
		if r.ID != self && r.DisplayTitle == tipTitle {
			return r, true
		}
	}
	return apiRun{}, false
}

// tipGo reports whether a ci.yml run does the work, and why. Every run but a
// tip run does. A tip run does unless the last tip run was at the same sha:
// main has not moved since.
func tipGo(tip bool, sha string, self int64, runs []apiRun) (bool, string) {
	if !tip {
		return true, "not a tip run: always the full suite"
	}
	last, ok := lastTip(runs, self)
	if !ok {
		return true, "no earlier tip run"
	}
	if last.HeadSHA == sha {
		return false, fmt.Sprintf("main has not moved since tip run %d at %s", last.ID, short(sha))
	}
	return true, fmt.Sprintf("main moved: tip run %d was at %s, main is at %s", last.ID, short(last.HeadSHA), short(sha))
}

// tipWait is how long to wait at now before another tip run may be created.
func tipWait(runs []apiRun, now time.Time) time.Duration {
	last, ok := lastTip(runs, 0)
	if !ok {
		return 0
	}
	return max(0, last.CreatedAt.Add(tipEvery).Sub(now))
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// apiCall makes one GitHub API call with the job's token. v receives the
// answer when not nil.
func apiCall(method, path, body string, v any) error {
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	if token == "" {
		return errors.New("no GH_TOKEN or GITHUB_TOKEN to read the GitHub API with")
	}
	req, err := http.NewRequest(method, "https://api.github.com/"+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if v == nil {
		return nil
	}
	return json.Unmarshal(got, v)
}

func apiGet(path string, v any) error { return apiCall("GET", path, "", v) }

func apiSend(method, path, body string) error { return apiCall(method, path, body, nil) }

// appendFile appends text to the file named by env (GITHUB_OUTPUT,
// GITHUB_STEP_SUMMARY); nothing when env is unset, as off GitHub.
func appendFile(env, text string) error {
	path := os.Getenv(env)
	if path == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("%s: %w", env, err)
	}
	if _, err := io.WriteString(f, text); err != nil {
		f.Close()
		return fmt.Errorf("%s: %w", env, err)
	}
	return f.Close()
}

// tipRuns lists ci.yml's recent dispatched runs on main, newest first.
func tipRuns(repo string) ([]apiRun, error) {
	var page struct {
		Runs []apiRun `json:"workflow_runs"`
	}
	err := apiGet(fmt.Sprintf("repos/%s/actions/workflows/ci.yml/runs?event=workflow_dispatch&branch=main&per_page=50", repo), &page)
	return page.Runs, err
}

// runTip writes go=true or go=false to $GITHUB_OUTPUT. A tip run whose last
// tip run cannot be read fails: it never guesses.
func runTip(args []string) error {
	fs := flag.NewFlagSet("tip", flag.ExitOnError)
	repo := fs.String("repo", "", "owner/name")
	tip := fs.Bool("tip", false, "this is a tip run (ci.yml's tip input)")
	sha := fs.String("sha", "", "the run's commit")
	self := fs.Int64("run-id", 0, "this run's id")
	fs.Parse(args)
	if *repo == "" || *sha == "" || *self == 0 {
		return errors.New("tip needs -repo, -sha and -run-id")
	}
	var runs []apiRun
	if *tip {
		var err error
		if runs, err = tipRuns(*repo); err != nil {
			return fmt.Errorf("could not read the last tip run: %w", err)
		}
	}
	run, why := tipGo(*tip, *sha, *self, runs)
	fmt.Printf("TIP: go=%v: %s\n", run, why)
	if err := appendFile("GITHUB_OUTPUT", fmt.Sprintf("go=%v\n", run)); err != nil {
		return err
	}
	return appendFile("GITHUB_STEP_SUMMARY", fmt.Sprintf("### Tip check: %s\n\n%s\n\n", map[bool]string{true: "runs", false: "skipped"}[run], why))
}

// runStartTip is tip.yml's one step: wait until a tip run may be created,
// then start one on main, unless main has not moved since the last.
func runStartTip(args []string) error {
	fs := flag.NewFlagSet("starttip", flag.ExitOnError)
	repo := fs.String("repo", "", "owner/name")
	fs.Parse(args)
	if *repo == "" {
		return errors.New("starttip needs -repo")
	}
	var runs []apiRun
	for {
		var err error
		if runs, err = tipRuns(*repo); err != nil {
			return fmt.Errorf("could not read the last tip run: %w", err)
		}
		// Read again after every wait: a tip run may have started meanwhile.
		// The job's own timeout bounds the loop.
		d := tipWait(runs, time.Now())
		if d == 0 {
			break
		}
		fmt.Printf("TIP: waiting %s: the last tip run is under ten minutes old\n", d.Round(time.Second))
		time.Sleep(d)
	}
	var branch struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := apiGet(fmt.Sprintf("repos/%s/branches/main", *repo), &branch); err != nil {
		return err
	}
	if run, why := tipGo(true, branch.Commit.SHA, 0, runs); !run {
		fmt.Println("TIP:", why)
		return nil
	}
	if err := apiSend("POST", fmt.Sprintf("repos/%s/actions/workflows/ci.yml/dispatches", *repo), `{"ref":"main","inputs":{"tip":"true"}}`); err != nil {
		return fmt.Errorf("could not start the tip run: %w", err)
	}
	fmt.Printf("TIP: started a tip run on main at %s\n", short(branch.Commit.SHA))
	return nil
}

// timingReport is a run's queue wait and run time, as Markdown: the wait from
// the attempt starting to its first job starting, the time from then to now
// (the census's own last step, so the work is done), and each job's own wait
// for a runner once it could start.
func timingReport(run apiRun, jobs []apiJob, now time.Time) (string, error) {
	var started []apiJob
	for _, j := range jobs {
		if !j.StartedAt.IsZero() {
			started = append(started, j)
		}
	}
	if len(started) == 0 {
		return "", errors.New("no job of this run has started: nothing to time")
	}
	sort.Slice(started, func(a, b int) bool { return started[a].StartedAt.Before(started[b].StartedAt) })
	from := run.RunStartedAt
	if from.IsZero() {
		from = run.CreatedAt
	}
	first := started[0].StartedAt
	var b strings.Builder
	fmt.Fprintf(&b, "### Queue wait and run time\n\n")
	fmt.Fprintf(&b, "- queue wait: %s (run queued %s, first job started %s)\n", secs(first.Sub(from)), from.UTC().Format(time.RFC3339), first.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "- run time: %s (first job started to this step)\n\n", secs(now.Sub(first)))
	fmt.Fprintf(&b, "| job | waited for a runner | ran |\n|---|---|---|\n")
	for _, j := range started {
		ran := "running"
		if !j.CompletedAt.IsZero() {
			ran = secs(j.CompletedAt.Sub(j.StartedAt))
		}
		fmt.Fprintf(&b, "| %s | %s | %s |\n", j.Name, secs(j.StartedAt.Sub(j.CreatedAt)), ran)
	}
	return b.String(), nil
}

func secs(d time.Duration) string { return fmt.Sprintf("%ds", int(d.Round(time.Second).Seconds())) }

// runTiming prints this run's timing and adds it to the run summary.
func runTiming(args []string) error {
	fs := flag.NewFlagSet("timing", flag.ExitOnError)
	repo := fs.String("repo", "", "owner/name")
	id := fs.Int64("run-id", 0, "this run's id")
	attempt := fs.Int("attempt", 1, "this run's attempt")
	fs.Parse(args)
	if *repo == "" || *id == 0 {
		return errors.New("timing needs -repo and -run-id")
	}
	var run apiRun
	if err := apiGet(fmt.Sprintf("repos/%s/actions/runs/%d/attempts/%d", *repo, *id, *attempt), &run); err != nil {
		return err
	}
	var page struct {
		Jobs []apiJob `json:"jobs"`
	}
	if err := apiGet(fmt.Sprintf("repos/%s/actions/runs/%d/attempts/%d/jobs?per_page=100", *repo, *id, *attempt), &page); err != nil {
		return err
	}
	report, err := timingReport(run, page.Jobs, time.Now())
	if err != nil {
		return err
	}
	fmt.Print(report)
	return appendFile("GITHUB_STEP_SUMMARY", report+"\n")
}
