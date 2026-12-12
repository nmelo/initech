package cmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const ctxEnd = "2026-01-05T11:00:00Z"

// A private config, transcript tree and cache. No live agent or network.
func ctxRig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("INITECH_AGENT", "")
	t.Setenv("INITECH_SOCKET", filepath.Join(dir, "absent.sock"))
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(key, dir)
	}
	config := fmt.Sprintf("project: demo\nroot: %q\nroles: [eng1, eng2, qa1, qa2, idle]\nrole_overrides:\n  qa1: {agent_type: codex}\n  qa2: {command: [agy]}\n  eng2: {dir: %q}\n", dir, filepath.Join(dir, "custom"))
	if err := os.WriteFile(filepath.Join(dir, "initech.yaml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func ctxSession(t *testing.T, dir, role, file, data string) string {
	t.Helper()
	encoded := strings.ReplaceAll(filepath.Join(dir, role), string(filepath.Separator), "-")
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
	encoded := strings.ReplaceAll(filepath.Join(real, "real"), string(filepath.Separator), "-")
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
