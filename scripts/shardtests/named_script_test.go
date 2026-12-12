package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// namedRepo is a throwaway git repository with one Go package (./pkg) and its
// head commit, so scripts/named-tests.sh can check out commits without
// touching this clone.
func namedRepo(t *testing.T) (dir, head string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg", "a.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-q", "-m", "fixture")
	return dir, git("rev-parse", "HEAD")
}

// runNamedScript runs scripts/named-tests.sh <mode> in dir with env.
func runNamedScript(t *testing.T, dir, mode string, env map[string]string) (string, int) {
	t.Helper()
	script, err := filepath.Abs(filepath.Join("..", "named-tests.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", script, mode)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

// AC2 of ini-58b3: each bad input is refused in one line, exit 1, before any
// go command runs (check runs none), and never echoed back.
func TestNamedScript_CheckRefusesEachBadInputInOneLine(t *testing.T) {
	dir, head := namedRepo(t)
	good := func() map[string]string {
		return map[string]string{"SHA": head[:10], "PKG": "./pkg", "TESTS": "^(TestA|TestB)$", "SHORT": "false", "RACE": "true"}
	}
	out, code := runNamedScript(t, dir, "check", good())
	if code != 0 || !strings.Contains(out, head) {
		t.Fatalf("good inputs: exit %d:\n%s", code, out)
	}
	for name, c := range map[string]struct{ key, value, want string }{
		"a non-hex sha":               {"SHA", "main", "7 to 40 lowercase hex"},
		"an unknown sha":              {"SHA", "deadbeefdeadbeef", "does not name a commit"},
		"a package outside the repo":  {"PKG", "/etc", "./path inside the repository"},
		"a package climbing out":      {"PKG", "./pkg/../../x", "must not leave"},
		"a package with no Go files":  {"PKG", "./nope", "no Go files"},
		"a shell word in the package": {"PKG", "./pkg;id", "./path inside"},
		"an empty -run":               {"TESTS", "", "is empty"},
		"a two-line -run":             {"TESTS", "TestA\nTestB", "one line"},
		"short not a boolean":         {"SHORT", "yes", "short must be"},
		"race not a boolean":          {"RACE", "1", "race must be"},
	} {
		env := good()
		env[c.key] = c.value
		out, code := runNamedScript(t, dir, "check", env)
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if code != 1 || len(lines) != 1 || !strings.HasPrefix(lines[0], "::error::named tests: ") || !strings.Contains(out, c.want) {
			t.Errorf("%s: exit %d, want 1 and one ::error:: line naming %q:\n%s", name, code, c.want, out)
		}
		if c.value != "" && len(c.value) > 3 && strings.Contains(out, c.value) {
			t.Errorf("%s: the refusal echoes the refused value:\n%s", name, out)
		}
	}
}

// A large package passes the check (the ini-58b3 bug eng24 hit on
// ./internal/tui): its file list is far over a pipe's buffer, so a listing
// piped into a reader that stops at the first match dies of SIGPIPE, and
// pipefail turned that into a refusal.
func TestNamedScript_CheckAcceptsAPackageWhoseListingOverflowsAPipe(t *testing.T) {
	dir, _ := namedRepo(t)
	big := filepath.Join(dir, "big")
	if err := os.MkdirAll(big, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2500; i++ { // about 200 KB of names; a pipe holds 64 KB at most
		name := fmt.Sprintf("a%04d_%s.go", i, strings.Repeat("x", 70))
		if err := os.WriteFile(filepath.Join(big, name), []byte("package big\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "big"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "big"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	head, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	out, code := runNamedScript(t, dir, "check", map[string]string{
		"SHA": strings.TrimSpace(string(head)), "PKG": "./big", "TESTS": "TestA", "SHORT": "false", "RACE": "false"})
	if code != 0 {
		t.Fatalf("a package of 2500 files: exit %d, want 0:\n%s", code, out)
	}
}

// AC2's last case: a -run value carrying shell metacharacters reaches go test
// as one quoted argument and does nothing else. A fake go records its
// arguments; nothing the value spells runs.
func TestNamedScript_RunPassesTheRunValueAsOneInertArgument(t *testing.T) {
	dir, head := namedRepo(t)
	bin := t.TempDir()
	marker := filepath.Join(bin, "pwned")
	args := filepath.Join(bin, "go-args")
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/bash\nprintf '%s\\n' \"$@\" > \""+args+"\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(bin, "reporter")
	if err := os.WriteFile(tool, []byte("#!/bin/bash\necho reporter \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	evil := "TestA$(touch " + marker + ")`touch " + marker + "`;touch " + marker
	env := map[string]string{"SHA": head, "FULL": head, "TOOL": tool, "PKG": "./pkg", "TESTS": evil, "SHORT": "true", "RACE": "false"}
	cmdPath := os.Getenv("PATH")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+cmdPath)
	out, code := runNamedScript(t, dir, "run", env)
	if code != 0 {
		t.Fatalf("run: exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the -run value ran a command")
	}
	got, err := os.ReadFile(args)
	if err != nil {
		t.Fatalf("go was not run: %v\n%s", err, out)
	}
	want := strings.Join([]string{"test", "-count=1", "-json", "-short", "-run", evil, "./pkg"}, "\n") + "\n"
	if string(got) != want {
		t.Fatalf("go got\n%q\nwant\n%q", got, want)
	}
	if !strings.Contains(out, "reporter named -sha "+head+" -package ./pkg -flags -short -go-exit 0") {
		t.Fatalf("the reporter was not called with the run's facts:\n%s", out)
	}
}

// ini-58b3, the workflow's shape: dispatch only (no pull request reaches the
// Mac); its run name says "named tests", so no reader mistakes it for a full
// run; the input check is the first step after checkout, before setup-go and
// any go command; and no step's script splices an input: inputs reach the job
// only as environment variables.
func TestNamedTestsWorkflow_DispatchOnlyCheckedFirstInputsOnlyInEnv(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRootForWorkflows(t), ".github", "workflows", "named-tests.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		RunName string               `yaml:"run-name"`
		On      map[string]yaml.Node `yaml:"on"`
		Jobs    map[string]struct {
			Steps []struct {
				Uses string `yaml:"uses"`
				Run  string `yaml:"run"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.On["workflow_dispatch"]; !ok || len(w.On) != 1 {
		t.Errorf("named-tests.yml triggers on %d events, want workflow_dispatch alone", len(w.On))
	}
	if !strings.HasPrefix(w.RunName, "named tests ") {
		t.Errorf("run-name %q, want it to start with 'named tests '", w.RunName)
	}
	job, ok := w.Jobs["named-tests"]
	if !ok || len(w.Jobs) != 1 || len(job.Steps) < 3 {
		t.Fatalf("named-tests.yml: want one job named named-tests with its steps, got %d jobs", len(w.Jobs))
	}
	if !strings.HasPrefix(job.Steps[0].Uses, "actions/checkout@") || job.Steps[1].Run != "bash scripts/named-tests.sh check" {
		t.Errorf("steps 1-2 are %q and %q, want checkout then the input check, before setup-go", job.Steps[0].Uses, job.Steps[1].Run)
	}
	for i, s := range job.Steps {
		if strings.Contains(s.Run, "${{") {
			t.Errorf("step %d splices an expression into its script: %q", i+1, s.Run)
		}
	}
}
