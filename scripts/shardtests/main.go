// shardtests runs one shard of the full (non -short) test suite, and checks
// that the shards together ran every test exactly once (ini-bus5).
//
//	go run ./scripts/shardtests run -shards 3 -shard 1 -out shard1
//	go run ./scripts/shardtests run -race -profile -shards 3 -shard 1 -out shard1
//	go run ./scripts/shardtests census -shards 3 shard1 shard2 shard3
//
// -profile (off by default) writes, per package, a heap profile at the test
// binary's exit, its -json events and, where the package's TestMain reads
// INITECH_TEST_PROFILE, memory samples and a goroutine dump, into DIR/profile.
//
// # WHY THIS EXISTS
//
// CI's full suite (`make test-full`, `go test ./... -count=1`) was the long
// pole of every run, and every release cut gates on CI. Splitting it across
// runners makes the gate faster only if the split runs NOTHING LESS: a shard
// selector that silently misses a test is a gate with a hole in it, and a
// green run does not witness tests that never ran. So the split carries its
// own census, and the census reads what the shards ran, not what they meant to.
//
// # HOW A TEST FINDS ITS SHARD
//
// Every test, example and fuzz target `go test -list` reports, per package, is
// assigned to a shard by a stable hash of shardSalt plus "package.name". A new
// test therefore lands in exactly one shard by construction and existing tests
// never move. The salt only balances the shards: it is the one that spread the
// measured test durations most evenly (a few tests run 10-26s), and it is
// re-tuned the same way if a shard drifts past the target in shardSalt's
// comment.
// Each shard runs `go test -count=1 -json <pkg> -run '^(names)$'` per
// package: the semantics of make test-full (no -short, the default timeout),
// plus -json so each top-level result is a structured witness. The tool prints
// every event's output, so the log reads like -v. A result is read from the
// JSON event, never from the text: a test that prints a prompt with no newline
// glues "--- PASS" onto the prompt, and a line-start parser misses it (the
// census's first live run caught exactly that, eight tests in cmd). -json runs
// the binary in the same verbose mode as -v, and no test reads
// testing.Verbose, so it changes the output only.
//
// Ordinary shards run at most two packages at a time: internal/tui and a
// serial pass over the rest. Race and profile runs stay one package at a
// time. The shard waits for both sides before writing its census records.
//
// # WHAT THE CENSUS PROVES
//
// From each shard's record: every shard listed the same tests; the shards'
// selections are disjoint and together equal that list; and the tests that
// reported a result are exactly the ones selected, none missing and none
// twice. A shard that selects nothing fails on its own, never passes empty.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// testID names one test: its package import path and its top-level name.
type testID struct{ pkg, name string }

func (t testID) String() string { return t.pkg + " " + t.name }

// shardSalt balances the six shards. Chosen by summing each test's measured
// duration (each top-level test's result line in a push run's shard logs) per
// shard for every salt from 0 to 999 and keeping the one with the smallest
// maximum among those that leave no shard of this package's own fixture
// (TestA0..59, TestB0..59) empty at two to six shards: names that differ only
// in their last digits can all miss one shard under FNV-1a. "386:" split
// 389 s of tests as 54-74 s per shard (the five-shard "517:" had grown to
// 67-84 s). Re-tune it the same way when a full-suite shard runs past 90 s;
// any value is correct, since the census proves the partition whatever the
// salt.
const shardSalt = "386:"

// shardOf returns the 1-based shard of t among n shards. It takes the shard
// from the hash's HIGH bits (multiply, then shift): FNV-1a's low bits mix
// poorly, so h % 4 depends only on the low two bits of each byte, and every
// salt gave the same four-way split up to relabelling (110 s against 57 s).
func shardOf(t testID, n int) int {
	h := fnv.New32a()
	io.WriteString(h, shardSalt+t.pkg+"."+t.name)
	return int(uint64(h.Sum32())*uint64(n)>>32) + 1
}

// runnable matches the top-level names go test -run selects: tests, examples
// and fuzz targets (whose seed corpus runs without -fuzz). Benchmarks run only
// under -bench, which make test-full does not pass.
var runnable = regexp.MustCompile(`^(Test|Example|Fuzz)[A-Za-z0-9_]*$`)

// parseList reads `go test -list '.*' ./...` output: each package's names
// come before its "ok" line.
func parseList(r io.Reader) ([]testID, error) {
	var out, pending []testID
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case runnable.MatchString(line):
			pending = append(pending, testID{name: line})
		case strings.HasPrefix(line, "ok  \t") || strings.HasPrefix(line, "ok \t"):
			f := strings.Fields(line)
			if len(f) < 2 {
				return nil, fmt.Errorf("unreadable list line %q", line)
			}
			for _, t := range pending {
				out = append(out, testID{pkg: f[1], name: t.name})
			}
			pending = nil
		case strings.HasPrefix(line, "FAIL"):
			return nil, fmt.Errorf("listing failed: %s", line)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(pending) > 0 {
		return nil, fmt.Errorf("%d names listed with no package line after them", len(pending))
	}
	return out, nil
}

// selectShard returns the tests of shard k among n, grouped by package.
func selectShard(all []testID, n, k int) map[string][]string {
	sel := map[string][]string{}
	for _, t := range all {
		if shardOf(t, n) == k {
			sel[t.pkg] = append(sel[t.pkg], t.name)
		}
	}
	return sel
}

// testArgs is the go test command for one package of a shard: make
// test-full's semantics, -json for the witness events, never -short.
//
// race adds the race detector and -p 1, with timeout as the per-package bound:
// the rigs' race job runs the shards one after another, so no two race test
// binaries are alive at once and each holds only its shard's tests.
func testArgs(pkg string, names []string, race bool, timeout string) []string {
	a := []string{"test", "-count=1", "-json"}
	if race {
		a = append(a, "-race", "-p", "1")
	}
	if timeout != "" {
		a = append(a, "-timeout", timeout)
	}
	return append(a, pkg, "-run", "^("+strings.Join(names, "|")+")$")
}

// profileEnvVar names the file prefix a package's TestMain writes its memory
// samples and exit goroutine dump to; set only under -profile (ini-jr08).
const profileEnvVar = "INITECH_TEST_PROFILE"

// profilePrefix is the file prefix for pkg's profiles under a shard's record.
func profilePrefix(outDir, pkg string) string {
	return filepath.Join(outDir, "profile", strings.ReplaceAll(pkg, "/", "_"))
}

// withProfile adds a heap profile at prefix.heap.pprof to a's go test,
// keeping the package and the selector last.
func withProfile(a []string, prefix string) []string {
	head := append([]string(nil), a[:len(a)-3]...)
	head = append(head, "-memprofile", prefix+".heap.pprof")
	return append(head, a[len(a)-3:]...)
}

// profileEnv is the variable that tells the test binary where to write.
func profileEnv(prefix string) string { return profileEnvVar + "=" + prefix }

// shardCommandArgs is a package's go test args, with the heap profile when
// prefix is set; with it empty they are exactly testArgs'.
func shardCommandArgs(pkg string, names []string, race bool, timeout, prefix string) []string {
	a := testArgs(pkg, names, race, timeout)
	if prefix == "" {
		return a
	}
	return withProfile(a, prefix)
}

// shardCommandEnv is what -profile adds to the test binary's environment:
// nothing when prefix is empty.
func shardCommandEnv(prefix string) []string {
	if prefix == "" {
		return nil
	}
	return []string{profileEnv(prefix)}
}

// testEvent is the part of a go test -json event the tool reads.
type testEvent struct {
	Action string
	Test   string
	Output string
}

// relay copies go test -json events from r: every event's output to w, so
// the log reads like -v, and returns the top-level tests that reported a
// result (pass, fail or skip) and, apart, those whose result was fail.
// Subtests ("Parent/sub") are not top-level.
func relay(r io.Reader, w io.Writer) (names, failed []string) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<24)
	for sc.Scan() {
		var ev testEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			fmt.Fprintln(w, sc.Text()) // not an event: pass it through
			continue
		}
		io.WriteString(w, ev.Output)
		switch ev.Action {
		case "pass", "fail", "skip":
			if ev.Test != "" && !strings.Contains(ev.Test, "/") {
				names = append(names, ev.Test)
				if ev.Action == "fail" {
					failed = append(failed, ev.Test)
				}
			}
		}
	}
	return names, failed
}

func writeIDs(path string, ids []testID) error {
	lines := make([]string, len(ids))
	for i, t := range ids {
		lines[i] = t.String()
	}
	sort.Strings(lines)
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func readIDs(path string) ([]testID, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []testID
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 {
			return nil, fmt.Errorf("%s: unreadable line %q", path, line)
		}
		out = append(out, testID{f[0], f[1]})
	}
	return out, nil
}

// record is what one shard leaves for the census. failed holds the
// top-level tests that failed, and "<pkg> (package)" for a package that
// failed with no failing test (a build error, a panic outside a test).
type record struct {
	dir                             string
	all, selected, executed, failed []testID
}

// packageFailure names a package that failed with no failing test of its own.
const packageFailure = "(package)"

func readRecord(dir string) (record, error) {
	r := record{dir: dir}
	var err error
	if r.all, err = readIDs(filepath.Join(dir, "all.txt")); err != nil {
		return r, err
	}
	if r.selected, err = readIDs(filepath.Join(dir, "selected.txt")); err != nil {
		return r, err
	}
	if r.executed, err = readIDs(filepath.Join(dir, "executed.txt")); err != nil {
		return r, err
	}
	r.failed, err = readIDs(filepath.Join(dir, "failed.txt"))
	return r, err
}

// failures is every failed test across the records, sorted, one per line as
// "<package> <test>": what a run's summary lists, so a test that fails on
// several runs shows by its name.
func failures(recs []record) []string {
	var out []string
	for _, r := range recs {
		for _, t := range r.failed {
			out = append(out, t.String())
		}
	}
	sort.Strings(out)
	return out
}

// summarize writes the run's failed tests as Markdown for
// $GITHUB_STEP_SUMMARY: a line saying none failed, or one per test.
func summarize(w io.Writer, failed []string) {
	if len(failed) == 0 {
		fmt.Fprintln(w, "### Failed tests: none")
		return
	}
	fmt.Fprintf(w, "### Failed tests: %d\n\n", len(failed))
	for _, f := range failed {
		fmt.Fprintf(w, "- `%s`\n", f)
	}
}

// census checks the shards' records against each other. It returns every
// problem found, not just the first.
func census(recs []record) []string {
	var probs []string
	if len(recs) == 0 {
		return []string{"no shard records"}
	}
	key := func(ids []testID) string {
		s := make([]string, len(ids))
		for i, t := range ids {
			s[i] = t.String()
		}
		sort.Strings(s)
		return strings.Join(s, "\n")
	}
	want := key(recs[0].all)
	all := map[testID]bool{}
	for _, t := range recs[0].all {
		all[t] = true
	}
	if len(all) == 0 {
		probs = append(probs, "the full test list is empty")
	}
	selectedBy := map[testID][]string{}
	ranIn := map[testID][]string{}
	for _, r := range recs {
		if key(r.all) != want {
			probs = append(probs, fmt.Sprintf("%s listed a different set of tests than %s", r.dir, recs[0].dir))
		}
		if len(r.selected) == 0 {
			probs = append(probs, fmt.Sprintf("%s selected no tests", r.dir))
		}
		for _, t := range r.selected {
			selectedBy[t] = append(selectedBy[t], r.dir)
		}
		for _, t := range r.executed {
			ranIn[t] = append(ranIn[t], r.dir)
		}
	}
	var lines []string
	for t := range all {
		switch n := len(selectedBy[t]); {
		case n == 0:
			lines = append(lines, "selected by no shard: "+t.String())
		case n > 1:
			lines = append(lines, fmt.Sprintf("selected by %d shards (%s): %s", n, strings.Join(selectedBy[t], ", "), t))
		}
		switch n := len(ranIn[t]); {
		case n == 0 && len(selectedBy[t]) > 0:
			lines = append(lines, "selected but never reported a result: "+t.String())
		case n > 1:
			lines = append(lines, fmt.Sprintf("ran %d times (%s): %s", n, strings.Join(ranIn[t], ", "), t))
		}
	}
	for t := range selectedBy {
		if !all[t] {
			lines = append(lines, "selected but not in the full list: "+t.String())
		}
	}
	for t := range ranIn {
		if !all[t] {
			lines = append(lines, "ran but not in the full list: "+t.String())
		}
	}
	sort.Strings(lines)
	return append(probs, lines...)
}

func listAll(pkgs []string) ([]testID, error) {
	args := append([]string{"test", "-list", ".*"}, pkgs...)
	cmd := exec.Command("go", args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		os.Stdout.Write(out.Bytes())
		return nil, fmt.Errorf("go test -list: %w", err)
	}
	return parseList(&out)
}

func runShard(args []string) error {
	return runShardWith(args, os.Stdout, listAll, testPackage)
}

func runShardWith(args []string, out io.Writer, list func([]string) ([]testID, error), test func([]string, string, io.Writer) packageResult) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	n := fs.Int("shards", 0, "number of shards")
	k := fs.Int("shard", 0, "this shard, 1-based")
	outDir := fs.String("out", "", "directory for this shard's record")
	race := fs.Bool("race", false, "run under the race detector, one package at a time (-p 1)")
	timeout := fs.String("timeout", "", "go test -timeout for each package")
	profile := fs.Bool("profile", false, "write each package's heap profile, -json events, memory samples and exit goroutine dump to DIR/profile (off by default)")
	fs.Parse(args)
	if *n < 1 || *k < 1 || *k > *n || *outDir == "" {
		return errors.New("run needs -shards N -shard K (1..N) -out DIR")
	}
	if strings.Contains(os.Getenv("GOFLAGS"), "short") {
		return fmt.Errorf("GOFLAGS=%q would make every shard -short; the full suite never runs -short", os.Getenv("GOFLAGS"))
	}
	pkgs := fs.Args()
	if len(pkgs) == 0 {
		pkgs = []string{"./..."}
	}
	all, err := list(pkgs)
	if err != nil {
		return err
	}
	sel := selectShard(all, *n, *k)
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	var selected, executed, failedTests []testID
	var failed []string
	order := make([]string, 0, len(sel))
	for pkg := range sel {
		order = append(order, pkg)
	}
	sort.Strings(order)
	serial := *race || *profile || strings.Contains(os.Getenv("GOFLAGS"), "-race")
	results, logErr := runPackages(order, serial, out, func(pkg string, log io.Writer) packageResult {
		names := sel[pkg]
		prefix := ""
		if *profile {
			abs, err := filepath.Abs(*outDir)
			if err != nil {
				return packageResult{err: err}
			}
			prefix = profilePrefix(abs, pkg)
			if err := os.MkdirAll(filepath.Dir(prefix), 0o755); err != nil {
				return packageResult{err: err}
			}
		}
		a := shardCommandArgs(pkg, names, *race, *timeout, prefix)
		fmt.Fprintf(log, "SHARD %d/%d: go %s  [%d tests]\n", *k, *n, strings.Join(a[:len(a)-1], " ")+" '^(...)$'", len(names))
		return test(a, prefix, log)
	})
	for i, pkg := range order {
		for _, name := range sel[pkg] {
			selected = append(selected, testID{pkg, name})
		}
		for _, name := range results[i].ran {
			executed = append(executed, testID{pkg, name})
		}
		for _, name := range results[i].failed {
			failedTests = append(failedTests, testID{pkg, name})
		}
		if err := results[i].err; err != nil {
			failed = append(failed, fmt.Sprintf("%s (%s)", pkg, strings.ReplaceAll(err.Error(), "\n", ", ")))
			if len(results[i].failed) == 0 {
				failedTests = append(failedTests, testID{pkg, packageFailure})
			}
		}
	}
	for path, ids := range map[string][]testID{"all.txt": all, "selected.txt": selected, "executed.txt": executed, "failed.txt": failedTests} {
		if err := writeIDs(filepath.Join(*outDir, path), ids); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "SHARD %d/%d: %d of %d tests selected, %d reported a result, %d package(s) failed\n",
		*k, *n, len(selected), len(all), len(executed), len(failed))
	if len(selected) == 0 {
		return fmt.Errorf("shard %d/%d selected no tests: a shard never passes empty", *k, *n)
	}
	if len(failed) > 0 {
		if logErr != nil {
			return fmt.Errorf("failing package(s): %s, writing shard log: %w", strings.Join(failed, ", "), logErr)
		}
		return fmt.Errorf("failing package(s): %s", strings.Join(failed, ", "))
	}
	return logErr
}

func runCensus(args []string) error {
	fs := flag.NewFlagSet("census", flag.ExitOnError)
	n := fs.Int("shards", 0, "number of shards expected")
	fs.Parse(args)
	dirs := fs.Args()
	if *n < 1 || len(dirs) != *n {
		return fmt.Errorf("census needs -shards N and exactly N record directories, got %d", len(dirs))
	}
	var recs []record
	for _, d := range dirs {
		r, err := readRecord(d)
		if err != nil {
			return fmt.Errorf("shard record %s: %w", d, err)
		}
		recs = append(recs, r)
	}
	// The witness: every test and the shard that ran it.
	shardOfID := map[testID]string{}
	for _, r := range recs {
		fmt.Printf("CENSUS %s: %d selected, %d reported a result\n", r.dir, len(r.selected), len(r.executed))
		for _, t := range r.executed {
			shardOfID[t] = r.dir
		}
	}
	lines := make([]string, 0, len(recs[0].all))
	for _, t := range recs[0].all {
		lines = append(lines, fmt.Sprintf("  %-12s %s", shardOfID[t], t))
	}
	sort.Strings(lines)
	fmt.Println(strings.Join(lines, "\n"))
	// The run's failures by test name, on every run, green or red (ini-2jrh):
	// in the log and, on GitHub, in the run's summary.
	failed := failures(recs)
	fmt.Printf("FAILED TESTS: %d\n", len(failed))
	for _, f := range failed {
		fmt.Println("  FAILED", f)
	}
	var sum strings.Builder
	summarize(&sum, failed)
	if err := appendFile("GITHUB_STEP_SUMMARY", sum.String()+"\n"); err != nil {
		return err
	}
	probs := census(recs)
	if len(probs) > 0 {
		for _, p := range probs {
			fmt.Println("CENSUS FAIL:", p)
		}
		return fmt.Errorf("the shards did not run every test exactly once (%d problem(s))", len(probs))
	}
	fmt.Printf("CENSUS OK: %d tests, each selected by exactly one of %d shards and run exactly once\n", len(recs[0].all), *n)
	return nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: shardtests run|census|tip|starttip|timing|bisect|named ...")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = runShard(os.Args[2:])
	case "census":
		err = runCensus(os.Args[2:])
	case "tip":
		err = runTip(os.Args[2:])
	case "starttip":
		err = runStartTip(os.Args[2:])
	case "timing":
		err = runTiming(os.Args[2:])
	case "bisect":
		err = runBisect(os.Args[2:])
	case "named":
		err = runNamed(os.Args[2:])
	default:
		err = fmt.Errorf("unknown mode %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "shardtests:", err)
		os.Exit(1)
	}
}
