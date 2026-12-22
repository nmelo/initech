package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// The switch as Claude Code 2.1.355 records it, rebuilt from its field names
// only: a system record naming both models, then the next reply on the new
// one. No line here is taken from a conversation.

const testSessionID = "11111111-2222-3333-4444-555555555555"

// seatRig is one Claude seat with its conversation file and the session file
// Claude Code keeps for the seat's process on a process table of its own.
type seatRig struct {
	t    *testing.T
	p    *Pane
	tui  *TUI
	tail journalTail
	file string
	at   time.Time
	line *lineRecorder
	n    int

	procs map[int]testProc
}

func newSeatRig(t *testing.T, name string, args ...string) *seatRig {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "projects", "seat")
	for _, d := range []string{dir, filepath.Join(root, "sessions")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p := testPane(name)
	p.agentType = config.AgentTypeClaudeCode
	p.cfg.Command = append([]string{"claude", "--continue"}, args...)
	p.jsonlDir = dir
	p.pid = seatShell
	p.startedAt = time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
	panes := []*Pane{p}
	if name != "super" {
		panes = append(panes, testPane("super"))
	}
	r := &seatRig{t: t, p: p, tui: newTestTUI(panes...), file: filepath.Join(dir, testSessionID+".jsonl"),
		at: p.startedAt.Add(time.Minute), line: recordInitechLines(t)}
	r.procs = map[int]testProc{seatShell: {1, "sh"}, seatClaude: {seatShell, "claude"}}
	orig := seatProcs
	t.Cleanup(func() { seatProcs = orig })
	seatProcs.parent = func(pid int) (int, error) { return r.procs[pid].parent, r.live(pid) }
	seatProcs.name = func(pid int) (string, error) { return r.procs[pid].name, r.live(pid) }
	seatProcs.start = func(pid int) (time.Time, error) { return seatStart.Add(time.Duration(pid) * time.Second), r.live(pid) }
	r.session(seatClaude, testSessionID)
	return r
}

// The seat's processes: initech's sh wrapper, and claude under it.
const seatShell, seatClaude = 100, 101

var seatStart = time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)

type testProc struct {
	parent int
	name   string
}

func (r *seatRig) live(pid int) error {
	if _, ok := r.procs[pid]; !ok {
		return os.ErrNotExist
	}
	return nil
}

// session writes Claude Code's own record of which session a process runs.
func (r *seatRig) session(pid int, id string) {
	r.t.Helper()
	r.sessionFile(pid, map[string]any{"pid": pid, "sessionId": id, "kind": "interactive", "entrypoint": "cli",
		"procStart": seatStart.Add(time.Duration(pid) * time.Second).Format("Mon Jan _2 15:04:05 2006")})
}

func (r *seatRig) sessionFile(pid int, fields map[string]any) {
	r.t.Helper()
	b, _ := json.Marshal(fields)
	f := filepath.Join(filepath.Dir(filepath.Dir(r.p.jsonlDir)), "sessions", fmt.Sprintf("%d.json", pid))
	if err := os.WriteFile(f, b, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// append adds records to file, each a second after the last.
func (r *seatRig) append(file string, recs ...map[string]any) {
	r.t.Helper()
	var b strings.Builder
	for _, rec := range recs {
		r.at = r.at.Add(time.Second)
		if _, set := rec["timestamp"]; !set {
			rec["timestamp"] = r.at.Format(time.RFC3339Nano)
		}
		if _, set := rec["sessionId"]; !set {
			rec["sessionId"] = testSessionID
		}
		if _, set := rec["entrypoint"]; !set {
			rec["entrypoint"] = "cli"
		}
		line, err := json.Marshal(rec)
		if err != nil {
			r.t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := f.WriteString(b.String()); err != nil {
		r.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		r.t.Fatal(err)
	}
}

// writeTo appends to file and polls.
func (r *seatRig) writeTo(file string, recs ...map[string]any) {
	r.t.Helper()
	r.append(file, recs...)
	r.poll()
}

func (r *seatRig) write(recs ...map[string]any) { r.t.Helper(); r.writeTo(r.file, recs...) }

// poll is one journal poll and one maintenance pass.
func (r *seatRig) poll() {
	r.p.journalTick(&r.tail)
	r.at = r.at.Add(time.Second)
	r.tui.modalMaintenance(r.at)
}

// reply is an assistant record that ends its turn.
func (r *seatRig) reply(model, effort string) map[string]any {
	r.n++
	rec := map[string]any{"type": "assistant", "message": map[string]any{
		"id": fmt.Sprintf("msg_%d", r.n), "model": model, "stop_reason": "end_turn",
		"content": []map[string]any{{"type": "text", "text": "reply"}}}}
	if effort != "" {
		rec["effort"], rec["perTurnEffort"] = effort, effort
	}
	return rec
}

const switchNotice = "Opus 5.6's safeguards flagged this message. Our intentionally broad safeguards may flag safe work. Switched to Opus 4.8.\n\nDetails: `[x]`"

func toolSwitch(from, to string) map[string]any {
	return map[string]any{"type": "system", "subtype": "model_refusal_fallback", "level": "warning",
		"direction": "retry", "trigger": "refusal", "originalModel": from, "fallbackModel": to, "content": switchNotice}
}

// The tool itself moves a seat from Opus 5.6 to
// Opus 4.8. super gets one line, though the switch record and every reply
// after it show the same switch.
func TestModelWatch_AToolSwitchReachesSuperOnce(t *testing.T) {
	r := newSeatRig(t, "sec", "--model", "claude-opus-5-6[1m]", "--effort", "high")
	r.write(r.reply("claude-opus-5-6", "high"), r.reply("claude-opus-5-6", "high"))
	if got := r.line.all(); len(got) != 0 {
		t.Fatalf("lines before the switch: %q", got)
	}
	r.write(toolSwitch("claude-opus-5-6", "claude-opus-4-8"))
	r.write(r.reply("claude-opus-4-8", "high"), r.reply("claude-opus-4-8", "high"))
	got := r.line.waitFor(1)
	for range 3 {
		r.poll()
	}
	if got = r.line.all(); len(got) != 1 {
		t.Fatalf("lines %d %q, want one", len(got), got)
	}
	for _, want := range []string{"super|initech|[from initech] sec ", "claude-opus-5-6[1m] high", "claude-opus-4-8", "Opus 5.6's safeguards flagged this message."} {
		if !strings.Contains(got[0], want) {
			t.Errorf("line %q lacks %q", got[0], want)
		}
	}
	if strings.Contains(got[0], "Details") {
		t.Errorf("line %q carries more than the notice's first sentence", got[0])
	}
}

func testPID() int { return os.Getpid() }

func skipWithoutProcessTable(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("no process table reader on " + runtime.GOOS)
	}
}
