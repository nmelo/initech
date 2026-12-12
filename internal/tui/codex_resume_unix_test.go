package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The metadata server and interactive stand-in share a single executable.
// Only the newest CLI thread in this exact directory can recall the turn.
// An unfiltered query gets a newer exec run. Wrong ordering gets an old chat.
const wakeCodexScript = `#!/bin/sh
set -eu
case " $* " in *" --version "*) exit 0;; esac
dir=$(pwd -P)
[ "$1" = --no-daemon ]
shift
for value in "INITECH_SOCKET=$INITECH_SOCKET" "INITECH_AGENT=$INITECH_AGENT" "BEADS_ACTOR=$BEADS_ACTOR"; do
    [ "$1" = -c ] && [ "$2" = "shell_environment_policy.set.$value" ] || exit 3
    shift 2
done
id=$(cat thread)
mode=$(cat mode)
if [ "$1" = app-server ]; then
    [ "$*" = 'app-server --listen stdio://' ]
    read -r init
    printf '%s\n' '{"id":1,"result":{}}'
    read -r request
    case "$request" in *'"initialized"'*) read -r request;; esac
    case "$request" in *'"thread/list"'*) ;; *) exit 4;; esac
    case "$request" in *'"cwd":"'"$dir"'"'*) ;; *) exit 5;; esac
    case "$request" in *'"sourceKinds":["cli"]'*) ;; *) id=00000000-0000-4000-8000-000000000003;; esac
    case "$request" in *'"sortKey":"updated_at"'*) ;; *) id=00000000-0000-4000-8000-000000000004;; esac
    case "$request" in *'"useStateDbOnly":true'*) ;; *) exit 6;; esac
    case "$mode" in
        unsupported) exit 2;;
        empty) echo '{"id":2,"result":{"data":[]}}';;
        *) printf '{"id":2,"result":{"data":[{"source":"cli","cwd":"%s","id":"%s"}]}}\n' "$dir" "$id";;
    esac
    if read -r extra; then exit 7; fi
    echo closed > query
    exit 0
fi
settings='-m test -c model_reasoning_effort=high -s read-only -a never'
case "$*" in
    "$settings") echo new > active;;
    "$settings resume $id")
        if [ "$mode" = exited ]; then echo 'no such session'; exit 1; fi
        cat turn > active;;
    *) exit 8;;
esac
if [ "$mode" = dialog ]; then
    printf 'Folder access\n\n› 1. Trust and continue\n\n  enter continue · esc back\n'
else
    printf '\n› Ask Codex to do anything\n\n'
fi
exec cat
`

func wakeRead(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func wakeSeat(t *testing.T, name, dir, id, mode string) *Pane {
	t.Helper()
	for file, text := range map[string]string{"codex": wakeCodexScript, "thread": id, "mode": mode, "turn": "remember " + name} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := PaneConfig{Name: name, Dir: dir, AgentType: "codex", Env: agentIdentityEnv(name, "/unused"),
		Command: []string{filepath.Join(dir, "codex"), "-m", "test", "-c", "model_reasoning_effort=high", "-s", "read-only", "-a", "never"}}
	return NewParkedPane(cfg, 24, 100)
}

func wakeTUI(t *testing.T, seats ...*Pane) *TUI {
	t.Helper()
	app := newTestTUI(seats...)
	app.projectRoot = t.TempDir()
	app.agentEvents = make(chan AgentEvent, 32)
	t.Cleanup(func() {
		for _, p := range app.panes {
			p.Close()
		}
	})
	return app
}

func wakeCommand(t *testing.T, app *TUI, name string) IPCResponse {
	t.Helper()
	c := &dispatchConn{}
	app.handleIPCResume(c, IPCRequest{Target: name})
	return decodeDispatchResponse(t, c)
}

const wakeFirst = "00000000-0000-4000-8000-000000000001"

func TestCodexWakeTwoSeats(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for codex")
	}
	outer := t.TempDir()
	child := filepath.Join(outer, "nested")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(child, alias); err != nil {
		t.Fatal(err)
	}
	seats := []*Pane{wakeSeat(t, "left", outer, wakeFirst, "ok"), wakeSeat(t, "right", alias, "00000000-0000-4000-8000-000000000002", "ok")}
	app := wakeTUI(t, seats...)
	for _, seat := range seats {
		if err := app.resumePane(seat, "startup stagger"); err != nil {
			t.Fatal(err)
		}
		if got := wakeRead(t, seat.cfg.Dir, "active"); got != "remember "+seat.name {
			t.Errorf("first boot of %s recalled %q", seat.name, got)
		}
		if err := app.suspendAgent(seat.name); err != nil {
			t.Fatal(err)
		}
	}
	for _, seat := range seats {
		if r := wakeCommand(t, app, seat.name); !r.OK || r.Data != "resumed "+seat.name+"; no queued messages" {
			t.Fatalf("%+v", r)
		}
		if got := wakeRead(t, seat.cfg.Dir, "active"); got != "remember "+seat.name {
			t.Errorf("%s resumed with %q", seat.name, got)
		}
		if _, err := os.Stat(filepath.Join(seat.cfg.Dir, "query")); err != nil {
			t.Errorf("query did not exit on EOF: %v", err)
		}
		p, _ := app.findLocalPane(seat.name)
		if containsArg(p.cfg.Command, "resume") {
			t.Error("wake changed the restart command")
		}
	}
}

func TestCodexWakeOutcomes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for codex")
	}
	for _, mode := range []string{"empty", "unsupported", "exited", "dialog"} {
		t.Run(mode, func(t *testing.T) {
			p := wakeSeat(t, "seat", t.TempDir(), wakeFirst, mode)
			app := wakeTUI(t, p)
			if err := app.fleetState().SetSuspended(agentKey(p), true); err != nil {
				t.Fatal(err)
			}
			r := wakeCommand(t, app, p.name)
			live, _ := app.findLocalPane(p.name)
			if live.IsSuspended() || !live.IsAlive() {
				t.Fatal("seat stayed asleep")
			}
			switch mode {
			case "dialog":
				if !r.OK || !live.readAgentFrame().dialog || wakeRead(t, p.cfg.Dir, "active") != "remember seat" {
					t.Fatalf("did not leave Codex at its question: %+v", r)
				}
				return
			case "empty":
				if !r.OK || r.Data != "resumed seat; no queued messages" || wakeRead(t, p.cfg.Dir, "query") != "closed" {
					t.Fatalf("empty: %+v", r)
				}
			default:
				why := "Codex conversation lookup failed"
				if mode == "exited" {
					why = "Codex exited while resuming"
				}
				if r.OK || r.Error != "seat is awake with a new session: its earlier conversation could not be continued ("+why+"); re-dispatch its bead" {
					t.Fatalf("wrong fallback: %+v", r)
				}
			}
			if got := wakeRead(t, p.cfg.Dir, "active"); got != "new" {
				t.Fatalf("fallback: %q", got)
			}
		})
	}
}

func TestCodexRestartTwoSeats(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script stands in for codex")
	}
	left := wakeSeat(t, "left", t.TempDir(), wakeFirst, "ok")
	right := wakeSeat(t, "right", t.TempDir(), "00000000-0000-4000-8000-000000000002", "ok")
	app := wakeTUI(t, left, right)
	for i, seat := range []*Pane{left, right} {
		if err := app.resumePane(seat, "startup stagger"); err != nil {
			t.Fatal(err)
		}
		// Another turn and another thread before restart. A cached choice
		// from boot or a stale active file cannot satisfy this assertion.
		dir := seat.cfg.Dir
		if err := os.WriteFile(filepath.Join(dir, "turn"), []byte("later "+seat.name), 0600); err != nil {
			t.Fatal(err)
		}
		thread := []string{"00000000-0000-4000-8000-000000000005", "00000000-0000-4000-8000-000000000006"}[i]
		if err := os.WriteFile(filepath.Join(dir, "thread"), []byte(thread), 0600); err != nil {
			t.Fatal(err)
		}
		old, _ := app.findLocalPane(seat.name)
		old.EnqueueMessage("keep me", true)
		conn := &dispatchConn{}
		app.handleIPCRestart(conn, IPCRequest{Target: seat.name})
		if r := decodeDispatchResponse(t, conn); !r.OK || r.Data != "carried 1 held message(s)" {
			t.Fatalf("restart %s: %+v", seat.name, r)
		}
		live, _ := app.findLocalPane(seat.name)
		if !live.IsAlive() || live == old || containsArg(live.cfg.Command, "resume") || f6kgTexts(live.DrainQueue()) != "keep me" {
			t.Errorf("restart of %s did not transfer its mail and original command", seat.name)
		}
		if got := wakeRead(t, dir, "active"); got != "later "+seat.name {
			t.Errorf("restart of %s recalled %q", seat.name, got)
		}
	}
}
