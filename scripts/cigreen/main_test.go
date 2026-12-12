package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nmelo/initech/scripts/internal/cirun"
)

var set = []string{"build-and-test", "full-suite-1", "full-suite-2", "full-suite-census", "gate"}

func jobs(conclusion string) []Job {
	out := make([]Job, len(set))
	for i, n := range set {
		out[i] = Job{Name: n, Conclusion: conclusion}
	}
	return out
}

func fullRun(id int64, event, conclusion string) Run {
	return Run{ID: id, Event: event, HeadSHA: "abcdef0123456789", Conclusion: conclusion, Contains: true, Expected: set, Jobs: jobs(conclusion)}
}

// AC3 of ini-2jrh: green comes only from a full run that contains the change
// and passed; a run that skipped a shard never counts, for green or for red.
func TestDecide_GreenOnlyFromAFullPassingRunThatContainsIt(t *testing.T) {
	skipped := fullRun(5, "schedule", "success")
	skipped.Jobs[2].Conclusion = "skipped" // a shard skipped: the run concluded success anyway
	notContaining := fullRun(6, "schedule", "success")
	notContaining.Contains = false
	pr := fullRun(7, "pull_request", "success")
	cases := []struct {
		name string
		runs []Run
		want Verdict
	}{
		{"a passing tip run that contains it", []Run{fullRun(1, "schedule", "success")}, Green},
		{"a passing release-gate push", []Run{fullRun(1, "push", "success")}, Green},
		{"a passing dispatch", []Run{fullRun(1, "workflow_dispatch", "success")}, Green},
		{"a run with a skipped shard", []Run{skipped}, NotYet},
		{"a skipped-shard green beside a red full run", []Run{skipped, fullRun(4, "schedule", "failure")}, Red},
		{"a passing run that does not contain it", []Run{notContaining}, NotYet},
		{"a pull request run", []Run{pr}, NotYet},
		{"a red full run, then a later green one", []Run{fullRun(9, "schedule", "success"), fullRun(8, "schedule", "failure")}, Green},
		{"only red", []Run{fullRun(8, "schedule", "failure")}, Red},
		{"nothing", nil, NotYet},
	}
	for _, c := range cases {
		got, lines := decide(c.runs)
		if got != c.want || len(lines) == 0 {
			t.Errorf("%s: %v %v, want %v", c.name, got, lines, c.want)
		}
	}
}

func TestFull_EveryWayARunFallsShort(t *testing.T) {
	ok := fullRun(1, "schedule", "success")
	if f, why := full(ok); !f {
		t.Fatalf("a full run is not full: %s", why)
	}
	for name, mutate := range map[string]func(*Run){
		"a skipped job":     func(r *Run) { r.Jobs[1].Conclusion = "skipped" },
		"a cancelled job":   func(r *Run) { r.Jobs[1].Conclusion = "cancelled" },
		"an unfinished job": func(r *Run) { r.Jobs[1].Conclusion = "" },
		"a missing job":     func(r *Run) { r.Jobs = r.Jobs[1:] },
		"an extra job":      func(r *Run) { r.Jobs = append(r.Jobs, Job{Name: "probe", Conclusion: "success"}) },
		"a job twice":       func(r *Run) { r.Jobs = append(r.Jobs, r.Jobs[0]) },
		"no job list":       func(r *Run) { r.Expected = nil },
	} {
		r := fullRun(1, "schedule", "success")
		r.Jobs = append([]Job(nil), r.Jobs...)
		mutate(&r)
		if f, why := full(r); f || why == "" {
			t.Errorf("%s: full=%v (%q), want not full with a reason", name, f, why)
		}
	}
	// A red shard is still a full run: it ran.
	red := fullRun(1, "schedule", "failure")
	if f, why := full(red); !f {
		t.Errorf("a run with a failed shard is not full: %s", why)
	}
}

// The job list cigreen compares with is the live ci.yml's keys.
func TestExpectedJobs_ReadsTheLiveCIYaml(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := cirun.ExpectedJobs(raw)
	if err != nil || !strings.Contains(strings.Join(got, ","), "full-suite-census") || len(got) < 8 {
		t.Fatalf("ci.yml job keys %v (%v)", got, err)
	}
}

// AC4 of ini-58b3: a named-tests run (named-tests.yml, one job) is never a
// full run, even passed and containing the change. cigreen lists ci.yml's
// runs alone, and a run with that job set is not full anyway.
func TestDecide_ANamedTestsRunIsNeverFull(t *testing.T) {
	named := Run{ID: 3, Event: "workflow_dispatch", HeadSHA: "abcdef0123456789", Conclusion: "success", Contains: true,
		Expected: set, Jobs: []Job{{Name: "named-tests", Conclusion: "success"}}}
	if ok, why := full(named); ok || why == "" {
		t.Fatalf("a named-tests run is full (%q)", why)
	}
	if v, lines := decide([]Run{named}); v != NotYet {
		t.Fatalf("a passing named-tests run answered %v %v, want not yet", v, lines)
	}
}
