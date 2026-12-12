package cmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const ctxEnd = "2026-01-05T11:00:00Z"

// A private config, transcript tree and cache. No live agent or network.
func ctxRig(t *testing.T) string {
	t.Helper()
	return ctxRigAt(t, t.TempDir())
}

func ctxRigAt(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", filepath.Join(dir, "absent.sock"))
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CACHE_HOME", "LocalAppData", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(key, dir)
	}
	config := fmt.Sprintf("project: demo\nroot: %q\nroles: [eng1, eng2, qa1, qa2, idle]\nrole_overrides:\n  qa1: {agent_type: codex}\n  qa2: {command: [agy]}\n  eng2: {dir: %q}\n", dir, filepath.Join(dir, "custom"))
	if err := os.WriteFile(filepath.Join(dir, "initech.yaml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Spell the fixture independently of the folder lookup under test.
func claudeFixtureKey(dir string) string {
	return regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(dir, "-")
}

func ctxSession(t *testing.T, dir, role, file, data string) string {
	t.Helper()
	encoded := claudeFixtureKey(filepath.Join(dir, role))
	path := filepath.Join(dir, "projects", encoded, file+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func ctxCall(at, id string, tokens int) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-01-05T%sZ","message":{"id":%q,"usage":{"input_tokens":%d,"cache_creation_input_tokens":20,"cache_read_input_tokens":80,"output_tokens":99999}}}`+"\n", at, id, tokens-100)
}

func ctxCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	originalOut, originalErr := rootCmd.OutOrStdout(), rootCmd.ErrOrStderr()
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(append([]string{"ctx"}, args...))
	defer rootCmd.SetOut(originalOut)
	defer rootCmd.SetErr(originalErr)
	defer rootCmd.SetArgs(nil)
	if cmd, _, err := rootCmd.Find([]string{"ctx"}); err == nil && cmd.Name() == "ctx" {
		for _, key := range []string{"since", "until"} {
			if f := cmd.Flags().Lookup(key); f != nil {
				defer func() { _ = f.Value.Set(f.DefValue); f.Changed = false }()
			}
		}
	}
	err := rootCmd.Execute()
	return out.String(), err
}

func ctxRows(t *testing.T, selector string) string {
	t.Helper()
	return ctxHour(t, selector, ctxEnd)
}

func ctxHour(t *testing.T, selector, end string) string {
	t.Helper()
	out, err := ctxCLI(t, selector, "--since", "1h", "--until", end)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		lines = append(lines, strings.Join(strings.Fields(line), " "))
	}
	return strings.Join(lines, "\n")
}

func requireCtxLines(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains("\n"+out+"\n", "\n"+s+"\n") {
			t.Errorf("missing row %q in\n%s", s, out)
		}
	}
}

func TestCtxDashedProjectFolder(t *testing.T) {
	for _, name := range []string{"my_rig.v2", "my rig", "A+@B"} {
		t.Run(name, func(t *testing.T) {
			dir := ctxRigAt(t, filepath.Join(t.TempDir(), name))
			ctxSession(t, dir, "eng1", "s", ctxCall("10:01:00", "a", 1200))
			const row = " 1 call 1200 1200 1200 0 2026-01-05T10:01:00Z 2026-01-05T10:01:00Z"
			requireCtxLines(t, ctxRows(t, "eng1"), "eng1"+row, "group"+row)
		})
	}
}

func TestCtxMissingSessionFolder(t *testing.T) {
	t.Run("lookup errors", checkCtxSessionLookupErrors)
	for _, base := range []string{".initech", ".claude-accounts"} {
		t.Run(base, func(t *testing.T) {
			dir := ctxRig(t)
			ctxSession(t, dir, "eng1", "s", ctxCall("10:01:00", "a", 1200))
			records := filepath.Join(dir, base, "records")
			if err := os.MkdirAll(records, 0700); err != nil {
				t.Fatal(err)
			}
			owner := filepath.Join(records, "demo.owner")
			writeOwner := func(root string) {
				t.Helper()
				if err := os.WriteFile(owner, []byte(root+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			const line = `{"v":1,"rig":"demo","role":"eng2","session_id":"s"}` + "\n"
			if err := os.WriteFile(filepath.Join(records, "demo-2026-01.jsonl"), []byte(line), 0600); err != nil {
				t.Fatal(err)
			}
			// Another rig of the same name and a different role prove nothing.
			writeOwner(filepath.Join(dir, "other"))
			requireCtxLines(t, ctxRows(t, "eng2"), "eng2 0 calls - - - 0 - -")
			writeOwner(dir)
			requireCtxLines(t, ctxRows(t, "idle"), "idle 0 calls - - - 0 - -")
			checkCtxMissingExit(t)
			// An empty folder under the real spelling alone is enough.
			target := filepath.Join(dir, "real dir")
			if err := os.Mkdir(target, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, "custom")); err != nil {
				t.Fatal(err)
			}
			real, err := filepath.EvalSymlinks(target)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(dir, "projects", claudeFixtureKey(real)), 0700); err != nil {
				t.Fatal(err)
			}
			requireCtxLines(t, ctxRows(t, "eng2"), "eng2 0 calls - - - 0 - -")
		})
	}
}

func checkCtxMissingExit(t *testing.T) {
	t.Helper()
	var out string
	var code int
	defer stubExitRoot(t, func(n int) { code = n })()
	defer stubExecuteRoot(t, func() error {
		var err error
		out, err = ctxCLI(t, "eng1,eng2", "--since", "1h", "--until", ctxEnd)
		return err
	})()
	restore, stderr := captureStderr(t)
	Execute()
	restore()
	msg := stderr.String()
	if code != 1 || out != "" || !strings.Contains(msg, "ctx eng2:") || !strings.Contains(msg, "session folder") || strings.Count(msg, "\n") != 1 {
		t.Errorf("want exit 1, one missing session folder error and no report, got exit %d, stdout %q, stderr %q", code, out, msg)
	}
}

func checkCtxSessionLookupErrors(t *testing.T) {
	dir := ctxRig(t)
	check := func(want string) {
		t.Helper()
		out, err := ctxCLI(t, "eng1", "--since", "1h", "--until", ctxEnd)
		if err == nil || !strings.Contains(err.Error(), want) || out != "" {
			t.Errorf("want %q without a report, got %q %v", want, out, err)
		}
	}
	records := filepath.Join(dir, ".initech", "records")
	owner := filepath.Join(records, "demo.owner")
	if err := os.MkdirAll(owner, 0700); err != nil {
		t.Fatal(err)
	}
	check("session records")
	if err := os.Remove(owner); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(owner, []byte(dir+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(records, "demo-2026-01.jsonl"), []byte("{bad record}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check("session records")
	// Check a non-directory before a cached transcript can fail its own stat.
	folder := filepath.Join(dir, "projects", claudeFixtureKey(filepath.Join(dir, "eng1")))
	if err := os.MkdirAll(filepath.Dir(folder), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(folder, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check("session folder")
	if err := os.Remove(folder); err != nil {
		t.Fatal(err)
	}
	// Only missing folders require consulting the rig's records.
	ctxSession(t, dir, "eng1", "s", ctxCall("09:01:00", "a", 1200))
	requireCtxLines(t, ctxRows(t, "eng1"), "eng1 0 calls - - - 0 - -")
}

func TestCtxCalls(t *testing.T) {
	dir := ctxRig(t)
	// One call straddles the start, another the end. The gaps of one
	// second and 58 minutes would give a very different time mean.
	ctxSession(t, dir, "eng1", "z", ctxCall("09:59:50", "a", 200)+
		ctxCall("10:00:00", "a", 1000)+ctxCall("10:00:01", "b", 3000)+
		ctxCall("10:00:02", "c", 8000)+ctxCall("11:00:00", "c", 9000))
	ctxSession(t, dir, "eng1", "a", ctxCall("10:58:00", "d", 2000)+
		strings.Replace(ctxCall("10:59:59", "synthetic", 4000), `"id":`, `"model":"<synthetic>","id":`, 1)+
		"{\"type\":\"user\"}\n")
	ctxSession(t, dir, "custom", "s/subagents/agent-x", strings.Replace(ctxCall("10:59:00", "e", 8000), `"type":`, `"isSidechain":true,"type":`, 1))
	out := ctxRows(t, "eng1,eng2")
	requireCtxLines(t, out,
		"eng1 3 calls 2000 2000 3000 0 2026-01-05T10:00:00Z 2026-01-05T10:58:00Z",
		"eng2 1 call 8000 8000 8000 0 2026-01-05T10:59:00Z 2026-01-05T10:59:00Z",
		"group 4 calls 3500 8000 8000 0 2026-01-05T10:00:00Z 2026-01-05T10:59:00Z")
	if !strings.Contains(out, ctxEnd) || strings.Contains(out, "qa1") {
		t.Errorf("window or list selection wrong:\n%s", out)
	}
}

func TestCtxCompactions(t *testing.T) {
	dir := ctxRig(t)
	const boundary = `{"type":"system","subtype":"compact_boundary","timestamp":"2026-01-05T10:04:00Z"}` + "\n"
	ctxSession(t, dir, "eng1", "a", ctxCall("09:59:00", "a", 120000)+ctxCall("10:01:00", "b", 10000)+
		ctxCall("10:02:00", "c", 30000)+boundary+ctxCall("10:05:00", "d", 4000)+ctxCall("10:06:00", "e", 20000))
	ctxSession(t, dir, "eng1", "b", ctxCall("10:07:00", "f", 1000))
	ctxSession(t, dir, "custom", "c", boundary)
	requireCtxLines(t, ctxRows(t, "eng*"),
		"eng1 5 calls 13000 1000 30000 2 2026-01-05T10:01:00Z 2026-01-05T10:07:00Z",
		"eng2 0 calls - - - 1 - -",
		"group 5 calls 13000 1000 30000 3 2026-01-05T10:01:00Z 2026-01-05T10:07:00Z")
}

func TestCtxSelection(t *testing.T) {
	dir := ctxRig(t)
	ctxSession(t, dir, "qa1", "old", ctxCall("10:01:00", "ignored", 2000))
	ctxSession(t, dir, "idle", "s", ctxCall("09:59:59", "old", 1000))
	for _, selector := range []string{"all", "qa*", "qa1,qa2,qa1"} {
		out := ctxRows(t, selector)
		requireCtxLines(t, out, "qa1 not reported", "qa2 not reported", "group 0 calls - - - 0 - -")
		if strings.Count(out, "qa1") != 1 || strings.Contains(out, "idle") != (selector == "all") {
			t.Errorf("selector %s returned\n%s", selector, out)
		}
	}
	requireCtxLines(t, ctxRows(t, "idle"), "idle 0 calls - - - 0 - -")
}

func TestCtxErrors(t *testing.T) {
	dir := ctxRig(t)
	ctxSession(t, dir, "eng1", "a", ctxCall("10:01:00", "a", 5000))
	ctxSession(t, dir, "custom", "b", "{malformed transcript data}\n")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"eng1"}, "--since requires"},
		{[]string{"eng1", "--since", "0s"}, "must precede"},
		{[]string{"eng1", "--since", "bad"}, "--since requires"},
		{[]string{"eng1", "--since", ctxEnd, "--until", ctxEnd}, "must precede"},
		{[]string{"eng1", "--since", "1h", "--until", "bad"}, "--until"},
		{[]string{"eng1,missing", "--since", "1h"}, "no local agents match"},
		{[]string{"[", "--since", "1h"}, "invalid agent pattern"},
		{[]string{"all", "--since", "2026-01-05T10:00:00Z", "--until", ctxEnd}, "invalid transcript record"},
	} {
		out, err := ctxCLI(t, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.want) || out != "" || strings.ContainsAny(err.Error(), "\r\n") || strings.Contains(err.Error(), "malformed transcript data") {
			t.Errorf("ctx %v: want one safe error containing %q and no partial report, got %q %v", tc.args, tc.want, out, err)
		}
	}
}

func TestCtxReadErrors(t *testing.T) {
	dir := ctxRig(t)
	ctxSession(t, dir, "eng1", "good", ctxCall("10:01:00", "a", 5000))
	check := func(want string) {
		t.Helper()
		out, err := ctxCLI(t, "all", "--since", "1h", "--until", ctxEnd)
		if err == nil || !strings.Contains(err.Error(), want) || out != "" {
			t.Errorf("want error containing %q without a partial report, got %q %v", want, out, err)
		}
	}
	ctxSession(t, dir, "custom", "bad", ctxCall("10:01:00", "", 2000))
	check("missing message ID")
	ctxSession(t, dir, "custom", "bad", ctxCall("25:01:00", "b", 2000))
	check("invalid transcript timestamp")
	root, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "initech", "ctx")
	if err := os.Rename(folder, folder+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(folder, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check("open context cache")
}

func TestCtxCachedStream(t *testing.T) {
	dir := ctxRig(t)
	path := ctxSession(t, dir, "eng1", "s", ctxCall("09:59:59", "stream", 500))
	const edge = "2026-01-05T10:00:00Z"
	requireCtxLines(t, ctxHour(t, "eng1", edge), "eng1 1 call 500 500 500 0 2026-01-05T09:59:59Z 2026-01-05T09:59:59Z")
	first := ctxRows(t, "eng1")
	requireCtxLines(t, first, "eng1 0 calls - - - 0 - -")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(ctxCall("10:01:00", "stream", 700) + ctxCall("10:01:01", "stream", 900)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	want := ctxRows(t, "eng1")
	requireCtxLines(t, want, "eng1 1 call 900 900 900 0 2026-01-05T10:01:01Z 2026-01-05T10:01:01Z")
	requireCtxLines(t, ctxHour(t, "eng1", edge), "eng1 0 calls - - - 0 - -")
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	indexes, err := filepath.Glob(filepath.Join(cache, "initech", "ctx", "*.idx"))
	if err != nil || len(indexes) != 1 {
		t.Fatalf("expected one index: %v %v", indexes, err)
	}
	if err := os.WriteFile(indexes[0], []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := ctxRows(t, "eng1"); got != want {
		t.Errorf("damaged cache changed report: %s", got)
	}
	if err := os.Remove(indexes[0]); err != nil {
		t.Fatal(err)
	}
	if got := ctxRows(t, "eng1"); got != want {
		t.Errorf("uncached report differs: %s", got)
	}
}

func TestCtxWindow(t *testing.T) {
	now := time.Date(2026, 1, 5, 14, 0, 0, 0, time.FixedZone("east", 2*3600))
	for _, tc := range []struct{ since, until string }{
		{"1h", "13:00"}, {"12:00", ctxEnd}, {"2026-01-05T10:00:00Z", "13:00"},
	} {
		a, b, err := ctxWindow(tc.since, tc.until, now)
		if err != nil || !a.Equal(now.Add(-2*time.Hour)) || !b.Equal(now.Add(-time.Hour)) {
			t.Errorf("%+v got %v to %v: %v", tc, a, b, err)
		}
	}
	start, end, err := ctxWindow("1h", "", now)
	if err != nil || !start.Equal(now.Add(-time.Hour)) || !end.Equal(now) {
		t.Errorf("default end: %v to %v: %v", start, end, err)
	}
}

func TestCtxSymlinkAndCopiedCalls(t *testing.T) {
	dir := ctxRig(t)
	if err := os.Mkdir(filepath.Join(dir, "real"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "eng1")); err != nil {
		t.Fatal(err)
	}
	ctxSession(t, dir, "eng1", "first", ctxCall("10:01:00", "a", 500)+ctxCall("10:02:00", "b", 1000))
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	encoded := claudeFixtureKey(filepath.Join(real, "real"))
	folder := filepath.Join(dir, "projects", encoded)
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "copy.jsonl"), []byte(ctxCall("10:03:00", "b", 1500)), 0600); err != nil {
		t.Fatal(err)
	}
	requireCtxLines(t, ctxRows(t, "eng1"), "eng1 2 calls 1000 1500 1500 0 2026-01-05T10:01:00Z 2026-01-05T10:03:00Z")

	// A fork in another role still represents the same model call. Compare
	// both selection orders so the last usage wins regardless of traversal.
	ctxSession(t, dir, "custom", "fork", ctxCall("10:04:00", "b", 3500))
	for _, selector := range []string{"eng1,eng2", "eng2,eng1"} {
		requireCtxLines(t, ctxRows(t, selector),
			"eng1 2 calls 1000 1500 1500 0 2026-01-05T10:01:00Z 2026-01-05T10:03:00Z",
			"eng2 1 call 3500 3500 3500 0 2026-01-05T10:04:00Z 2026-01-05T10:04:00Z",
			"group 2 calls 2000 3500 3500 0 2026-01-05T10:01:00Z 2026-01-05T10:04:00Z")
	}
}
