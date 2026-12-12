package main

// Bisect a red tip run (ini-2jrh, pre-mortem (a)): shipper owns the bisect
// from the first red tip run and names the commit within one more run. The
// red run's summary names its failed tests; bisect.yml dispatches
// `shardtests bisect`, which runs just those tests at the last green full
// run's commit and at every commit after it up to the red one, oldest first,
// and names the first commit where they fail. One run of bisect.yml is the
// one more run.

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

// bisectCap bounds the commits one bisect run tests: tip runs come at most
// every ten minutes, so a red one follows a handful of landings.
const bisectCap = 40

var (
	testNames = regexp.MustCompile(`^[A-Za-z0-9_]+(\|[A-Za-z0-9_]+)*$`)
	pkgPath   = regexp.MustCompile(`^\./[A-Za-z0-9_./-]*$`)
	shaLike   = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
)

// step is one tested commit.
type step struct {
	sha, subject string
	failed       bool
}

// firstBad names the first failing commit after a passing good commit.
// steps[0] is good. It refuses an answer it cannot stand behind: the good
// commit failing (the tests fail without the range: a flake or the host), or
// nothing failing (the red did not reproduce).
func firstBad(steps []step) (step, error) {
	if len(steps) < 2 {
		return step{}, errors.New("nothing to bisect: no commit after the good one")
	}
	if steps[0].failed {
		return step{}, fmt.Errorf("the tests fail at the good commit %s too: not a regression in this range (a flake or the host)", short(steps[0].sha))
	}
	for _, s := range steps[1:] {
		if s.failed {
			return s, nil
		}
	}
	return step{}, errors.New("the tests passed at every commit up to the red one: the red did not reproduce (a flake)")
}

func gitOut(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	return strings.TrimSpace(string(out)), err
}

func runBisect(args []string) error {
	fs := flag.NewFlagSet("bisect", flag.ExitOnError)
	good := fs.String("good", "", "the last green full run's commit")
	bad := fs.String("bad", "", "the red tip run's commit")
	tests := fs.String("tests", "", "the failed top-level tests, Name|Name")
	fs.Parse(args)
	pkgs := fs.Args()
	switch {
	case !shaLike.MatchString(*good) || !shaLike.MatchString(*bad):
		return errors.New("bisect needs -good and -bad commits (hex shas)")
	case !testNames.MatchString(*tests):
		return errors.New("bisect needs -tests as test names joined by |")
	case len(pkgs) == 0:
		return errors.New("bisect needs the failed tests' packages (./path ...)")
	}
	for _, p := range pkgs {
		if !pkgPath.MatchString(p) {
			return fmt.Errorf("package %q is not a ./path", p)
		}
	}
	if exec.Command("git", "merge-base", "--is-ancestor", *good, *bad).Run() != nil {
		return fmt.Errorf("%s is not an ancestor of %s", *good, *bad)
	}
	revs, err := gitOut("rev-list", "--reverse", "--first-parent", *good+".."+*bad)
	if err != nil {
		return err
	}
	commits := append([]string{*good}, strings.Fields(revs)...)
	if len(commits)-1 > bisectCap {
		return fmt.Errorf("%d commits between good and bad, more than %d: narrow the range", len(commits)-1, bisectCap)
	}
	var steps []step
	for _, c := range commits {
		if err := exec.Command("git", "checkout", "-q", "--detach", c).Run(); err != nil {
			return fmt.Errorf("checkout %s: %w", short(c), err)
		}
		subject, _ := gitOut("log", "-1", "--format=%s", c)
		cmd := exec.Command("go", append([]string{"test", "-count=1", "-run", "^(" + *tests + ")$"}, pkgs...)...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		failed := cmd.Run() != nil
		fmt.Printf("BISECT %s %s: %s\n", short(c), map[bool]string{true: "FAIL", false: "pass"}[failed], subject)
		steps = append(steps, step{c, subject, failed})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "### Bisect %s..%s: `%s`\n\n", short(*good), short(*bad), *tests)
	for _, s := range steps {
		fmt.Fprintf(&b, "- %s %s: %s\n", short(s.sha), map[bool]string{true: "FAIL", false: "pass"}[s.failed], s.subject)
	}
	culprit, verdict := firstBad(steps)
	if verdict == nil {
		fmt.Fprintf(&b, "\n**FIRST BAD %s** %s\n", culprit.sha, culprit.subject)
	} else {
		fmt.Fprintf(&b, "\n**No commit named:** %v\n", verdict)
	}
	fmt.Print(b.String())
	if err := appendFile("GITHUB_STEP_SUMMARY", b.String()+"\n"); err != nil {
		return err
	}
	if verdict != nil {
		return verdict
	}
	fmt.Printf("FIRST BAD %s %s\n", culprit.sha, culprit.subject)
	return nil
}
