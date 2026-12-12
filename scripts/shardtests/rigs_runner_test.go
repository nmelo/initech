package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Rigs run on the shared Mac beside main CI (initech tests left the workbench,
// the operator via the chief of staff, 2026-12-12): every rigs.yml job runs on
// the Mac's runners through the guarded selector, every job that starts the
// run (no needs) waits at the Mac's load gate and a job that follows others
// never does, and every step but the darwin job's runs at the lowest CPU
// priority (the workflow's default shell is nice -n 19 bash, and no step names
// another shell), so main CI and the rigs' agents on that host come first.
// setup-go's cache is on for pull requests only (the runners share one Go
// build cache), and every job keeps a timeout. The darwin job runs the tests
// that need macOS tools, and every Go test it names exists (a stale name would
// select nothing and pass).
func TestRigsWorkflow_EveryJobRunsOnTheMacAtLowPriority(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(repoRootForWorkflows(t), ".github", "workflows", "rigs.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Defaults struct {
			Run struct {
				Shell string `yaml:"shell"`
			} `yaml:"run"`
		} `yaml:"defaults"`
		Jobs map[string]struct {
			RunsOn  interface{} `yaml:"runs-on"`
			Needs   interface{} `yaml:"needs"`
			Timeout int         `yaml:"timeout-minutes"`
			Steps   []struct {
				Uses  string            `yaml:"uses"`
				Run   string            `yaml:"run"`
				Shell string            `yaml:"shell"`
				With  map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(src, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Jobs) == 0 {
		t.Fatal("rigs.yml parsed to no jobs: this test is not reading it")
	}
	if w.Defaults.Run.Shell != "nice -n 19 bash -e {0}" {
		t.Errorf("rigs.yml's default shell is %q, want nice -n 19 bash -e {0}: rigs yield to main CI", w.Defaults.Run.Shell)
	}
	var tests int
	for key, job := range w.Jobs {
		if key == "darwin" {
			continue // TestRigsWorkflow_TheDarwinJobRunsOnTheMacBehindItsGate
		}
		if job.RunsOn != macGuard {
			t.Errorf("%s runs on %v, want the Mac's guarded selector %s", key, job.RunsOn, macGuard)
		}
		if job.Timeout <= 0 {
			t.Errorf("%s has no timeout-minutes", key)
		}
		var gated int
		for _, s := range job.Steps {
			if s.Uses == "./.github/actions/load-gate" {
				gated++
			}
			// The test steps: go test with -count (a -list witness runs
			// nothing) or make test-race.
			runsTests := (strings.Contains(s.Run, "go test") && strings.Contains(s.Run, "-count")) || strings.Contains(s.Run, "make test")
			if runsTests {
				tests++
			}
			if s.Run != "" && s.Shell != "" {
				t.Errorf("%s runs %q in shell %q, not the workflow's nice'd default", key, s.Run, s.Shell)
			}
		}
		// A job that starts the run waits once; one that follows others never
		// does, so a run is never held by the load it made itself.
		if want := map[bool]int{true: 1, false: 0}[job.Needs == nil]; gated != want {
			t.Errorf("%s waits at the Mac's load gate %d times, want %d (needs: %v)", key, gated, want, job.Needs)
		}
	}
	if tests < len(w.Jobs)-1 {
		t.Errorf("found %d test steps in %d jobs: this test is not reading them", tests, len(w.Jobs))
	}
}

func TestRigsWorkflow_TheDarwinJobRunsOnTheMacBehindItsGate(t *testing.T) {
	root := repoRootForWorkflows(t)
	src, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "rigs.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]struct {
			RunsOn   string `yaml:"runs-on"`
			Defaults struct {
				Run struct {
					Shell string `yaml:"shell"`
				} `yaml:"run"`
			} `yaml:"defaults"`
			Steps []struct {
				Uses string `yaml:"uses"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(src, &w); err != nil {
		t.Fatal(err)
	}
	job, ok := w.Jobs["darwin"]
	if !ok {
		t.Fatal("rigs.yml has no darwin job: the tests that need macOS run nowhere")
	}
	if job.RunsOn != macGuard {
		t.Errorf("darwin runs on %q, want the Mac's guarded selector", job.RunsOn)
	}
	if job.Defaults.Run.Shell != "bash -e {0}" {
		t.Errorf("darwin's shell is %q, want bash -e {0}: at nice 19 on the shared Mac its bounded tests starve", job.Defaults.Run.Shell)
	}
	var gate, sign, install bool
	var names []string
	for _, s := range job.Steps {
		gate = gate || s.Uses == "./.github/actions/load-gate"
		sign = sign || s.Run == "make release-sign-test"
		install = install || s.Run == "make release-install-test"
		if i := strings.Index(s.Run, "-run '^("); i >= 0 && strings.Contains(s.Run, "go test") {
			sel := s.Run[i+len("-run '^("):]
			names = append(names, strings.Split(sel[:strings.Index(sel, ")")], "|")...)
		}
	}
	if !gate || !sign || !install || len(names) == 0 {
		t.Fatalf("darwin: gate %v, signing suite %v, install suite %v, Go tests %v: want all four", gate, sign, install, names)
	}
	files, _ := filepath.Glob(filepath.Join(root, "internal", "*", "*_test.go"))
	own, _ := filepath.Glob(filepath.Join(root, "scripts", "shardtests", "*_test.go"))
	files = append(files, own...)
	for _, n := range names {
		var found bool
		for _, f := range files {
			b, _ := os.ReadFile(f)
			if strings.Contains(string(b), "func "+n+"(t *testing.T)") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("darwin runs %s, which no test file defines: it would select nothing", n)
		}
	}
	// Every test another rigs job skips runs here: a skip moves a test to the
	// darwin job, it never drops one.
	runHere := map[string]bool{}
	for _, n := range names {
		runHere[n] = true
	}
	var read int
	for key, j := range w.Jobs {
		if key == "darwin" {
			continue
		}
		for _, s := range j.Steps {
			if strings.Contains(s.Run, "go test") && strings.Contains(s.Run, "-run '") {
				read++
			}
			i := strings.Index(s.Run, "-skip '")
			if i < 0 {
				continue
			}
			sel := s.Run[i+len("-skip '"):]
			sel = strings.TrimSuffix(strings.TrimPrefix(sel[:strings.Index(sel, "'")], "^"), "$")
			var names []string
			if p := strings.Index(sel, "("); p >= 0 {
				prefix, alts := sel[:p], strings.TrimSuffix(sel[p+1:], ")")
				for _, a := range strings.Split(alts, "|") {
					names = append(names, prefix+a)
				}
			} else {
				names = []string{sel}
			}
			for _, n := range names {
				if !runHere[n] {
					t.Errorf("%s skips %s, which the darwin job does not run: the test would run nowhere", key, n)
				}
			}
		}
	}
	// The other jobs skip nothing today (ini-933, ini-dyv), so the proof that
	// this test reads them is their go test selections, not a skip.
	if read == 0 {
		t.Error("found no go test -run step in the other rigs jobs: this test is not reading them")
	}
}

// The rigs run bounded on a shared host (ini-c5a.7, the chief of staff's
// conditions): every Go process at GOMAXPROCS=4 and go test at -p 2 for the
// whole workflow; every job only from main; and every job samples its own
// memory and process count from its start and reports them, with its disk
// use, in a step that runs however the job ends.
func TestRigsWorkflow_EveryJobIsBoundedMainOnlyAndReportsItsResources(t *testing.T) {
	src, err := os.ReadFile(filepath.Join(repoRootForWorkflows(t), ".github", "workflows", "rigs.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Env  map[string]string `yaml:"env"`
		Jobs map[string]struct {
			If    string `yaml:"if"`
			Steps []struct {
				If   string `yaml:"if"`
				Uses string `yaml:"uses"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(src, &w); err != nil {
		t.Fatal(err)
	}
	flags := strings.Fields(w.Env["GOFLAGS"])
	slices.Sort(flags)
	if w.Env["GOMAXPROCS"] != "4" || !slices.Equal(flags, []string{"-p=2", "-trimpath"}) {
		t.Errorf("rigs.yml env %v, want GOMAXPROCS=4 and both -p=2 and -trimpath for every job", w.Env)
	}
	if len(w.Jobs) == 0 {
		t.Fatal("rigs.yml parsed to no jobs: this test is not reading it")
	}
	const start = "scripts/rigs-resources.sh start"
	for key, job := range w.Jobs {
		want := "github.ref == 'refs/heads/main'"
		if key == "race-rigs" {
			// Asked for by a dispatch input, and it runs after a red race job
			// too, so that job's failure does not hide its own result. Spelled
			// out whole, so main-only stays exact here as well.
			want = "${{ !cancelled() && github.ref == 'refs/heads/main' && inputs.race_rigs }}"
		}
		if job.If != want {
			t.Errorf("%s runs if %q, want only from main", key, job.If)
		}
		var started int
		for i, s := range job.Steps {
			if s.Run == start {
				started++
				if i == 0 || !strings.HasPrefix(job.Steps[i-1].Uses, "actions/setup-go@") {
					t.Errorf("%s starts the sampler at step %d, want right after setup-go", key, i)
				}
			}
		}
		last := job.Steps[len(job.Steps)-1]
		if started != 1 || last.Run != "scripts/rigs-resources.sh report" || last.If != "always()" {
			t.Errorf("%s: sampler started %d times, last step %q if %q; want one start and the report last, always()", key, started, last.Run, last.If)
		}
	}
}
