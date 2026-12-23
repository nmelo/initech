package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/agylog"
	"github.com/nmelo/initech/internal/codexlog"
	"github.com/nmelo/initech/internal/config"
)

// ini-k5he: which conversation file each Codex seat has.

// codexHome is a home folder with Codex conversations, and the clock and the
// machine a seatFiles sees.
type codexHome struct {
	*testing.T
	dir      string
	files    seatFiles
	at       time.Time
	tree     *procTree
	held     map[int][]string
	err      error
	asks     [][]int // the processes of each read
	threads  []string
	threadID string
	threadIs error
}

func newCodexHome(t *testing.T) *codexHome {
	t.Helper()
	h := &codexHome{T: t, dir: t.TempDir(), at: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		tree: &procTree{byPID: map[int]procEntry{}, children: map[int][]int{}}, held: map[int][]string{}}
	t.Setenv("HOME", h.dir)
	t.Setenv("USERPROFILE", h.dir)
	h.files = seatFiles{
		now:  func() time.Time { return h.at },
		tree: func(time.Time) (*procTree, error) { return h.tree, nil },
		open: func(_ context.Context, pids []int) (map[int][]string, error) {
			h.asks = append(h.asks, append([]int(nil), pids...))
			return h.held, h.err
		},
		thread: func(_ context.Context, cfg PaneConfig, _ string) (string, error) {
			h.threads = append(h.threads, cfg.Name)
			return h.threadID, h.threadIs
		},
	}
	return h
}

func (h *codexHome) proc(pid, parent int, comm string) {
	h.tree.byPID[pid] = procEntry{pid: pid, ppid: parent, comm: comm}
	h.tree.children[parent] = append(h.tree.children[parent], pid)
}

func codexTestID(n int) string { return fmt.Sprintf("01a2a32f-0000-7000-8000-%012d", n) }

// conversation writes conversation n, last written ago before now.
func (h *codexHome) conversation(n int, ago time.Duration, source string) string {
	h.Helper()
	path := filepath.Join(h.dir, ".codex", "sessions", "2026", "12", "01", "rollout-2026-12-01T10-00-00-"+codexTestID(n)+".jsonl")
	head := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":"/work/demo",%s}}`, codexTestID(n), source) + "\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		h.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(head), 0o600); err != nil {
		h.Fatal(err)
	}
	if err := os.Chtimes(path, h.at.Add(-ago), h.at.Add(-ago)); err != nil {
		h.Fatal(err)
	}
	return path
}

const ownSession = `"source":"cli","thread_source":"user"`

func (h *codexHome) want(when string, seats []seatState, wanted string, want map[string]seatFile) {
	h.Helper()
	if got := h.files.of(seats, wanted); !reflect.DeepEqual(got, want) {
		h.Errorf("%s: %+v, want %+v", when, got, want)
	}
}

// One program for all seats, whatever their number, and none again while
// nothing changes for a minute.
func TestCodexFiles_OneReadForEverySeat(t *testing.T) {
	for _, n := range []int{1, 10, 30} {
		h := newCodexHome(t)
		var seats []seatState
		want := map[string]seatFile{}
		for i := range n {
			pid := 100 + i
			h.proc(pid, 1, "codex")
			path := h.conversation(i, time.Minute, ownSession)
			h.held[pid] = []string{"/dev/ttys001", path}
			name := fmt.Sprintf("eng%d", i)
			seats = append(seats, seatState{name: name, engine: EngineCodex, pid: pid, changed: h.at.Add(-time.Hour)})
			want[name] = seatFile{path: path}
		}
		for s := 0; s < 60; s += 10 {
			h.want(fmt.Sprintf("%d seats, %d s", n, s), seats, "eng0", want)
			h.at = h.at.Add(10 * time.Second)
		}
		if len(h.asks) != 1 || len(h.asks[0]) != n {
			t.Errorf("%d seats: %d reads in a minute, want one for all", n, len(h.asks))
		}
		h.want("a minute on", seats, "", want)
		if len(h.asks) != 2 {
			t.Errorf("%d seats: %d reads after a minute, want 2", n, len(h.asks))
		}
	}
}

// The seat's own Codex answers: under a wrapper it is the first below the
// pane, and one the seat starts from its shell is never asked.
func TestCodexFiles_OnlyTheSeatsOwnCodexIsAsked(t *testing.T) {
	h := newCodexHome(t)
	h.proc(10, 1, "sh")
	h.proc(11, 10, "codex")
	h.proc(12, 11, "zsh")
	h.proc(13, 12, "codex")
	mine, inner := h.conversation(1, time.Hour, ownSession), h.conversation(2, 0, ownSession)
	h.held[11], h.held[13] = []string{mine}, []string{inner}
	h.want("a wrapper, and a codex below", []seatState{{name: "eng1", engine: EngineCodex, pid: 10}}, "", map[string]seatFile{"eng1": {path: mine}})
	if fmt.Sprint(h.asks) != "[[11]]" {
		t.Errorf("asked of %v, want the first codex alone", h.asks)
	}
}

// Of what the process holds, only the seat's own conversation counts, and of
// several the one written last.
func TestCodexFiles_WhichFileIsTheSeats(t *testing.T) {
	sub := `"source":{"subagent":{}},"thread_source":"subagent"`
	for name, c := range map[string]struct {
		held func(h *codexHome) []string
		want func(h *codexHome) seatFile
	}{
		"said nothing": {func(h *codexHome) []string { return []string{"/dev/ttys001", "/dev/null"} },
			func(h *codexHome) seatFile { return seatFile{none: true} }},
		"after a clear": {func(h *codexHome) []string {
			return []string{h.conversation(1, time.Hour, ownSession), h.conversation(2, time.Second, ownSession)}
		}, func(h *codexHome) seatFile {
			return seatFile{path: h.conversation(2, time.Second, ownSession)}
		}},
		"after a resume and a message": {func(h *codexHome) []string {
			return []string{h.conversation(1, time.Second, ownSession), h.conversation(2, time.Hour, ownSession)}
		}, func(h *codexHome) seatFile {
			return seatFile{path: h.conversation(1, time.Second, ownSession)}
		}},
		"a subagent wrote last": {func(h *codexHome) []string {
			return []string{h.conversation(1, time.Hour, ownSession), h.conversation(2, 0, sub)}
		}, func(h *codexHome) seatFile { return seatFile{path: h.conversation(1, time.Hour, ownSession)} }},
		"a folder of its own": {func(h *codexHome) []string {
			return []string{"/elsewhere/sessions/2026/12/01/rollout-2026-12-01T10-00-00-" + codexTestID(1) + ".jsonl"}
		}, func(h *codexHome) seatFile { return seatFile{} }},
	} {
		h := newCodexHome(t)
		h.proc(10, 1, "codex")
		h.held[10] = c.held(h)
		h.want(name, []seatState{{name: "eng1", engine: EngineCodex, pid: 10}}, "", map[string]seatFile{"eng1": c.want(h)})
	}
}

// Asked again when the seat's state or process changes, and for a moment after
// a change, since the file of a turn that began can come a little later.
func TestCodexFiles_AskedAgainWhenATurnBegins(t *testing.T) {
	h := newCodexHome(t)
	h.proc(10, 1, "codex")
	h.held[10] = []string{"/dev/null"}
	seat := seatState{name: "eng1", engine: EngineCodex, pid: 10, changed: h.at.Add(-time.Hour)}
	h.want("at rest", []seatState{seat}, "", map[string]seatFile{"eng1": {none: true}})
	h.at = h.at.Add(10 * time.Second)
	seat.changed = h.at
	h.want("a turn began, no file yet", []seatState{seat}, "", map[string]seatFile{"eng1": {none: true}})
	path := h.conversation(1, 0, ownSession)
	h.held[10] = []string{path}
	h.at = h.at.Add(seatFilesSettle)
	h.want("a moment later", []seatState{seat}, "", map[string]seatFile{"eng1": {path: path}})
	h.at = h.at.Add(10 * time.Second)
	h.want("settled", []seatState{seat}, "", map[string]seatFile{"eng1": {path: path}})
	if len(h.asks) != 3 {
		t.Errorf("%d reads, want 3", len(h.asks))
	}
	h.proc(20, 1, "codex")
	h.held[20] = []string{"/dev/null"}
	seat.pid = 20
	h.want("another process", []seatState{seat}, "", map[string]seatFile{"eng1": {none: true}})
}

// A seat brought back into its conversation is in it from the start, before
// its Codex has started or opened the file. It has not "said nothing", nor when
// that file is gone.
func TestCodexFiles_AResumedSeatIsInItsConversationAtOnce(t *testing.T) {
	h := newCodexHome(t)
	h.proc(10, 1, "codex")
	h.proc(20, 1, "sh") // its codex has not started yet
	h.held[10] = []string{"/dev/null"}
	path := h.conversation(1, time.Hour, ownSession)
	for _, pid := range []int{10, 20} {
		name := fmt.Sprint("eng", pid)
		h.want(name, []seatState{{name: name, engine: EngineCodex, pid: pid, resumed: codexTestID(1)}}, "", map[string]seatFile{name: {path: path}})
	}
	h.want("its file is gone", []seatState{{name: "eng3", engine: EngineCodex, pid: 10, resumed: codexTestID(9)}}, "", map[string]seatFile{"eng3": {}})
	next := h.conversation(2, 0, ownSession)
	h.held[10] = []string{path, next}
	h.at = h.at.Add(seatFilesKeep)
	h.want("after a clear", []seatState{{name: "eng10", engine: EngineCodex, pid: 10, resumed: codexTestID(1)}}, "", map[string]seatFile{"eng10": {path: next}})
}

// Asked before its Codex is up, a seat is not known; that stands for a few
// seconds, not a minute (seen on a real seat right after its window started).
func TestCodexFiles_NotKnownIsAskedAgainSoon(t *testing.T) {
	h := newCodexHome(t)
	h.proc(10, 1, "sh")
	seat := []seatState{{name: "eng1", engine: EngineCodex, pid: 10, changed: h.at.Add(-time.Hour)}}
	h.want("before its codex is up", seat, "", map[string]seatFile{"eng1": {}})
	h.proc(11, 10, "codex")
	h.held[11] = []string{"/dev/null"}
	h.want("at once", seat, "", map[string]seatFile{"eng1": {}})
	h.at = h.at.Add(seatFilesRetry)
	h.want("a few seconds later", seat, "", map[string]seatFile{"eng1": {none: true}})
	h.at = h.at.Add(seatFilesRetry)
	h.want("known", seat, "", map[string]seatFile{"eng1": {none: true}})
	if len(h.asks) != 1 {
		t.Errorf("%d reads of open files, want one, once its codex is up", len(h.asks))
	}
}

// A read that fails, or says nothing of a process, is not "said nothing": what
// is known of the same process stands, and of a new one nothing is known.
func TestCodexFiles_AFailedReadIsNotSaidNothing(t *testing.T) {
	h := newCodexHome(t)
	h.proc(10, 1, "codex")
	path := h.conversation(1, 0, ownSession)
	h.held[10] = []string{path}
	seat := []seatState{{name: "eng1", engine: EngineCodex, pid: 10}}
	h.want("read", seat, "", map[string]seatFile{"eng1": {path: path}})
	for name, set := range map[string]func(){
		"failed": func() { h.held, h.err = nil, errors.New("lsof took too long") },
		"silent": func() { h.held, h.err = map[int][]string{}, nil },
	} {
		set()
		h.at = h.at.Add(2 * time.Minute)
		h.want(name+", the same process", seat, "", map[string]seatFile{"eng1": {path: path}})
		h.proc(30, 1, "codex")
		h.want(name+", a new one", []seatState{{name: "eng2", engine: EngineCodex, pid: 30}}, "", map[string]seatFile{"eng2": {}})
		h.want(name+", its seat started anew", []seatState{{name: "eng1", engine: EngineCodex, pid: 30}}, "", map[string]seatFile{"eng1": {}})
		h.files.known["eng1"] = seatKnown{seatFile: seatFile{path: path}, pid: 10}
	}
	h.proc(40, 1, "zsh")
	h.want("no codex under the pane", []seatState{{name: "eng3", engine: EngineCodex, pid: 40}}, "", map[string]seatFile{"eng3": {}})
}

// A stopped seat keeps the file known of it. Not known, Codex is asked for it,
// for that seat alone and once, and only when its conversation is wanted.
func TestCodexFiles_AStoppedSeatIsLookedForOnlyWhenWanted(t *testing.T) {
	h := newCodexHome(t)
	h.proc(10, 1, "codex")
	path := h.conversation(1, 0, ownSession)
	h.held[10] = []string{path}
	h.files.of([]seatState{{name: "eng1", engine: EngineCodex, pid: 10}}, "")
	stopped := func(names ...string) (out []seatState) {
		for _, n := range names {
			out = append(out, seatState{name: n, engine: EngineCodex, cfg: PaneConfig{Name: n, Dir: h.dir}})
		}
		return out
	}
	h.want("stopped since", stopped("eng1"), "eng1", map[string]seatFile{"eng1": {path: path}})

	h.want("a poll", stopped("eng2", "eng3"), "", map[string]seatFile{"eng2": {}, "eng3": {}})
	if len(h.threads) != 0 {
		t.Fatalf("a poll asked Codex for %v", h.threads)
	}
	h.threadIs = errors.New("no answer")
	h.want("wanted, no answer", stopped("eng2", "eng3"), "eng2", map[string]seatFile{"eng2": {}, "eng3": {}})
	h.want("at once again", stopped("eng2"), "eng2", map[string]seatFile{"eng2": {}})
	h.at = h.at.Add(seatFilesKeep)
	h.threadID, h.threadIs = codexTestID(2), nil
	second := h.conversation(2, 0, ownSession)
	h.want("a minute later", stopped("eng2"), "eng2", map[string]seatFile{"eng2": {path: second}})
	h.want("known", stopped("eng2"), "eng2", map[string]seatFile{"eng2": {path: second}})
	h.threadID = ""
	h.want("no conversation in its folder", stopped("eng3"), "eng3", map[string]seatFile{"eng3": {none: true}})
	if got := strings.Join(h.threads, " "); got != "eng2 eng2 eng3" {
		t.Errorf("Codex was asked for %q, want each once an answer", got)
	}
}

func TestParseLsof_FilesByProcess(t *testing.T) {
	got := parseLsof([]byte("p10\nfcwd\nn/work/a b\nf3\nn/dev/null\np11\nfcwd\nn/work\np12\n"))
	if !reflect.DeepEqual(got, map[int][]string{10: {"/work/a b", "/dev/null"}, 11: {"/work"}}) {
		t.Errorf("%v", got)
	}
}

func TestProcOpenFiles_AProcessItCannotReadIsAbsent(t *testing.T) {
	proc := t.TempDir()
	fd := filepath.Join(proc, "10", "fd")
	if err := os.MkdirAll(fd, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/null", filepath.Join(fd, "3")); err != nil {
		t.Skip("no links here")
	}
	if got := procOpenFiles(proc, []int{10, 11}); !reflect.DeepEqual(got, map[int][]string{10: {"/dev/null"}}) {
		t.Errorf("%v", got)
	}
}

// The real program, on this process and a file it holds open.
func TestOpenFilesOf_SeesAFileThisProcessHolds(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		if _, err := os.Stat("/usr/sbin/lsof"); err != nil {
			t.Skip("neither /proc nor lsof")
		}
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "held"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	real, _ := filepath.EvalSymlinks(f.Name())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	held, err := openFilesOf(ctx, []int{os.Getpid(), 1 << 30})
	if err != nil || !strings.Contains(strings.Join(held[os.Getpid()], "\n"), real) || len(held) != 1 {
		t.Errorf("%d processes, %v; want this one with %s", len(held), err, real)
	}
}

// The model is the last turn's, found past lines of any length, and only what
// was added is read again.
func TestCodexModels_TheLastTurnsModel(t *testing.T) {
	h := newCodexHome(t)
	path := h.conversation(1, 0, ownSession)
	add := func(text string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(text)
		f.Close()
	}
	turn := func(model string) string {
		return `{"type":"turn_context","payload":{"model":"` + model + `"}}` + "\n"
	}
	long := `{"type":"response_item","payload":{"text":"` + strings.Repeat("x", 700<<10) + ` \"turn_context\""}}` + "\n"
	var m lastModels
	want := func(when, model string) {
		t.Helper()
		if got := m.of(path, codexlog.Open, codexModelOf); got != model {
			t.Errorf("%s: %q, want %q", when, got, model)
		}
	}
	want("no turn yet", "")
	add(turn("gpt-a"))
	want("one turn", "gpt-a")
	add(long)
	want("a long answer", "gpt-a")
	add(`{"type":"response_item","payload":{"model":"no","name":"turn_context"}}` + "\n")
	want("a line that only speaks of a turn", "gpt-a")
	add(turn("gpt-b") + long + long)
	want("another model, two long answers on", "gpt-b")
	add(turn("gpt-c")[:30])
	want("a line half written", "gpt-b")
	add(turn("gpt-c")[30:])
	want("once it is whole", "gpt-c")
	m = lastModels{}
	want("read afresh", "gpt-c")
}

// The list entry of a Codex seat at a command approval: waiting for him, by
// its own name, with no account of Claude's.
func TestFillPaneDetail_ACodexApprovalIsAPermissionPrompt(t *testing.T) {
	s484Cla(t, `{"active":"claude-account"}`)
	if claActiveProfile() == nil {
		t.Fatal("the fixture names no active account")
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "agent_send", "local-codex-0170-approval.txt"))
	if err != nil {
		t.Fatal(err)
	}
	p := codexPaneShowing(t, config.AgentTypeCodex, "idle-frame.txt")
	paintRows(t, p, strings.Split(strings.TrimRight(string(raw), "\n"), "\n"))
	p.updateActivity()
	info := PaneInfo{Name: "eng3", Alive: true}
	fillPaneDetail(&info, p)
	if info.Banner != bannerPermission || p.Activity() != StateWaitingInput || info.Engine != EngineCodex {
		t.Errorf("banner %q, state %v, engine %q; want a permission prompt, waiting", info.Banner, p.Activity(), info.Engine)
	}
	if info.Account != nil && info.Account.User != nil {
		t.Errorf("a Codex seat is given the account %q", *info.Account.User)
	}
}

// grok writes conversation n of kind, last written ago before now, and gives
// the events file its Grok holds open. begun is whether it holds a word yet.
func (h *codexHome) grok(n int, ago time.Duration, kind string, begun bool) (events, file string) {
	h.Helper()
	dir := filepath.Join(h.dir, ".grok", "sessions", "%2Fwork%2Fdemo", codexTestID(n))
	events, file = filepath.Join(dir, "events.jsonl"), filepath.Join(dir, "updates.jsonl")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.Fatal(err)
	}
	words := map[string]string{events: "{}\n"}
	if begun {
		words[file] = "{}\n"
		words[filepath.Join(dir, "summary.json")] = fmt.Sprintf(`{"info":{"id":%q},"session_kind":%q,"current_model_id":"grok-4.5"}`, codexTestID(n), kind)
	}
	for path, text := range words {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			h.Fatal(err)
		}
	}
	if err := os.Chtimes(events, h.at.Add(-ago), h.at.Add(-ago)); err != nil {
		h.Fatal(err)
	}
	return events, file
}

// Of what a Grok holds open, the conversation written last is the seat's; a
// subagent's never is. One not begun has said nothing. None at all, or one that
// cannot be read, is not known.
func TestSeatFiles_WhichGrokConversationIsTheSeats(t *testing.T) {
	h := newCodexHome(t)
	old, oldFile := h.grok(1, time.Hour, "", true)
	last, lastFile := h.grok(2, time.Minute, "fork", true)
	sub, _ := h.grok(3, 0, "subagent", true)
	fresh, _ := h.grok(4, 0, "", false)
	noSummary, _ := h.grok(5, 0, "", true)
	os.Remove(filepath.Join(filepath.Dir(noSummary), "summary.json"))
	away := filepath.Join(h.dir, "own-home", "sessions", "%2Fwork", codexTestID(6), "events.jsonl")
	for name, c := range map[string]struct {
		held []string
		want seatFile
	}{
		"one":                     {[]string{"/dev/ttys001", old}, seatFile{path: oldFile}},
		"the last written":        {[]string{last, old}, seatFile{path: lastFile}},
		"in the other order":      {[]string{old, last}, seatFile{path: lastFile}},
		"beside a subagent's":     {[]string{old, sub}, seatFile{path: oldFile}},
		"a subagent's alone":      {[]string{sub}, seatFile{}},
		"not begun":               {[]string{fresh}, seatFile{none: true}},
		"begun, and one that not": {[]string{old, fresh}, seatFile{path: oldFile}},
		"none":                    {[]string{"/dev/ttys001"}, seatFile{}},
		"no summary":              {[]string{noSummary}, seatFile{}},
		"no summary, not begun":   {[]string{noSummary, fresh}, seatFile{}},
		"a home of its own":       {[]string{away}, seatFile{}},
		"that and not begun":      {[]string{away, fresh}, seatFile{}},
	} {
		if got := heldGrok(c.held); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// Codex and Grok seats are asked about together, each for its own program: Grok
// by its name or its versioned one, below the pane's shell. A Grok seat that
// stopped keeps what was known, and no program is started to look for it.
func TestSeatFiles_BothEnginesInOneRead(t *testing.T) {
	h := newCodexHome(t)
	h.proc(10, 1, "codex")
	h.proc(20, 1, "zsh")
	h.proc(21, 20, "grok-1.0.116-macos-aarch64")
	h.proc(22, 21, "grok")
	h.proc(30, 1, "grok")
	h.proc(40, 1, "zsh")
	h.proc(41, 40, "codex")
	cx := h.conversation(1, 0, ownSession)
	a, aFile := h.grok(2, 0, "", true)
	b, bFile := h.grok(3, 0, "", true)
	inner, _ := h.grok(4, 0, "", true)
	h.held = map[int][]string{10: {cx}, 21: {a}, 22: {inner}, 30: {b}, 41: {cx}}
	seats := []seatState{{name: "c", engine: EngineCodex, pid: 10}, {name: "g1", engine: EngineGrok, pid: 20}, {name: "g2", engine: EngineGrok, pid: 30}, {name: "g3", engine: EngineGrok, pid: 40}}
	want := map[string]seatFile{"c": {path: cx}, "g1": {path: aFile}, "g2": {path: bFile}, "g3": {}}
	h.want("running", seats, "", want)
	if fmt.Sprint(h.asks) != "[[10 21 30]]" {
		t.Errorf("asked of %v, want each seat's own program in one read", h.asks)
	}
	for i := range seats {
		seats[i].pid = 0
	}
	h.at = h.at.Add(time.Hour)
	h.want("stopped", seats, "g1", want)
	logs := captureLogs(t)
	h.want("stopped, never known", []seatState{{name: "g9", engine: EngineGrok}}, "g9", map[string]seatFile{"g9": {}})
	if len(h.threads) != 0 || len(h.asks) != 1 || logs.String() != "" {
		t.Errorf("Codex was looked to for a stopped Grok seat: %v, %v, %s", h.threads, h.asks, logs)
	}
}

// The pane list names a Grok seat's conversation and the model it is on.
func TestSeatFiles_TheListNamesAGrokSeat(t *testing.T) {
	h := newCodexHome(t)
	h.proc(30, 1, "grok")
	held, file := h.grok(1, 0, "", true)
	h.held[30] = []string{held}
	p := newEmuPane("one", 80, 24)
	defer p.emu.Close()
	p.agentType, p.cfg.Command, p.pid = config.AgentTypeGeneric, []string{"grok"}, 30
	tu := newTestTUI(p, draftPane(t, "claude"))
	tu.seatFiles = seatFiles{now: h.files.now, tree: h.files.tree, open: h.files.open}
	list := draftList(t, tu, true)
	var account PaneAccount
	json.Unmarshal(list["one"]["account"], &account)
	if got := list["one"]; string(got["session_file"]) != fmt.Sprintf("%q", file) || account.Model == nil || *account.Model != "grok-4.5" {
		t.Errorf("session_file %s, account %s", got["session_file"], got["account"])
	}
	if got := list["claude"]; got["session_none"] != nil {
		t.Errorf("a Claude seat has %s", got["session_none"])
	}
}

// agy holds the lock of the conversation it is in, and none before the first
// word. A lock that names one not begun is the same; one of another home is not
// known.
func TestSeatFiles_TheLockAnAgyHoldsNamesItsConversation(t *testing.T) {
	h := newCodexHome(t)
	id := func(n int) string { return fmt.Sprintf("01a2a32f-0000-4000-8000-%012d", n) }
	put := func(path, text string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	lock := func(n int) string { return put(filepath.Join(agylog.Dir(), "presence", id(n)+".lock"), "") }
	step := func(model string) string {
		return `{"step_index":1,"type":"PLANNER_RESPONSE","model":"` + model + `","content":"hi"}` + "\n"
	}
	mine := put(agylog.Path(id(1)), step("gemini-a")+`{"step_index":2,"type":"USER_INPUT","model":"no","name":"PLANNER_RESPONSE"}`+"\n")
	put(agylog.Path(id(2)), step("gemini-b"))
	database := put(filepath.Join(agylog.Dir(), "conversations", id(2)+".db"), "")
	away := put(filepath.Join(h.dir, "own-home", "presence", id(2)+".lock"), "")
	for name, c := range map[string]struct {
		held  []string
		spoke bool
		want  seatFile
	}{
		"its lock, beside another's database": {[]string{database, lock(1)}, false, seatFile{path: mine}},
		"a new seat":                          {[]string{"/dev/ttys001"}, false, seatFile{none: true}},
		"a database and no lock":              {[]string{"/dev/ttys001", database}, false, seatFile{}},
		"no lock where one was":               {[]string{"/dev/ttys001"}, true, seatFile{}},
		"one not begun":                       {[]string{lock(3)}, false, seatFile{none: true}},
		"one not begun, after another":        {[]string{lock(3), database}, true, seatFile{none: true}},
		"two locks":                           {[]string{lock(1), lock(2)}, false, seatFile{}},
		"two locks, one not begun":            {[]string{lock(3), lock(1)}, false, seatFile{path: mine}},
		"a home of its own":                   {[]string{away}, false, seatFile{}},
		"that beside its own":                 {[]string{lock(1), away}, false, seatFile{}},
	} {
		if got := heldAgy(c.held, c.spoke); got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
	h.proc(30, 1, "agy")
	h.held[30] = []string{lock(1)}
	p := newEmuPane("one", 80, 24)
	defer p.emu.Close()
	p.agentType, p.cfg.Command, p.pid = config.AgentTypeGeneric, []string{"agy"}, 30
	tu := newTestTUI(p)
	tu.seatFiles = seatFiles{now: h.files.now, tree: h.files.tree, open: h.files.open}
	got := draftList(t, tu, true)["one"]
	var account PaneAccount
	json.Unmarshal(got["account"], &account)
	if string(got["session_file"]) != fmt.Sprintf("%q", mine) || account.Model == nil || *account.Model != "gemini-a" {
		t.Errorf("session_file %s, account %s", got["session_file"], got["account"])
	}

	// The same process without its lock is not known, at every read after it; a
	// new process of the seat has said nothing.
	seat := []seatState{{name: "eng1", engine: EngineAgy, pid: 30}}
	h.want("at its conversation", seat, "", map[string]seatFile{"eng1": {path: mine}})
	h.held[30] = []string{"/dev/ttys001"}
	for range 3 {
		h.at = h.at.Add(2 * seatFilesKeep)
		h.want("its lock gone", seat, "", map[string]seatFile{"eng1": {}})
	}
	h.proc(31, 1, "agy")
	h.held[31] = []string{"/dev/ttys002"}
	seat[0].pid = 31
	h.want("started again", seat, "", map[string]seatFile{"eng1": {none: true}})
}
