package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The app workflow only runs Go in the load gate. Its app builds and the
// release workflow must not inherit a new build flag.
func TestTrimpath_OnlyQAGoJobs(t *testing.T) {
	for _, file := range []string{"ci.yml", "rigs.yml", "named-tests.yml", "bisect.yml", "app-tests.yml", "release.yml"} {
		w := readWorkflow(t, file)
		seen := 0
		for name, job := range w.Jobs {
			for _, step := range job.Steps {
				flags := w.Env["GOFLAGS"]
				if v, ok := job.Env["GOFLAGS"]; ok {
					flags = v
				}
				if v, ok := step.Env["GOFLAGS"]; ok {
					flags = v
				}
				want := file != "release.yml" && (file != "app-tests.yml" || step.Uses == "./.github/actions/load-gate")
				if want {
					seen++
				}
				if slices.Contains(strings.Fields(flags), "-trimpath") != want {
					t.Errorf("%s %s %s GOFLAGS=%q, want -trimpath=%v", file, name, step.Uses, flags, want)
					break
				}
			}
		}
		if file != "release.yml" && seen == 0 {
			t.Errorf("%s: expected workflow steps missing", file)
		}
	}
}

// Only the explicit '+' probe recipes run under make -n. Check the environment
// of a prerequisite as well as the caller's flags on unrelated goals.
func TestTrimpath_CheckFastKeepsCallerFlags(t *testing.T) {
	const probe = `include Makefile
check-fast: probe-check
test: probe-test
release: probe-release
probe-check probe-test probe-release:
	+@echo "probe $@=$$GOFLAGS"
`
	for _, flags := range []string{"", "-run=TestExample", "-trimpath -p=2"} {
		cmd := exec.Command("make", "-n", "-f", "-", "GOFLAGS="+flags, "check-fast", "test", "release")
		cmd.Dir = repoRootForWorkflows(t)
		cmd.Stdin = strings.NewReader(probe)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"check", "test", "release"} {
			want := flags
			if name == "check" && !strings.Contains(flags, "-trimpath") {
				want = strings.TrimSpace(flags + " -trimpath")
			}
			if !strings.Contains(string(out), "\nprobe probe-"+name+"="+want+"\n") {
				t.Errorf("GOFLAGS=%q: %s did not export %q", flags, name, want)
			}
		}
	}
}
