package tui

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Command errors over the real socket have one line and name no obsolete command.

// refusalOverSocket sends req to tu over a real socket and returns the
// reply.
func refusalOverSocket(t *testing.T, tu *TUI, req IPCRequest) IPCResponse {
	t.Helper()
	dir, err := os.MkdirTemp("", "cid") // short: a socket path has a length limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	cleanup, err := tu.startIPC(filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	conn, err := DialIPC(filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("no reply: %v", err)
	}
	var resp IPCResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("reply %q: %v", line, err)
	}
	return resp
}

// refusedWithout asserts resp is a refusal (the CLI exits 1 on it, as
// before) carrying want and never "post".
func refusedWithout(t *testing.T, what string, resp IPCResponse, want string) {
	t.Helper()
	if resp.OK {
		t.Fatalf("%s outside a pane was accepted: %+v", what, resp)
	}
	if strings.Contains(strings.ToLower(resp.Error), "post") {
		t.Errorf("%s outside a pane names post: %q", what, resp.Error)
	}
	if !strings.Contains(resp.Error, want) {
		t.Errorf("%s outside a pane: %q, want it to say %q", what, resp.Error, want)
	}
}

// AC1, red first: cron add passes the identity check's own words through.
func TestConnIdentity_CronAddOutsideAPaneNamesNoPost(t *testing.T) {
	tu, _ := cronTUI(t) // the schedule's identity is the real check
	resp := refusalOverSocket(t, tu, cronAddReq("", CronAddRequest{To: "qa1", At: "09:30 weekdays", Message: "standup"}))
	refusedWithout(t, "cron add", resp, NeedAgent)
}

func TestConnIdentity_OperatorRemovesJobOverSocket(t *testing.T) {
	tu, _ := cronTUI(t, newEmuPane("eng1", 80, 24))
	// A test runner can itself have an initech ancestor.
	tu.probeCommand = callerIs("")
	add := cronAddReq("", CronAddRequest{To: "qa1", At: "09:30", Message: "review"})
	add.Action, add.For = "cron_add_for", "eng1"
	if r := refusalOverSocket(t, tu, add); !r.OK {
		t.Fatal(r.Error)
	}
	if r := refusalOverSocket(t, tu, IPCRequest{Action: "cron_remove", Target: "s1"}); !r.OK || len(tu.sched.snapshot()) != 0 {
		t.Fatalf("remove %+v", r)
	}
}

func TestConnIdentity_WatchSetOutsideAPaneNamesNoPost(t *testing.T) {
	tu := watchTUI(t)
	resp := refusalOverSocket(t, tu, setIPC("", beadReq("ini-a", "read it")))
	refusedWithout(t, "watch set", resp, NeedAgent)
}

func TestConnIdentity_StripOutsideAPaneNamesNoPost(t *testing.T) {
	tu := newTestTUI(newEmuPane("eng1", 80, 24))
	tu.strips = loadStripBook(filepath.Join(t.TempDir(), "strip.yaml"), time.Now())
	resp := refusalOverSocket(t, tu, IPCRequest{Action: "strip", Target: "eng1", Items: []string{"a"}})
	refusedWithout(t, "strip", resp, NeedAgent)
}

// The platform refusals name no command either.
func TestConnIdentity_PlatformRefusalsNameNoPost(t *testing.T) {
	for platform, want := range map[string]string{
		"windows": "this command is not available on Windows in this release: initech cannot tell which agent's pane a call comes from over this transport",
		"plan9":   "this command is not available on plan9: initech cannot tell which agent pane a call comes from there",
	} {
		err := connPlatformError(platform)
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v, want %q", platform, err, want)
		}
	}
	for _, platform := range []string{"darwin", "linux"} { // the twin: these identify
		if err := connPlatformError(platform); err != nil {
			t.Errorf("%s refused: %v", platform, err)
		}
	}
}
