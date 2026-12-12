package main

import (
	"fmt"
	"strings"
	"testing"
)

func ev(action, test, output string, elapsed float64) string {
	return fmt.Sprintf(`{"Action":%q,"Package":"example.com/a","Test":%q,"Output":%q,"Elapsed":%g}`, action, test, output, elapsed) + "\n"
}

// ini-58b3: a named-tests run reports each top-level test's result and time,
// and fails on a failing test, a failed package, or a selector that ran
// nothing (go test exits 0 when -run matches no test).
func TestNamed_ReportsEachTestAndFailsWhenNothingWasProved(t *testing.T) {
	in := ev("run", "TestA", "", 0) + ev("output", "TestA", "--- PASS: TestA (0.12s)\n", 0) + ev("pass", "TestA", "", 0.12) +
		ev("pass", "TestA/sub", "", 0.01) + ev("fail", "TestB", "", 1.5) + ev("skip", "TestC", "", 0) + ev("fail", "", "", 1.7)
	var shown strings.Builder
	results, pkgFailed := readNamed(strings.NewReader(in), &shown)
	if len(results) != 3 || !pkgFailed || !strings.Contains(shown.String(), "--- PASS: TestA (0.12s)") {
		t.Fatalf("results %v, package failed %v, shown %q", results, pkgFailed, shown.String())
	}
	v := namedVerdict(results, pkgFailed, true)
	if v == nil || !strings.Contains(v.Error(), "TestB") {
		t.Fatalf("verdict %v, want TestB named as failed", v)
	}
	sum := namedSummary("abcdef01", "./internal/x", "-race", results, v)
	for _, w := range []string{"### Named tests: FAIL", "Never the full-suite green", "| TestA | pass | 0.12s |", "| TestB | fail | 1.50s |", "| TestC | skip | 0.00s |"} {
		if !strings.Contains(sum, w) {
			t.Errorf("summary lacks %q:\n%s", w, sum)
		}
	}
	for name, c := range map[string]struct {
		results           []namedResult
		pkgFailed, goFail bool
		pass              bool
	}{
		"every named test passed":        {[]namedResult{{"TestA", "pass", 0.1}}, false, false, true},
		"no test matched (feed nothing)": {nil, false, false, false},
		"only skips":                     {[]namedResult{{"TestA", "skip", 0}}, false, false, false},
		"a build error, no test result":  {nil, true, true, false},
		"go failed with tests passing":   {[]namedResult{{"TestA", "pass", 0.1}}, false, true, false},
	} {
		if got := namedVerdict(c.results, c.pkgFailed, c.goFail) == nil; got != c.pass {
			t.Errorf("%s: pass=%v, want %v", name, got, c.pass)
		}
	}
}
