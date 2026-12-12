package main

// The tip run and the run's timing (ini-2jrh).
//
// Pushes and dispatches on main start a single hosted waiter in
// tip.yml. Both the waiter and ci.yml's gate check the actual jobs before
// suppressing a retry. An active tip or a full tip (red or green) suffices.
// Incomplete attempts count toward spacing, never toward coverage.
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

	"github.com/nmelo/initech/scripts/internal/cirun"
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
const tipTitle = cirun.TipTitle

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

type tipDecision struct {
	active     bool
	run        bool
	why        string
	incomplete int
}

// tipGo checks only the current streak at sha. An incomplete attempt can
// follow a full one (a redundant dispatch that skipped), so look past it.
func tipGo(repo string, tip bool, sha string, self int64, runs []apiRun) (tipDecision, error) {
	if !tip {
		return tipDecision{run: true, why: "not a tip run: always the full suite"}, nil
	}
	d := tipDecision{run: true, why: "no earlier tip run"}
	var expected []string
	for _, r := range runs {
		if r.ID == self || r.DisplayTitle != tipTitle {
			continue
		}
		if r.HeadSHA != sha {
			if d.incomplete == 0 {
				d.why = fmt.Sprintf("main moved: tip run %d was at %s, main is at %s", r.ID, short(r.HeadSHA), short(sha))
			}
			break
		}
		if r.Status != "completed" {
			return tipDecision{active: true, why: fmt.Sprintf("tip run %d at %s is %s", r.ID, short(sha), r.Status)}, nil
		}
		if expected == nil {
			var err error
			if expected, err = tipJobs(repo, sha); err != nil {
				return tipDecision{}, err
			}
		}
		var page struct {
			Jobs []cirun.Job `json:"jobs"`
		}
		if err := apiGet(fmt.Sprintf("repos/%s/actions/runs/%d/jobs?per_page=100", repo, r.ID), &page); err != nil {
			return tipDecision{}, fmt.Errorf("read jobs for tip run %d: %w", r.ID, err)
		}
		if full, _ := cirun.Full(expected, page.Jobs); full {
			return tipDecision{why: fmt.Sprintf("tip run %d at %s ran the full suite", r.ID, short(sha))}, nil
		}
		d.incomplete++
		d.why = fmt.Sprintf("retry at %s after %d incomplete tip run(s)", short(sha), d.incomplete)
	}
	return d, nil
}

// The waiter may have checked out main before a newer push. Read the
// workflow at the run's actual SHA, just as cigreen does.
func tipJobs(repo, sha string) ([]string, error) {
	var file struct {
		Content []byte `json:"content"`
	}
	if err := apiGet(fmt.Sprintf("repos/%s/contents/.github/workflows/ci.yml?ref=%s", repo, sha), &file); err != nil {
		return nil, err
	}
	expected, err := cirun.ExpectedJobs(file.Content)
	if err != nil {
		return nil, fmt.Errorf("parse ci.yml at %s: %w", short(sha), err)
	}
	if len(expected) == 0 {
		return nil, fmt.Errorf("ci.yml at %s names no jobs", short(sha))
	}
	return expected, nil
}

// Count from creation even if the last attempt was cancelled before it ran.
func tipWait(runs []apiRun, now time.Time, incomplete int) time.Duration {
	last, ok := lastTip(runs, 0)
	if !ok {
		return 0
	}
	interval := tipEvery
	if incomplete >= 3 {
		interval = 30 * time.Minute
	}
	return max(0, last.CreatedAt.Add(interval).Sub(now))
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
	d, err := tipGo(*repo, *tip, *sha, *self, runs)
	if err != nil {
		return err
	}
	run, why := d.run, d.why
	fmt.Printf("TIP: go=%v: %s\n", run, why)
	if err := appendFile("GITHUB_OUTPUT", fmt.Sprintf("go=%v\n", run)); err != nil {
		return err
	}
	return appendFile("GITHUB_STEP_SUMMARY", fmt.Sprintf("### Tip check: %s\n\n%s\n\n", map[bool]string{true: "runs", false: "skipped"}[run], why))
}

const tipPoll = 3 * time.Minute

// readTip checks the latest main and the attempt history in one poll round.
func readTip(repo string) (tipDecision, time.Duration, error) {
	runs, err := tipRuns(repo)
	if err != nil {
		return tipDecision{}, 0, fmt.Errorf("could not read the last tip run: %w", err)
	}
	var branch struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := apiGet(fmt.Sprintf("repos/%s/branches/main", repo), &branch); err != nil {
		return tipDecision{}, 0, err
	}
	sha := branch.Commit.SHA
	if sha == "" {
		return tipDecision{}, 0, errors.New("main has no commit")
	}
	d, err := tipGo(repo, true, sha, 0, runs)
	if err != nil {
		return tipDecision{}, 0, err
	}
	return d, tipWait(runs, time.Now(), d.incomplete), nil
}

// runStartTip follows dispatched runs itself. A workflow token dispatch
// cannot be relied on to produce a completion event for another workflow.
// Only a full run or a successful handoff ends this waiter successfully.
func runStartTip(args []string) error {
	fs := flag.NewFlagSet("starttip", flag.ExitOnError)
	repo := fs.String("repo", "", "owner/name")
	fs.Parse(args)
	if *repo == "" {
		return errors.New("starttip needs -repo")
	}
	limit := 30 * time.Minute
	if os.Getenv("SHORT_WAITER") == "true" {
		limit = tipPoll
	}
	deadline := time.Now().Add(limit)
	workflows := fmt.Sprintf("repos/%s/actions/workflows/", *repo)
	var nextStart time.Time
	for {
		d, delay, err := readTip(*repo)
		atLimit := !time.Now().Before(deadline)
		if err != nil {
			if atLimit {
				return fmt.Errorf("tip history still unreadable at the waiter limit: %w", err)
			}
			fmt.Printf("TIP: could not read main or its runs, checking again in %s: %v\n", tipPoll, err)
			time.Sleep(tipPoll)
			continue
		}
		if !d.run && !d.active {
			fmt.Println("TIP:", d.why)
			return nil
		}
		if atLimit {
			// The successor uses the normal limit even after a short watch.
			if err := apiSend("POST", workflows+"tip.yml/dispatches", `{"ref":"main"}`); err != nil {
				return fmt.Errorf("could not start the next tip waiter: %w", err)
			}
			fmt.Println("TIP: handed over to the next waiter:", d.why)
			return nil
		}
		// Honour the spacing even if the dispatch has yet to appear in the list.
		delay = max(delay, time.Until(nextStart))
		if d.run && delay <= 0 {
			if err := apiSend("POST", workflows+"ci.yml/dispatches", `{"ref":"main","inputs":{"tip":"true"}}`); err != nil {
				return fmt.Errorf("could not start the tip run: %w", err)
			}
			nextStart = time.Now().Add(tipEvery)
			fmt.Println("TIP: started a tip run on main:", d.why)
		}
		// Aim the last poll at the due time without polling twice in three
		// minutes. Recheck main during longer waits so a push resets backoff.
		wait := tipPoll
		if delay > tipPoll && delay < 2*tipPoll {
			wait = delay
		}
		wait = max(tipPoll, min(wait, time.Until(deadline)))
		fmt.Printf("TIP: waiting %s before rechecking: %s\n", wait.Round(time.Second), d.why)
		time.Sleep(wait)
	}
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
