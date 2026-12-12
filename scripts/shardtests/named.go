package main

// `shardtests named` reports a named-tests run (named-tests.yml, ini-58b3):
// a seat runs a few named tests of one package on a pushed commit on the
// shared Mac's runners. It reads `go test -json` on stdin, prints the output
// as -v would, and writes the run's summary: PASS or FAIL, the commit, the
// package, the flags, and each top-level test with its result and time.
//
// A named-tests run is never the full-suite green (scripts/cigreen reads
// ci.yml's runs alone). And a selector that matched no test is a failure,
// never a green: `go test -run` exits 0 when it runs nothing.

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// namedEvent is one go test -json event, with the time a result carries.
type namedEvent struct {
	Action  string
	Package string
	Test    string
	Output  string
	Elapsed float64
}

// namedResult is one top-level test's result.
type namedResult struct {
	name, action string
	elapsed      float64
}

// readNamed relays the events' output to w and returns each top-level test's
// result in the order they finished, and whether a package failed.
func readNamed(r io.Reader, w io.Writer) ([]namedResult, bool) {
	var results []namedResult
	var pkgFailed bool
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<24)
	for sc.Scan() {
		var ev namedEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			fmt.Fprintln(w, sc.Text())
			continue
		}
		io.WriteString(w, ev.Output)
		switch ev.Action {
		case "pass", "fail", "skip":
			if ev.Test == "" {
				pkgFailed = pkgFailed || ev.Action == "fail"
			} else if !strings.Contains(ev.Test, "/") {
				results = append(results, namedResult{ev.Test, ev.Action, ev.Elapsed})
			}
		}
	}
	return results, pkgFailed
}

// namedVerdict is the run's answer: nil when every named test passed or
// skipped and at least one ran; otherwise why not.
func namedVerdict(results []namedResult, pkgFailed bool, goFailed bool) error {
	var failed []string
	ran := 0
	for _, r := range results {
		if r.action == "fail" {
			failed = append(failed, r.name)
		}
		if r.action != "skip" {
			ran++
		}
	}
	switch {
	case len(failed) > 0:
		return fmt.Errorf("%d named test(s) failed: %s", len(failed), strings.Join(failed, ", "))
	case pkgFailed || goFailed:
		return errors.New("the package failed with no failing test (a build error, or a panic outside a test)")
	case ran == 0:
		return errors.New("no test matched -run, or every match skipped: nothing was proved")
	}
	return nil
}

// namedSummary is the run summary as Markdown.
func namedSummary(sha, pkg, flags string, results []namedResult, verdict error) string {
	var b strings.Builder
	word := "PASS"
	if verdict != nil {
		word = "FAIL"
	}
	fmt.Fprintf(&b, "### Named tests: %s\n\n", word)
	fmt.Fprintf(&b, "Commit `%s`, package `%s`, flags `%s`. Never the full-suite green.\n\n", sha, pkg, flags)
	if verdict != nil {
		fmt.Fprintf(&b, "%v\n\n", verdict)
	}
	if len(results) > 0 {
		fmt.Fprintf(&b, "| test | result | time |\n|---|---|---|\n")
		for _, r := range results {
			fmt.Fprintf(&b, "| %s | %s | %.2fs |\n", r.name, r.action, r.elapsed)
		}
	}
	return b.String()
}

// runNamed reads go test -json on stdin; -go-exit is go test's own exit code.
func runNamed(args []string) error {
	fs := flag.NewFlagSet("named", flag.ExitOnError)
	sha := fs.String("sha", "", "the commit tested")
	pkg := fs.String("package", "", "the package tested")
	flags := fs.String("flags", "", "the go test flags, for the summary")
	goExit := fs.Int("go-exit", -1, "go test's exit code")
	fs.Parse(args)
	if *sha == "" || *pkg == "" || *goExit < 0 {
		return errors.New("named needs -sha, -package and -go-exit")
	}
	results, pkgFailed := readNamed(os.Stdin, os.Stdout)
	verdict := namedVerdict(results, pkgFailed, *goExit != 0)
	summary := namedSummary(*sha, *pkg, *flags, results, verdict)
	fmt.Print(summary)
	if err := appendFile("GITHUB_STEP_SUMMARY", summary+"\n"); err != nil {
		return err
	}
	return verdict
}
