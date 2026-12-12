package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The shape of ci.yml this tool depends on (ini-bus5), read from the file
// itself so a change to the workflow that breaks it fails here as well as in
// CI: every shard runs the tool with no -short; the census job needs every
// shard and runs even when one failed; and setup-go's cache is on for pull
// requests only, in ci.yml and rigs.yml alike, since both land on the same
// self-hosted runners. And the gate
// is exactly the jobs the release gate expects (ini-p2ve.2), with the suite
// run once, in the shards.

type workflow struct {
	Jobs map[string]struct {
		Name   string      `yaml:"name"`
		RunsOn interface{} `yaml:"runs-on"`
		Needs  interface{} `yaml:"needs"`
		If     string      `yaml:"if"`
		Steps  []struct {
			Name string            `yaml:"name"`
			If   string            `yaml:"if"`
			Uses string            `yaml:"uses"`
			Run  string            `yaml:"run"`
			With map[string]string `yaml:"with"`
			Env  map[string]string `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

const shards = 6

func readCI(t *testing.T) workflow { return readWorkflow(t, "ci.yml") }

func readWorkflow(t *testing.T, file string) workflow {
	t.Helper()
	data, err := os.ReadFile("../../.github/workflows/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var w workflow
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Jobs) == 0 {
		t.Fatalf("%s parsed to no jobs: this test is not reading the workflow", file)
	}
	return w
}

// AC 4: each shard job runs exactly its own shard, through the tool, with no
// -short, and the job's name is its key (the release gate's set-equality).
func TestCIWorkflow_EachShardRunsTheToolWithoutShort(t *testing.T) {
	w := readCI(t)
	for k := 1; k <= shards; k++ {
		key := fmt.Sprintf("full-suite-%d", k)
		job, ok := w.Jobs[key]
		if !ok {
			t.Fatalf("ci.yml has no %s job", key)
		}
		if job.Name != "" && job.Name != key {
			t.Errorf("%s is named %q: the gate compares job names to keys", key, job.Name)
		}
		want := fmt.Sprintf("go run ./scripts/shardtests run -shards %d -shard %d ", shards, k)
		var runs int
		for _, s := range job.Steps {
			if strings.Contains(s.Run, "shardtests run") {
				runs++
				if !strings.HasPrefix(s.Run, want) {
					t.Errorf("%s runs %q, want it to start %q", key, s.Run, want)
				}
				if strings.Contains(s.Run, "short") {
					t.Errorf("%s runs -short: %q", key, s.Run)
				}
			}
		}
		if runs != 1 {
			t.Errorf("%s has %d shard run steps, want 1", key, runs)
		}
	}
	if _, ok := w.Jobs[fmt.Sprintf("full-suite-%d", shards+1)]; ok {
		t.Errorf("ci.yml has a shard beyond the %d this test and the census expect", shards)
	}
}

// AC 6: the census job needs every shard and runs even when one is red, so a
// red shard can never be hidden behind a skipped census.
func TestCIWorkflow_TheCensusNeedsEveryShardAndAlwaysRuns(t *testing.T) {
	w := readCI(t)
	job, ok := w.Jobs["full-suite-census"]
	if !ok {
		t.Fatal("ci.yml has no full-suite-census job: nothing proves the shards ran every test")
	}
	needs := map[string]bool{}
	switch n := job.Needs.(type) {
	case []interface{}:
		for _, v := range n {
			needs[fmt.Sprint(v)] = true
		}
	case string:
		needs[n] = true
	}
	for k := 1; k <= shards; k++ {
		if !needs[fmt.Sprintf("full-suite-%d", k)] {
			t.Errorf("full-suite-census does not need full-suite-%d", k)
		}
	}
	// It runs whatever the shards concluded (a status function in the
	// condition drops GitHub's implicit success()), and only when the tip
	// check let the run do the work (ini-2jrh); it needs the gate for that.
	if want := "${{ !cancelled() && needs.gate.outputs.go == 'true' }}"; job.If != want {
		t.Errorf("full-suite-census runs if %q, want %q: a red shard would skip it, or a skipped tip run would run it", job.If, want)
	}
	if !needs["gate"] {
		t.Error("full-suite-census does not need gate: it cannot read the tip check")
	}
	var census, gate, noShort bool
	for _, s := range job.Steps {
		census = census || strings.Contains(s.Run, fmt.Sprintf("shardtests census -shards %d ", shards))
		if strings.Contains(s.Run, `test "$S1" = success`) {
			gate = true
			// Every shard's result is read and required, not only the first
			// few: a shard left out of this line could go red under a green
			// census job.
			for k := 1; k <= shards; k++ {
				if !strings.Contains(s.Run, fmt.Sprintf(`test "$S%d" = success`, k)) {
					t.Errorf("the every-shard-passed step does not require shard %d", k)
				}
				if s.Env[fmt.Sprintf("S%d", k)] != fmt.Sprintf("${{ needs.full-suite-%d.result }}", k) {
					t.Errorf("S%d is %q, want full-suite-%d's result", k, s.Env[fmt.Sprintf("S%d", k)], k)
				}
			}
		}
		// The no-short step counts the shard command lines it read; that
		// count must be the number of shards, or it passes on a missing one.
		if strings.Contains(s.Run, "shardtests run ") && strings.Contains(s.Run, "-eq ") {
			noShort = true
			if !strings.Contains(s.Run, fmt.Sprintf("-eq %d ", shards)) {
				t.Errorf("the no-short step does not expect %d shard command lines", shards)
			}
		}
	}
	if !census || !gate || !noShort {
		t.Errorf("full-suite-census lacks the census step (%v), the every-shard-passed step (%v) or the no-short step (%v)", census, gate, noShort)
	}
}

// AC 2, the cache lever: every setup-go has its cache on for pull requests
// only, never on for a self-hosted runner, whose slots share one Go build
// cache: a restore there unlinks object files under a compile running in
// another slot (the v2.34.0 rigs race job). rigs.yml too: it shares the
// workbench runners with ci.yml.
func TestWorkflows_SetupGoCachesOnlyOnPullRequests(t *testing.T) {
	for _, file := range []string{"ci.yml", "rigs.yml"} {
		w := readWorkflow(t, file)
		var n int
		for key, job := range w.Jobs {
			for _, s := range job.Steps {
				if !strings.HasPrefix(s.Uses, "actions/setup-go@") {
					continue
				}
				n++
				if got := s.With["cache"]; got != "${{ github.event_name == 'pull_request' }}" {
					t.Errorf("%s %s: setup-go cache is %q, want on for pull_request only", file, key, got)
				}
			}
		}
		if n == 0 {
			t.Errorf("%s: found no setup-go step: this test is not reading the workflow", file)
		}
	}
}

// The job set the release gate expects, exactly (ini-p2ve.2, ini-c5a.3,
// ini-c5a.7): the gate job starts the run alone and waits at the shared
// Mac's load gate holding one runner; the seven work jobs need it and then
// share the Mac's runners, and the census follows. build-and-test runs
// go test in two steps only: the witness -list of the whole tui package, and
// the side-by-side step, whose only go test lines are the -list of the census
// selector and that one env-gated selector (TestCensus_, TestRolesLessBoot_,
// TestWindowCLI_ under INITECH_CENSUS), which no shard runs; any other go test
// there would run part of the suite twice. The step itself has no if: the
// release suites in it run on a pull request too, and the census inside it is
// push-only, which sidebyside_test.go proves by running it. It runs the short
// census, which is what makes dropping its -short run safe.
func TestCIWorkflow_TheJobSetIsTheGateThenTheWork(t *testing.T) {
	w := readCI(t)
	want := []string{"build-and-test", "full-suite-1", "full-suite-2", "full-suite-3", "full-suite-4", "full-suite-5", "full-suite-6", "full-suite-census", "gate"}
	var got []string
	for key := range w.Jobs {
		got = append(got, key)
	}
	sort.Strings(got)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("ci.yml jobs are %v, want %v: the release gate reads this set (fleet/reference.md)", got, want)
	}
	var started []string
	for _, key := range got {
		switch needs := w.Jobs[key].Needs; {
		case needs == nil:
			started = append(started, key)
		case key != "full-suite-census" && needs != "gate":
			t.Errorf("%s needs %v, want the gate job: every job doing the work waits behind the load gate", key, needs)
		}
	}
	if strings.Join(started, " ") != "gate" {
		t.Errorf("jobs %v start without needs, want only the gate job: a waiting run holds one runner", started)
	}
	// Main CI runs on the shared Mac (initech tests left the workbench, the
	// operator via the chief of staff, 2026-12-12): every job, the census
	// included, runs on its guarded selector.
	for _, key := range got {
		if w.Jobs[key].RunsOn != macGuard {
			t.Errorf("ci.yml %s runs on %v, want the Mac's guarded selector %s", key, w.Jobs[key].RunsOn, macGuard)
		}
	}
	job := w.Jobs["build-and-test"]
	const (
		witness   = "go test ./internal/tui/ -list '.*' -count=1"
		censusSel = "'TestCensus_|TestRolesLessBoot_|TestWindowCLI_'"
		censusRun = "go test ./internal/tui/ -count=1 -timeout 900s -run " + censusSel
	)
	var census, sideBySide bool
	for _, s := range job.Steps {
		switch {
		case !strings.Contains(s.Run, "go test"):
		case s.Run == witness:
		case s.Name == sideBySideStep:
			var lines []string
			for _, l := range strings.Split(s.Run, "\n") {
				if strings.Contains(l, "go test") {
					lines = append(lines, strings.TrimSpace(l))
				}
			}
			want := []string{"go test ./internal/tui/ -list " + censusSel + " &&", censusRun}
			if strings.Join(lines, "\n") != strings.Join(want, "\n") || s.Env["INITECH_CENSUS"] != "1" || s.If != "" {
				t.Errorf("%q runs go test %q with INITECH_CENSUS=%q and if %q; want exactly %q under INITECH_CENSUS=1 and no if", s.Name, lines, s.Env["INITECH_CENSUS"], s.If, want)
			} else {
				sideBySide = true
			}
		default:
			t.Errorf("build-and-test runs %q: its only go test runs are the witness list and the census selector under INITECH_CENSUS in the side-by-side step; the suite runs once, in the full-suite shards", s.Run)
		}
		census = census || strings.HasPrefix(s.Run, "go run ./scripts/shortcensus")
	}
	if !sideBySide {
		t.Errorf("build-and-test lacks the %q step running the census under INITECH_CENSUS: nothing would run the census tests", sideBySideStep)
	}
	if !census {
		t.Error("build-and-test does not run the short census: nothing proves -short only skips tests")
	}
	if len(job.Steps) == 0 {
		t.Error("build-and-test has no steps: this test is not reading it")
	}
}

// ini-2jrh: a push to main runs no full suite; release/** pushes still do (the
// release gate's exact-sha run on release/gate-<sha>). A tip run is a dispatch
// with tip=true, started only by tip.yml; pull requests and plain dispatches
// keep working, and no schedule is used (they start hours late here). Every
// job doing the work, the census included, runs only when the gate's tip check
// said go, so a skipped tip run does no work and is never full; the tip check
// comes before the load gate, which it also guards.
func TestCIWorkflow_MainPushesRunNothingAndTipRunsAreGated(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRootForWorkflows(t), ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		RunName string               `yaml:"run-name"`
		On      map[string]yaml.Node `yaml:"on"`
	}
	if err := yaml.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	var push struct {
		Branches []string `yaml:"branches"`
	}
	var dispatch struct {
		Inputs map[string]struct {
			Type    string `yaml:"type"`
			Default bool   `yaml:"default"`
		} `yaml:"inputs"`
	}
	pn, dn := w.On["push"], w.On["workflow_dispatch"]
	if err := pn.Decode(&push); err != nil {
		t.Fatal(err)
	}
	if err := dn.Decode(&dispatch); err != nil {
		t.Fatal(err)
	}
	if strings.Join(push.Branches, ",") != "release/**" {
		t.Errorf("ci.yml push branches %v, want only release/**: a push to main runs no full suite", push.Branches)
	}
	if tip, ok := dispatch.Inputs["tip"]; !ok || tip.Type != "boolean" || tip.Default {
		t.Errorf("ci.yml dispatch input tip %+v, want a boolean, false by default: a plain dispatch always runs", tip)
	}
	if w.RunName != "${{ inputs.tip && '"+tipTitle+"' || '' }}" {
		t.Errorf("run-name %q: a tip run is told by the title %q", w.RunName, tipTitle)
	}
	if _, pr := w.On["pull_request"]; !pr || len(w.On) != 3 {
		t.Errorf("ci.yml has %d triggers (pull_request %v), want push, pull_request and workflow_dispatch", len(w.On), pr)
	}
	ci := readCI(t)
	const goIf = "needs.gate.outputs.go == 'true'"
	var gated int
	for key, job := range ci.Jobs {
		switch key {
		case "gate", "full-suite-census":
			continue // the census: TestCIWorkflow_TheCensusNeedsEveryShardAndAlwaysRuns
		}
		if job.If != goIf {
			t.Errorf("%s runs if %q, want %q: a skipped tip run must do no work", key, job.If, goIf)
		}
		gated++
	}
	if gated != 7 {
		t.Errorf("found %d work jobs, want 7: this test is not reading them", gated)
	}
	steps := ci.Jobs["gate"].Steps
	var tip, gate = -1, -1
	for i, s := range steps {
		if strings.HasPrefix(s.Run, "go run ./scripts/shardtests tip ") {
			tip = i
		}
		if s.Uses == "./.github/actions/load-gate" {
			gate = i
			if s.If != "steps.tip.outputs.go == 'true'" {
				t.Errorf("the load gate runs if %q: a skipped tip run must not wait at it", s.If)
			}
		}
	}
	if tip < 0 || gate < 0 || tip > gate {
		t.Errorf("gate job: tip check at step %d, load gate at %d; want the tip check first", tip, gate)
	}
}

// A push or a completed tip dispatch on main wakes the same hosted
// runner (its wait never holds the shared Mac), one waiter at a time with the
// newest pending one kept, and the only workflow whose token may start others.
func TestTipWorkflow_WaitsHostedOneAtATimeAndAloneMayStartWorkflows(t *testing.T) {
	type lock struct {
		Group  string `yaml:"group"`
		Cancel bool   `yaml:"cancel-in-progress"`
	}
	type wf struct {
		On          map[string]yaml.Node `yaml:"on"`
		Permissions yaml.Node            `yaml:"permissions"`
		Jobs        map[string]struct {
			If          string    `yaml:"if"`
			Concurrency lock      `yaml:"concurrency"`
			Timeout     int       `yaml:"timeout-minutes"`
			RunsOn      string    `yaml:"runs-on"`
			Permissions yaml.Node `yaml:"permissions"`
			Steps       []struct {
				Run  string            `yaml:"run"`
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	files, err := filepath.Glob(filepath.Join(repoRootForWorkflows(t), ".github", "workflows", "*.y*ml"))
	if err != nil || len(files) < 5 {
		t.Fatalf("found %d workflows (%v): this test is not reading them", len(files), err)
	}
	var sawTip bool
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var w wf
		if err := yaml.Unmarshal(raw, &w); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		mayStart := strings.Contains(permissionText(w.Permissions), "actions:write")
		for _, j := range w.Jobs {
			mayStart = mayStart || strings.Contains(permissionText(j.Permissions), "actions:write")
		}
		if filepath.Base(f) != "tip.yml" {
			if mayStart {
				t.Errorf("%s may start workflows (actions: write); only tip.yml may", filepath.Base(f))
			}
			continue
		}
		sawTip = true
		var push struct {
			Branches []string `yaml:"branches"`
		}
		pn := w.On["push"]
		if err := pn.Decode(&push); err != nil {
			t.Fatal(err)
		}
		var completed struct {
			Workflows, Types, Branches []string
		}
		n := w.On["workflow_run"]
		if err := n.Decode(&completed); err != nil {
			t.Fatal(err)
		}
		if len(w.On) != 2 || strings.Join(push.Branches, ",") != "main" || strings.Join(completed.Workflows, ",") != "CI" || strings.Join(completed.Types, ",") != "completed" || strings.Join(completed.Branches, ",") != "main" {
			t.Errorf("want push and completed CI on main only, got %v %+v", push, completed)
		}
		job, ok := w.Jobs["start-tip"]
		if job.Timeout <= 30 {
			t.Errorf("waiter timeout %d leaves no time around the 30-minute backoff", job.Timeout)
		}
		// A rejected event must not displace a pending push from the lock.
		if job.Concurrency.Group != "tip-waiter" || job.Concurrency.Cancel {
			t.Errorf("want one job-level waiter group with cancel off, got %+v", job.Concurrency)
		}
		const allowed = "github.event_name == 'push' || (github.event.workflow_run.event == 'workflow_dispatch' && github.event.workflow_run.head_repository.full_name == github.repository && github.event.workflow_run.path == '.github/workflows/ci.yml' && github.event.workflow_run.display_title == 'Tip run')"
		if strings.Join(strings.Fields(job.If), " ") != allowed {
			t.Errorf("pull requests, forks and non-tip workflows must never wake the waiter, got %q", job.If)
		}
		if len(job.Steps) != 3 || job.Steps[0].Uses != "actions/checkout@v5" || job.Steps[0].With["ref"] != "main" || len(job.Steps[0].With) != 1 || job.Steps[1].Uses != "actions/setup-go@v6" || job.Steps[2].Run != `go run ./scripts/shardtests starttip -repo "$GITHUB_REPOSITORY"` {
			t.Errorf("waiter must check out only main and use no artifacts or event data in shell: %+v", job.Steps)
		}
		if strings.Count(string(raw), "github.event") != strings.Count(allowed, "github.event") {
			t.Error("event data outside the waiter condition")
		}
		if !mayStart || !ok || len(w.Jobs) != 1 || job.RunsOn != "ubuntu-latest" {
			t.Errorf("tip.yml: may start %v, jobs %d, start-tip on %q; want one hosted job that may start ci.yml", mayStart, len(w.Jobs), job.RunsOn)
		}

	}
	if !sawTip {
		t.Error("no tip.yml: nothing runs the full suite on main")
	}
}

// permissionText is a permissions block as key:value words, "write-all" whole.
func permissionText(n yaml.Node) string {
	if n.Kind == yaml.ScalarNode {
		if n.Value == "write-all" {
			return "actions:write"
		}
		return n.Value
	}
	var b strings.Builder
	for i := 0; i+1 < len(n.Content); i += 2 {
		fmt.Fprintf(&b, "%s:%s ", n.Content[i].Value, n.Content[i+1].Value)
	}
	return b.String()
}
