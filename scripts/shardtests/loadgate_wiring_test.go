package main

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// The load gate's wiring (ini-c5a.7): the gate guards the shared Mac
// (192.0.2.207), where ci.yml and rigs.yml run (initech tests left the
// workbench, the operator via the chief of staff, 2026-12-12). A job waits at
// it exactly when it runs on the Mac's guarded selector and starts its run (no
// needs): ci.yml's gate job, which every job doing the work needs, and each
// rigs.yml job that starts a rigs run. A job that follows others never waits,
// so a run is never held by the load it made itself. app-tests.yml has one
// job, which waits right after checkout with simulators on. The gate's own
// rules are tested in scripts/loadgate.
func TestWorkflows_EveryMacJobThatStartsARunWaitsAtTheLoadGate(t *testing.T) {
	root := repoRootForWorkflows(t)
	const gate = "./.github/actions/load-gate"
	read := func(name string) workflow {
		src, err := os.ReadFile(filepath.Join(root, ".github", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		var w workflow
		if err := yaml.Unmarshal(src, &w); err != nil || len(w.Jobs) == 0 {
			t.Fatalf("%s: %v (%d jobs): this test is not reading it", name, err, len(w.Jobs))
		}
		return w
	}
	var waiting int
	for _, name := range []string{"ci.yml", "rigs.yml", "bisect.yml", "named-tests.yml"} {
		for key, job := range read(name).Jobs {
			var waits int
			for _, s := range job.Steps {
				if s.Uses == gate {
					waits++
				}
			}
			want := 0
			if job.RunsOn == macGuard && job.Needs == nil {
				want = 1
			}
			if waits != want {
				t.Errorf("%s %s waits at the Mac's load gate %d times, want %d (on the Mac: %v, needs: %v)", name, key, waits, want, job.RunsOn == macGuard, job.Needs)
			}
			waiting += want
		}
	}
	// ci.yml's gate job, rigs.yml's race, four shards and darwin, bisect.yml's
	// job and named-tests.yml's job.
	if waiting < 9 {
		t.Errorf("only %d jobs start a run on the Mac, want at least 9: this test is not reading the workflows", waiting)
	}
	var gated int
	for key, job := range read("app-tests.yml").Jobs {
		for _, s := range job.Steps {
			if s.Uses == gate {
				gated++
				if s.With["simulators"] != "true" {
					t.Errorf("app-tests.yml %s waits without simulators: it boots one", key)
				}
			}
		}
	}
	if gated != 1 {
		t.Errorf("app-tests.yml waits at the load gate %d times, want once", gated)
	}
	action, err := os.ReadFile(filepath.Join(root, ".github", "actions", "load-gate", "action.yml"))
	if err != nil {
		t.Fatalf("the load gate action is missing: %v", err)
	}
	var a struct {
		Runs struct {
			Steps []struct {
				If  string `yaml:"if"`
				Run string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"runs"`
	}
	if err := yaml.Unmarshal(action, &a); err != nil || len(a.Runs.Steps) != 1 {
		t.Fatalf("the action is not one step: %v", err)
	}
	s := a.Runs.Steps[0]
	if s.If != "runner.environment == 'self-hosted'" || len(s.Run) < 24 || s.Run[:24] != "go run ./scripts/loadgat" {
		t.Errorf("the action runs %q if %q; want the loadgate tool, on self-hosted runners only", s.Run, s.If)
	}
}
