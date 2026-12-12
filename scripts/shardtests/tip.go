package main

// The tip run and the run's timing (ini-2jrh).
//
// A push to main no longer runs the full suite. ci.yml runs it on a schedule
// against main's tip, at most every ten minutes, and only when main has moved
// since the previous tip run: `shardtests tip` decides that in the gate job,
// before the load gate, and every job doing the work waits on its answer. A
// tip run that skips does no work and has skipped jobs, so it is never a full
// run for anything (scripts/cigreen, scripts/releaseguard).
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

// tipGo reports whether a run does the work, and why. Every event but a
// schedule does. A scheduled run does unless the newest other scheduled run
// (runs come newest first) was at the same sha: main has not moved since.
func tipGo(event, sha string, self int64, scheduled []apiRun) (bool, string) {
	if event != "schedule" {
		return true, event + " run: always the full suite"
	}
	for _, r := range scheduled {
		if r.ID == self {
			continue
		}
		if r.HeadSHA == sha {
			return false, fmt.Sprintf("main has not moved since tip run %d at %s", r.ID, short(sha))
		}
		return true, fmt.Sprintf("main moved: tip run %d was at %s, main is at %s", r.ID, short(r.HeadSHA), short(sha))
	}
	return true, "no earlier tip run"
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// apiGet reads one GitHub API path with the job's token.
func apiGet(path string, v any) error {
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	if token == "" {
		return errors.New("no GH_TOKEN or GITHUB_TOKEN to read the GitHub API with")
	}
	req, err := http.NewRequest("GET", "https://api.github.com/"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	return json.Unmarshal(body, v)
}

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

// runTip writes go=true or go=false to $GITHUB_OUTPUT. A schedule run whose
// previous tip run cannot be read fails: it never guesses.
func runTip(args []string) error {
	fs := flag.NewFlagSet("tip", flag.ExitOnError)
	repo := fs.String("repo", "", "owner/name")
	event := fs.String("event", "", "the run's event")
	sha := fs.String("sha", "", "the run's commit")
	self := fs.Int64("run-id", 0, "this run's id")
	fs.Parse(args)
	if *repo == "" || *event == "" || *sha == "" || *self == 0 {
		return errors.New("tip needs -repo, -event, -sha and -run-id")
	}
	var scheduled []apiRun
	if *event == "schedule" {
		var page struct {
			Runs []apiRun `json:"workflow_runs"`
		}
		if err := apiGet(fmt.Sprintf("repos/%s/actions/workflows/ci.yml/runs?event=schedule&per_page=5", *repo), &page); err != nil {
			return fmt.Errorf("could not read the previous tip run: %w", err)
		}
		scheduled = page.Runs
	}
	run, why := tipGo(*event, *sha, *self, scheduled)
	fmt.Printf("TIP: go=%v: %s\n", run, why)
	if err := appendFile("GITHUB_OUTPUT", fmt.Sprintf("go=%v\n", run)); err != nil {
		return err
	}
	return appendFile("GITHUB_STEP_SUMMARY", fmt.Sprintf("### Tip run: %s\n\n%s\n\n", map[bool]string{true: "runs", false: "skipped"}[run], why))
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
