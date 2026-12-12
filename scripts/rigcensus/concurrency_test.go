package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// tipOnlyGroup is the only concurrency group ci.yml may use (ini-2jrh).
// Scheduled tip runs resolve to one shared group per workflow, so at most one
// tip run runs and the newest waits; every other run (release/** pushes, pull
// requests, dispatch) resolves to its own run id and is never cancelled or
// replaced. GitHub drops an older pending run in a shared group even with
// cancel-in-progress off, so a per-run group is the only way to never cancel:
// a release gate's run must never be dropped.
const tipOnlyGroup = "${{ github.workflow }}-${{ github.event_name == 'schedule' && 'tip' || github.run_id }}"

// TestWorkflows_OnlyTipRunsShareAConcurrencyGroup fences the release gate
// against a cancelled run: a release-branch or tag run that a concurrency group
// could cancel leaves the cut with no CI or rig evidence. ci.yml must carry
// exactly the tip-only group with cancel-in-progress off (ini-c5a.7, ini-2jrh):
// a started tip run always finishes and the next waits behind it. rigs.yml carries one literal group for
// every run, so at most one rigs run is on the workbench at a time (the chief of staff's
// condition), also with cancel off. release.yml, which builds and publishes a
// tag, must carry no concurrency at all.
func TestWorkflows_OnlyTipRunsShareAConcurrencyGroup(t *testing.T) {
	root := repoRoot(t)
	type concurrency struct {
		Group            string `yaml:"group"`
		CancelInProgress bool   `yaml:"cancel-in-progress"`
	}
	read := func(name string) (*concurrency, int) {
		raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		var wf struct {
			Concurrency *concurrency           `yaml:"concurrency"`
			Jobs        map[string]interface{} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &wf); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return wf.Concurrency, len(wf.Jobs)
	}
	for name, cancel := range map[string]bool{"ci.yml": false} {
		c, jobs := read(name)
		if jobs == 0 {
			t.Fatalf("%s: no jobs parsed -- the fence is reading nothing", name)
		}
		switch {
		case c == nil:
			t.Errorf("%s: no concurrency block; overlapping tip runs would queue on the self-hosted runners", name)
		case c.Group != tipOnlyGroup:
			t.Errorf("%s: concurrency group is %q; want %q so only tip runs share a group", name, c.Group, tipOnlyGroup)
		case c.CancelInProgress != cancel:
			t.Errorf("%s: cancel-in-progress is %v, want %v", name, c.CancelInProgress, cancel)
		}
	}
	if c, jobs := read("rigs.yml"); jobs == 0 {
		t.Fatal("rigs.yml: no jobs parsed -- the fence is reading nothing")
	} else if c == nil || c.Group == "" || strings.Contains(c.Group, "${{") || c.CancelInProgress {
		t.Errorf("rigs.yml: concurrency %+v; want one literal group for every run with cancel-in-progress off: at most one rigs run at a time", c)
	}
	// app-tests.yml: one group per ref, so a run pending on a branch is never
	// replaced by a push to main or another branch. GitHub keeps one pending
	// run per group, which is why one group for every ref lost runs. The host
	// lock in sim-test.sh, not this group, keeps one simulator at a time. A
	// started run always finishes.
	if c, jobs := read("app-tests.yml"); jobs == 0 {
		t.Fatal("app-tests.yml: no jobs parsed -- the fence is reading nothing")
	} else if c == nil || c.Group != "app-sim-${{ github.ref }}" || c.CancelInProgress {
		t.Errorf("app-tests.yml: concurrency %+v; want group app-sim-${{ github.ref }} with cancel-in-progress off: one group across refs replaces a pending run on another ref, with no notice", c)
	}
	if c, jobs := read("release.yml"); jobs == 0 {
		t.Fatal("release.yml: no jobs parsed -- the fence is reading nothing")
	} else if c != nil {
		t.Errorf("release.yml: has concurrency %+v; a tag's release run must never be cancelled or replaced", *c)
	}
}
