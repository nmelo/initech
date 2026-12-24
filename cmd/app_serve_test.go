package cmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/agylog"
	"github.com/nmelo/initech/internal/appserve"
	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/progress"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

// ownRigFolder is a folder of rigs that only this test scans, and the one rig
// folder in it. Never scan the temp folder itself: every concurrent test and
// whatever the machine leaves there share it, and one slow or stuck neighbour
// holds the scan to its bound and the test loses its rig (main red at 56cb5fc).
// Kept short for the unix socket path.
func ownRigFolder(t *testing.T) (projects, rig string) {
	t.Helper()
	projects, err := os.MkdirTemp("", "iap-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(projects) })
	rig = filepath.Join(projects, "r")
	if err := os.MkdirAll(rig, 0o755); err != nil {
		t.Fatal(err)
	}
	return projects, rig
}

// serveFakeTUI answers every request on sockPath with resp, counting them.
func serveFakeTUI(t *testing.T, sockPath string, resp tui.IPCResponse) *atomic.Int32 {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var n atomic.Int32
	data, _ := json.Marshal(resp)
	// One line, built before any connection: each goroutine only reads it
	// (an append per connection raced on data's spare capacity).
	line := append(append([]byte(nil), data...), '\n')
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
					return
				}
				n.Add(1)
				c.Write(line)
			}()
		}
	}()
	return &n
}

const appServePanes = `[
 {"name":"eng1","activity":"running","alive":true,"visible":true,"beads":["ini-x"],"banner":"none","context_percent":41},
 {"name":"super","activity":"idle","alive":true,"visible":true,"beads":[],"banner":"permission_prompt","modal_latched":true,"modal_age_sec":12},
 {"name":"qa1","activity":"suspended","alive":false,"visible":false,"banner":""}
]`

const appServeBD = `#!/bin/sh
cat <<'EOF'
[{"id":"ini-a","title":"A","status":"in_progress","assignee":"eng1"},
 {"id":"ini-b","title":"B","status":"in_qa","assignee":"super"}]
EOF
`

// ini-r0q.1 AC1: the service's status for a rig is what initech status
// --json prints on that rig, bd's bead answer included, object for object
// (the service adds only screen). Red at base: no service.
func TestAppServeStatus_MatchesStatusJSONOnTheRig(t *testing.T) {
	skipWindows(t)
	restoreColor := disableColor(t)
	defer restoreColor()
	projects, dir := ownRigFolder(t)
	writeBasicConfig(t, dir, "demo")
	binDir := filepath.Join(dir, "bin")
	os.MkdirAll(binDir, 0o755)
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	// bd answers only in the rig's root, so a service that read bd anywhere
	// else would get the ribbon's beads instead.
	writeExecutable(t, filepath.Join(binDir, "bd"), "#!/bin/sh\n[ \"$(pwd -P)\" = \""+real+"\" ] || exit 1\n"+strings.TrimPrefix(appServeBD, "#!/bin/sh\n"))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("INITECH_SOCKET", "")
	sock := tui.SocketPath(dir, "demo")
	serveFakeTUI(t, sock, tui.IPCResponse{OK: true, Data: appServePanes})

	restoreWD := chdirForTest(t, dir)
	statusJSON = true
	defer func() { statusJSON = false }()
	var out bytes.Buffer
	c := &cobra.Command{}
	c.SetOut(&out)
	c.SetErr(&bytes.Buffer{})
	if err := runStatus(c, nil); err != nil {
		t.Fatal(err)
	}
	var cli []map[string]any
	if err := json.Unmarshal(out.Bytes(), &cli); err != nil {
		t.Fatal(err)
	}
	// The service runs from wherever launchd starts it, not the rig.
	restoreWD()
	defer chdirForTest(t, t.TempDir())()

	b := &appBackend{dirs: []string{projects}, runner: &iexec.DefaultRunner{}}
	var rig appserve.Rig
	for _, rg := range b.FindRigs() {
		if rg.Root == dir {
			rig = rg
		}
	}
	if rig.Socket != sock || rig.Name != "demo" {
		t.Fatalf("the scan did not find the rig at %s: %+v", dir, rig)
	}
	got, err := b.Status(rig)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, cli) {
		t.Errorf("service status differs from initech status --json.\nservice: %v\ncli:     %v", got, cli)
	}
	if beads := cli[1]["beads"]; !reflect.DeepEqual(beads, []any{"ini-b"}) {
		t.Errorf("fixture: super's beads %v, want bd's [ini-b] (the ribbon says none)", beads)
	}

	panes, err := b.Panes(rig)
	if err != nil || len(panes) != 3 || panes[1] != (appserve.PaneState{Name: "super", State: "idle", Banner: "permission_prompt"}) || panes[2].State != "suspended" {
		t.Errorf("panes = %+v %v", panes, err)
	}
}

// ini-r0q.1 AC6 feed-it-nothing: a folder with no rig, and a rig whose
// socket has no TUI, give no rig and an error, never a hang.
func TestAppServeBackend_NoRigAndNoTUI(t *testing.T) {
	skipWindows(t)
	empty := t.TempDir()
	b := &appBackend{dirs: []string{empty}, runner: &iexec.DefaultRunner{}}
	if rigs := b.FindRigs(); len(rigs) != 0 {
		t.Errorf("empty folder: %v", rigs)
	}
	projects, dir := ownRigFolder(t)
	writeBasicConfig(t, dir, "demo")
	b.dirs = []string{projects}
	for _, rg := range b.FindRigs() {
		if rg.Root == dir {
			if _, err := b.Panes(rg); err == nil {
				t.Error("a rig with no TUI answered")
			}
			return
		}
	}
	t.Error("the rig was not found")
}

// ini-r0q.1 AC9 (token, text half): initech app-serve token prints the
// pairing link once, with the address the service binds, the port, a new
// token and the certificate pin; it stores the token's digest only, and a
// second run revokes the first token. With no tailnet address it refuses
// and names --listen local-network.
func TestAppServeToken_PrintsThePairingLinkOnce(t *testing.T) {
	state := filepath.Join(t.TempDir(), "app-serve")
	oldDir, oldAddrs, oldListen, oldPort := appServeStateDir, appServeAddrs, appServeListen, appServePort
	t.Cleanup(func() {
		appServeStateDir, appServeAddrs, appServeListen, appServePort = oldDir, oldAddrs, oldListen, oldPort
	})
	appServeStateDir = func() string { return state }
	appServeAddrs = func() ([]appserve.IfaceAddr, error) {
		return []appserve.IfaceAddr{
			{Iface: "en0", IP: net.ParseIP("10.0.0.50"), Up: true},
			{Iface: "utun4", IP: net.ParseIP("100.101.1.2"), Up: true},
			{Iface: "utun4", IP: net.ParseIP("fd7a:115c:a1e0::1"), Up: true},
		}, nil
	}
	appServeListen, appServePort = appserve.ListenTailnet, appserve.DefaultPort

	run := func() string {
		var out bytes.Buffer
		c := &cobra.Command{}
		c.SetOut(&out)
		if err := runAppServeToken(c, nil); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	out := run()
	_, fp, err := appserve.LoadCert(state)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`initech://pair\?host=100\.101\.1\.2&port=7392&token=([A-Za-z0-9_-]{43})&fp=` + regexp.QuoteMeta(fp) + `\n`)
	m := re.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no pairing link with the tailnet address, port, token and pin in:\n%s", out)
	}
	if strings.Count(out, m[1]) != 1 {
		t.Errorf("the token is printed %d times", strings.Count(out, m[1]))
	}
	if !strings.Contains(out, "█") {
		t.Errorf("no QR code in the output:\n%s", out)
	}
	stored, _ := os.ReadFile(filepath.Join(state, appserve.TokenFile))
	if strings.Contains(string(stored), m[1]) {
		t.Error("the token itself is stored")
	}
	second := re.FindStringSubmatch(run())
	if second == nil || second[1] == m[1] {
		t.Fatalf("second run: %v, want a new token", second)
	}
	d, _ := appserve.LoadDigest(state)
	h := appserve.New(appserve.Config{Backend: &appBackend{}, Digest: d, HasToken: true}).Handler()
	for tok, want := range map[string]int{m[1]: 401, second[1]: 200} {
		req := httptest.NewRequest("GET", "/v1/rigs", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("token %s...: %d, want %d", tok[:4], rec.Code, want)
		}
	}

	appServeAddrs = func() ([]appserve.IfaceAddr, error) {
		return []appserve.IfaceAddr{{Iface: "en0", IP: net.ParseIP("10.0.0.50"), Up: true}}, nil
	}
	c := &cobra.Command{}
	c.SetOut(&bytes.Buffer{})
	if err := runAppServeToken(c, nil); err == nil || !strings.Contains(err.Error(), "--listen local-network") {
		t.Errorf("no tailnet: %v, want the error naming --listen local-network", err)
	}
}

// countingRunner records every command run through it and runs none.
type countingRunner struct {
	mu    sync.Mutex
	calls []string
}

func (r *countingRunner) Run(name string, args ...string) (string, error) {
	return r.RunInDir("", name, args...)
}

func (r *countingRunner) RunInDir(dir, name string, args ...string) (string, error) {
	r.mu.Lock()
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	r.mu.Unlock()
	return "", errors.New("not run")
}

// ini-r0q.1 AC5: over a minute of idle the service polls the running rig
// through its TUI only: the runner every bd and git call goes through is
// called zero times. A status request is what reads bd, and it does (the
// positive twin: the counter can see a bd call).
func TestAppServe_AMinuteOfIdleMakesNoBdOrGitCall(t *testing.T) {
	skipWindows(t)
	projects, err := os.MkdirTemp("", "iap-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(projects) })
	dir := filepath.Join(projects, "r")
	os.MkdirAll(dir, 0o755)
	writeBasicConfig(t, dir, "demo")
	tuiCalls := serveFakeTUI(t, tui.SocketPath(dir, "demo"), tui.IPCResponse{OK: true, Data: appServePanes})

	runner := &countingRunner{}
	now := time.Unix(1_800_000_000, 0)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	ctx, cancel := context.WithCancel(context.Background())
	var waited time.Duration
	after := func(d time.Duration) <-chan time.Time {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
		waited += d
		ch := make(chan time.Time, 1)
		if waited >= time.Minute {
			cancel()
			return make(chan time.Time)
		}
		ch <- now
		return ch
	}
	srv := appserve.New(appserve.Config{Backend: &appBackend{dirs: []string{projects}, runner: runner},
		HasToken: true, Now: clock, After: after})
	srv.Run(ctx)
	if n := len(runner.calls); n != 0 {
		t.Errorf("a minute of idle ran %d commands: %v", n, runner.calls)
	}
	if tuiCalls.Load() == 0 {
		t.Fatal("the poll never asked the TUI: the minute did not reach the rig")
	}

	(&appBackend{dirs: []string{projects}, runner: runner}).Status(appserve.Rig{Name: "demo", Root: dir, Socket: tui.SocketPath(dir, "demo")})
	if len(runner.calls) == 0 {
		t.Error("a status read ran no command: the counter cannot see bd")
	}
}

// ini-r0q.1 AC8: the service's report for a rig and prefix is what initech
// progress --json prints for them, and the active efforts come from one bd
// list of the beads past open.
func TestAppServeProgress_IsProgressJSONForTheEffort(t *testing.T) {
	cli, err := runProgressJSON(t, &progressFake{}, progressRepos, "fx-")
	if err != nil {
		t.Fatal(err)
	}
	var want progress.Report
	if err := json.Unmarshal([]byte(cli), &want); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	progressNow = func() time.Time { return progressFixtureNow }
	fake := &progressFake{data: progressTestdata}
	got, err := (&appBackend{runner: fake}).Progress(appserve.Rig{Name: "initech", Root: dir}, "fx-")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Errorf("service report differs from progress --json.\nservice: %s\ncli:     %s", a, b)
	}

	lister := &effortLister{out: `[{"id":"ini-a.1"},{"id":"ini-a.2"},{"id":"ini-b"}]`}
	reps, err := (&appBackend{runner: lister}).ActiveProgress(appserve.Rig{Root: dir})
	if err != nil || len(reps) != 0 {
		t.Errorf("reports = %v %v, want none: no bead is in flight", reps, err)
	}
	if len(lister.calls) != 1 || !strings.Contains(lister.calls[0], "bd list --all --limit 0 --json") {
		t.Errorf("calls = %v, want one bd list and nothing more for a rig with no active effort", lister.calls)
	}
}

// effortLister answers every command with out, recording them.
type effortLister struct {
	out   string
	calls []string
	dirs  []string // the folder of each call, "" for none
}

func (l *effortLister) Run(name string, args ...string) (string, error) {
	return l.RunInDir("", name, args...)
}

func (l *effortLister) RunInDir(dir, name string, args ...string) (string, error) {
	l.calls = append(l.calls, name+" "+strings.Join(args, " "))
	l.dirs = append(l.dirs, dir)
	return l.out, nil
}

// A TUI older than session_file names no transcript: the service finds the
// pane's newest one itself, as the TUI would, or every pane of a rig not yet
// restarted has an empty conversation and its super nothing waiting. A TUI
// that names one is believed; a pane with none has none; a remote pane is not
// looked for here.
func TestAppServePanes_FindsTheTranscriptForAnOlderTUI(t *testing.T) {
	skipWindows(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := shortProjectDir(t)
	writeBasicConfig(t, dir, "demo")
	session := filepath.Join(home, ".claude", "projects", claudeFixtureKey(filepath.Join(dir, "eng1")))
	os.MkdirAll(session, 0o700)
	found := filepath.Join(session, "s1.jsonl")
	os.WriteFile(found, []byte("{}\n"), 0o600)
	panes := `[{"name":"eng1","activity":"idle","alive":true},
	 {"name":"eng2","activity":"idle","alive":true},
	 {"name":"qa1","activity":"idle","alive":true,"session_file":"/named/by/the/tui.jsonl"},
	 {"name":"eng1","host":"far","activity":"idle","alive":true}]`
	sock := tui.SocketPath(dir, "demo")
	serveFakeTUI(t, sock, tui.IPCResponse{OK: true, Data: panes})
	got, err := (&appBackend{runner: &iexec.DefaultRunner{}}).Panes(appserve.Rig{Name: "demo", Root: dir, Socket: sock})
	if err != nil || len(got) != 4 {
		t.Fatalf("panes = %+v %v", got, err)
	}
	for i, want := range []string{found, "", "/named/by/the/tui.jsonl", ""} {
		if got[i].SessionFile != want {
			t.Errorf("pane %d (%s): session file %q, want %q", i, got[i].Name, got[i].SessionFile, want)
		}
	}
}

// A seat of another engine is never given a Claude conversation: not the one a
// Claude seat once left in the same folder, and not one that an older TUI
// names for it. A TUI too old to say the engine is believed, as before, and so
// is a generic seat of no known engine: it can be a wrapper around Claude.
func TestAppServePanes_AnotherEnginesSeatIsNotGivenAClaudeTranscript(t *testing.T) {
	skipWindows(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := shortProjectDir(t)
	writeBasicConfig(t, dir, "demo")
	left := func(pane string) string {
		session := filepath.Join(home, ".claude", "projects", claudeFixtureKey(filepath.Join(dir, pane)))
		if err := os.MkdirAll(session, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(session, "s1.jsonl")
		if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	claude, codex, grok := left("claude1"), left("codex1"), left("grok1")
	panes := `[{"name":"claude1","agent_type":"claude-code","alive":true},
	 {"name":"codex1","agent_type":"codex","alive":true},
	 {"name":"grok1","agent_type":"generic","engine":"grok","alive":true,"session_file":"` + grok + `"},
	 {"name":"codex1","alive":true},
	 {"name":"grok1","agent_type":"generic","alive":true}]`
	sock := tui.SocketPath(dir, "demo")
	serveFakeTUI(t, sock, tui.IPCResponse{OK: true, Data: panes})
	got, err := (&appBackend{runner: &iexec.DefaultRunner{}}).Panes(appserve.Rig{Name: "demo", Root: dir, Socket: sock})
	if err != nil || len(got) != 5 {
		t.Fatalf("panes = %+v %v", got, err)
	}
	for i, want := range []string{claude, "", "", codex, grok} {
		if got[i].SessionFile != want || got[i].OtherEngine != (want == "") {
			t.Errorf("pane %d (%s): session file %q, another engine %v; want %q", i, got[i].Name, got[i].SessionFile, got[i].OtherEngine, want)
		}
	}
}

// A service started from a shell inside a pane drops that pane's identity:
// its reads are not aimed at that rig and its sends not signed as that agent.
func TestAppServeLeavePane_DropsThePanesIdentity(t *testing.T) {
	t.Setenv("INITECH_SOCKET", "/some/rig.sock")
	t.Setenv("INITECH_AGENT", "eng9")
	appServeLeavePane()
	if os.Getenv("INITECH_SOCKET") != "" || os.Getenv("INITECH_AGENT") != "" {
		t.Errorf("still set: %q %q", os.Getenv("INITECH_SOCKET"), os.Getenv("INITECH_AGENT"))
	}
	if got := sendFrom(); got != tui.OutsideSender {
		t.Errorf("a send is from %q, want outside a pane (the companion stamps the operator itself)", got)
	}
}

// ini-r0q.1 AC12: a folder that is refused or missing reads as no rigs and is
// reported once with its error, not silently; the good folder's rigs stand;
// once it reads again and is refused again it is reported again. A folder
// that does not answer is reported through the same call.
func TestAppServeFindRigs_ARefusedFolderIsReportedOnce(t *testing.T) {
	skipWindows(t)
	if os.Getuid() == 0 {
		t.Skip("root reads a folder with no permissions")
	}
	good, refused := shortProjectDir(t), t.TempDir()
	rig := filepath.Join(good, "r")
	os.MkdirAll(rig, 0o755)
	writeBasicConfig(t, rig, "demo")
	os.Chmod(refused, 0o000)
	t.Cleanup(func() { os.Chmod(refused, 0o755) })
	missing := filepath.Join(good, "no-such-folder")

	var reports []string
	var mu sync.Mutex
	b := &appBackend{dirs: []string{refused, good, missing}, runner: &iexec.DefaultRunner{}, report: func(dir, why string) {
		mu.Lock()
		defer mu.Unlock()
		reports = append(reports, dir+"|"+why)
	}}
	for i := 0; i < 3; i++ {
		rigs := b.FindRigs()
		if len(rigs) != 1 || rigs[0].Name != "demo" {
			t.Fatalf("scan %d: %+v, want the good folder's rig", i, rigs)
		}
	}
	mu.Lock()
	if len(reports) != 2 {
		t.Fatalf("reports = %q, want the refused and the missing folder once each", reports)
	}
	joined := strings.Join(reports, "\n")
	if !strings.Contains(joined, refused+"|") || !strings.Contains(joined, "permission denied") || !strings.Contains(joined, missing+"|") {
		t.Errorf("reports = %q", reports)
	}
	reports = nil
	mu.Unlock()

	os.Chmod(refused, 0o755)
	b.FindRigs()
	os.Chmod(refused, 0o000)
	b.FindRigs()
	mu.Lock()
	defer mu.Unlock()
	if len(reports) != 1 || !strings.HasPrefix(reports[0], refused+"|") {
		t.Errorf("refused again: %q, want it reported again", reports)
	}
}

// ini-r0q.16: the push settings come from the rig whose initech.yaml holds an
// apns block, wherever it is in the scan; none, or two different, is an
// error; two the same is that one.
func TestAppServeAPNs_ReadFromTheRigThatHoldsIt(t *testing.T) {
	projects := t.TempDir()
	mk := func(name, extra string) {
		d := filepath.Join(projects, name)
		os.MkdirAll(d, 0o755)
		cfg := "project: " + name + "\nroot: " + d + "\nroles:\n  - eng1\n" + extra
		if err := os.WriteFile(filepath.Join(d, "initech.yaml"), []byte(cfg), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	block := "apns:\n  key_name: Initech Push\n  key_id: KEY1\n  team_id: TEAM1\n  topic: com.x.initech\n  environment: production\n  key_path: /k/AuthKey.p8\n"
	mk("a", "")
	mk("b", "")
	b := &appBackend{dirs: []string{projects}, runner: &iexec.DefaultRunner{}}
	b.FindRigs()
	if _, err := b.APNs(); err == nil || !strings.Contains(err.Error(), "no apns block") {
		t.Errorf("no block: %v", err)
	}
	mk("b", block)
	b.FindRigs()
	got, err := b.APNs()
	if err != nil || got.KeyID != "KEY1" || got.TeamID != "TEAM1" || got.Topic != "com.x.initech" || got.KeyPath != "/k/AuthKey.p8" || got.Host() != appserve.APNsProduction {
		t.Errorf("one block: %+v %v", got, err)
	}
	mk("a", block)
	b.FindRigs()
	if _, err := b.APNs(); err != nil {
		t.Errorf("two equal blocks: %v", err)
	}
	mk("a", strings.Replace(block, "KEY1", "KEY2", 1))
	b.FindRigs()
	if _, err := b.APNs(); err == nil || !strings.Contains(err.Error(), "different apns blocks") {
		t.Errorf("two different blocks: %v", err)
	}
}

// ini-r0q.16 AC1: the waiting read is one bd list of waiting_on_nelson in the
// rig's root; a rig with beads off makes no call.
func TestAppServeWaiting_OneBdListInTheRigRoot(t *testing.T) {
	dir := t.TempDir()
	writeBasicConfig(t, dir, "demo")
	l := &effortLister{out: `[{"id":"ini-a","title":"Choose","assignee":"super"}]`}
	got, err := (&appBackend{runner: l}).Waiting(appserve.Rig{Name: "demo", Root: dir})
	if err != nil || len(got) != 1 || got[0] != (appserve.WaitingBead{ID: "ini-a", Title: "Choose", Assignee: "super"}) {
		t.Fatalf("waiting = %+v %v", got, err)
	}
	if len(l.calls) != 1 || l.calls[0] != "bd list --status waiting_on_nelson --json" || l.dirs[0] != dir {
		t.Errorf("calls = %q in %q, want one bd list in %s", l.calls, l.dirs, dir)
	}
	off := t.TempDir()
	os.WriteFile(filepath.Join(off, "initech.yaml"), []byte("project: off\nroot: "+off+"\nroles:\n  - eng1\nbeads:\n  enabled: false\n"), 0o644)
	l.calls = nil
	if got, err := (&appBackend{runner: l}).Waiting(appserve.Rig{Root: off}); err != nil || len(got) != 0 || len(l.calls) != 0 {
		t.Errorf("beads off: %v %v, calls %q", got, err, l.calls)
	}
}

// A Codex seat has the conversation the TUI names, when it is one of Codex's,
// and is empty only when the TUI knows it has said nothing.
func TestAppServePanes_ASeatHasItsOwnEnginesConversation(t *testing.T) {
	skipWindows(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := shortProjectDir(t)
	writeBasicConfig(t, dir, "demo")
	day := filepath.Join(home, ".codex", "sessions", "2026", "12", "01")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(day, "rollout-2026-12-01T10-00-00-01a2a32f-0000-7000-8000-000000000001.jsonl")
	auth := filepath.Join(home, ".codex", "auth.json")
	grok := filepath.Join(home, ".grok", "sessions", "%2Fwork", "01a2a32f-0000-7000-8000-000000000002", "updates.jsonl")
	if err := os.MkdirAll(filepath.Dir(grok), 0o700); err != nil {
		t.Fatal(err)
	}
	agy := agylog.Path("01a2a32f-0000-4000-8000-000000000003")
	if err := os.MkdirAll(filepath.Dir(agy), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{own, auth, grok, filepath.Join(home, ".grok", "auth.json"), agy, filepath.Join(agylog.Dir(), "history.jsonl")} {
		if err := os.WriteFile(f, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	panes := `[{"name":"a","engine":"codex","alive":true,"session_file":"` + own + `","strip":["one"],"draft":"half a"},
	 {"name":"b","engine":"codex","alive":true,"session_file":"` + auth + `"},
	 {"name":"c","engine":"codex","alive":true,"session_none":true},
	 {"name":"d","engine":"grok","alive":true,"session_file":"` + own + `"},
	 {"name":"e","engine":"grok","alive":true,"session_file":"` + grok + `"},
	 {"name":"f","engine":"codex","alive":true,"session_file":"` + grok + `"},
	 {"name":"g","engine":"grok","alive":true,"session_file":"` + filepath.Join(home, ".grok", "auth.json") + `"},
	 {"name":"h","engine":"agy","alive":true,"session_file":"` + agy + `"},
	 {"name":"i","engine":"agy","alive":true,"session_file":"` + filepath.Join(agylog.Dir(), "history.jsonl") + `"},
	 {"name":"j","engine":"grok","alive":true,"session_file":"` + agy + `"}]`
	sock := tui.SocketPath(dir, "demo")
	serveFakeTUI(t, sock, tui.IPCResponse{OK: true, Data: panes})
	got, err := (&appBackend{runner: &iexec.DefaultRunner{}}).PanesFor(appserve.Rig{Name: "demo", Root: dir, Socket: sock}, "a")
	if err != nil || len(got) != 10 {
		t.Fatalf("panes = %+v %v", got, err)
	}
	for i, want := range []string{own, "", "", "", grok, "", "", agy, "", ""} {
		if got[i].SessionFile != want || !got[i].OtherEngine || got[i].SaidNothing != (i == 2) {
			t.Errorf("%s: %+v, want file %q", got[i].Name, got[i], want)
		}
	}
	// What the poll compares for a TUI too old to say whose texts changed.
	if a, b := got[0], got[1]; a.Strip == nil || len(*a.Strip) != 1 || a.Draft == nil || *a.Draft != "half a" || b.Strip != nil || b.Draft != nil {
		t.Errorf("texts %v %v and %v %v, want as the list has them", a.Strip, a.Draft, b.Strip, b.Draft)
	}
}

// status --json names the engine, null when it is not known.
func TestStatusJSON_NamesTheEngine(t *testing.T) {
	stdout, _, _ := l6omStatus(t, `[{"name":"a","alive":true,"agent_type":"generic","engine":"grok"},{"name":"b","alive":true,"agent_type":"codex"},{"name":"c","alive":true,"agent_type":"generic"}]`)
	got := l6omByRole(t, l6omObjects(t, stdout))
	if got["a"]["engine"] != "grok" || got["b"]["engine"] != "codex" || got["c"]["engine"] != nil {
		t.Errorf("engines %v %v %v, want grok, codex and null", got["a"]["engine"], got["b"]["engine"], got["c"]["engine"])
	}
}

// The conversation asked for is named in the question to the TUI, by the app
// service and by initech last; a poll of the pane list names none.
func TestConversationWanted_IsNamedToTheTUI(t *testing.T) {
	skipWindows(t)
	dir := shortProjectDir(t)
	writeBasicConfig(t, dir, "demo")
	sock := tui.SocketPath(dir, "demo")
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	asked := make(chan string, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadBytes('\n')
			var req tui.IPCRequest
			json.Unmarshal(line, &req)
			asked <- req.Action + " " + req.Target
			c.Write([]byte(`{"ok":true,"data":"[]"}` + "\n"))
			c.Close()
		}
	}()
	b, rig := &appBackend{runner: &iexec.DefaultRunner{}}, appserve.Rig{Name: "demo", Root: dir, Socket: sock}
	t.Setenv("INITECH_SOCKET", sock)
	for want, ask := range map[string]func(){
		"list ":     func() { b.Panes(rig) },
		"list eng1": func() { b.PanesFor(rig, "eng1") },
		"list eng2": func() { lastTranscript("eng2") },
	} {
		ask()
		if got := <-asked; got != want {
			t.Errorf("asked %q, want %q", got, want)
		}
	}
}

// A TUI that does not know the question is asked once, until its socket is
// another one; the answer of one that does is passed on whole.
func TestAppServePaneTexts_AnOlderTUIIsAskedOnce(t *testing.T) {
	skipWindows(t)
	dir := shortProjectDir(t)
	writeBasicConfig(t, dir, "demo")
	sock := tui.SocketPath(dir, "demo")
	rig := appserve.Rig{Name: "demo", Root: dir, Socket: sock}
	b := &appBackend{runner: &iexec.DefaultRunner{}}
	n := serveFakeTUI(t, sock, tui.IPCResponse{Error: `unknown action "pane_text"`})
	for range 3 {
		if _, _, err := b.PaneTexts(rig, ""); !errors.Is(err, appserve.ErrNoPaneText) {
			t.Fatalf("err %v, want ErrNoPaneText", err)
		}
	}
	if n.Load() != 1 {
		t.Errorf("an older TUI was asked %d times, want once", n.Load())
	}
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.PaneTexts(rig, ""); err == nil || errors.Is(err, appserve.ErrNoPaneText) {
		t.Errorf("no TUI: %v", err)
	}
	serveFakeTUI(t, sock, tui.IPCResponse{OK: true, Data: `{"mark":"m:1","panes":[{"name":"eng1","strip":["a"],"draft":"x\ny"},{"name":"eng2","strip":null,"draft":null}]}`})
	next, panes, err := b.PaneTexts(rig, "")
	if err != nil || next != "m:1" || len(panes) != 2 || (*panes[0].Strip)[0] != "a" || *panes[0].Draft != "x\ny" || panes[1].Strip != nil || panes[1].Draft != nil {
		t.Errorf("mark %q, panes %+v, %v", next, panes, err)
	}
}
