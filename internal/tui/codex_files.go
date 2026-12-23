package tui

// codex_files.go names the conversation file of each Codex seat, for the app
// and initech last (ini-k5he). A running Codex holds its conversation's file
// open, so the seat's own process says which it is, and no folder is searched:
// the folder holds every rig's conversations, and beside it lies the sign-in.
//
// One program is asked about every seat together, and its answer is kept, so
// neither the seats nor the readers add to what it costs.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nmelo/initech/internal/codexlog"
)

const (
	// codexFilesKeep is how long an answer stands when nothing changed.
	codexFilesKeep = time.Minute
	// codexFilesRetry is how long "not known" stands for a running seat.
	codexFilesRetry = 5 * time.Second
	// codexFilesSettle is how long after a seat's state changed an answer may
	// still miss the file of the turn that began.
	codexFilesSettle = 2 * time.Second
	// codexFilesBudget bounds one read of the open files.
	codexFilesBudget = 2 * time.Second
)

// codexSeatFile is what is known of a Codex seat's conversation: the path of its
// file, or none, that it holds none yet. Neither is not known.
type codexSeatFile struct {
	path string
	none bool
}

// codexSeatState is a Codex pane as a list finds it.
type codexSeatState struct {
	name    string
	pid     int // the pane's process, 0 when it does not run
	turns   int // how often its state changed
	changed time.Time
	resumed string // the conversation its process was started with, "" for a new one
	cfg     PaneConfig
}

type codexSeatKnown struct {
	codexSeatFile
	pid, turns int
	asked      time.Time
}

// stands is how long the answer is good for when nothing changed.
func (k codexSeatKnown) stands() time.Duration {
	if k.codexSeatFile == (codexSeatFile{}) {
		return codexFilesRetry
	}
	return codexFilesKeep
}

// codexFiles keeps each Codex seat's conversation. Safe from any goroutine; a
// read holds it, so a second reader waits for the same answer.
type codexFiles struct {
	mu    sync.Mutex
	known map[string]codexSeatKnown

	tree   func(since time.Time) (*procTree, error)
	open   func(ctx context.Context, pids []int) (map[int][]string, error)
	thread codexLookupFunc
	now    func() time.Time
}

// of is the conversation of each seat in seats. wanted is a seat whose
// conversation was asked for, "" for none: only for it, when it does not run
// and nothing is known of it, is Codex itself asked, which starts a program.
func (c *codexFiles) of(seats []codexSeatState, wanted string) map[string]codexSeatFile {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known == nil {
		c.known = map[string]codexSeatKnown{}
	}
	now := c.now()
	ask := false
	for _, s := range seats {
		k, have := c.known[s.name]
		ask = ask || s.pid > 0 && (!have || k.pid != s.pid || k.turns != s.turns ||
			k.asked.Before(s.changed.Add(codexFilesSettle)) || now.Sub(k.asked) >= k.stands())
	}
	if ask {
		c.read(seats, now)
	}
	out := make(map[string]codexSeatFile, len(seats))
	for _, s := range seats {
		k, have := c.known[s.name]
		if s.pid <= 0 && s.name == wanted && (!have || k.codexSeatFile == codexSeatFile{} && now.Sub(k.asked) >= codexFilesKeep) {
			k = codexSeatKnown{codexSeatFile: c.stopped(s.cfg), asked: now}
			c.known[s.name] = k
		}
		out[s.name] = k.codexSeatFile
	}
	return out
}

// read asks once for the open files of every running seat's Codex. A seat
// whose process gave no answer keeps the file known of it while the process is
// the same, and is never taken for one that has said nothing.
func (c *codexFiles) read(seats []codexSeatState, now time.Time) {
	procs := map[string]int{}
	var pids []int
	tree, err := c.tree(now.Add(-codexFilesSettle))
	if err == nil {
		for _, s := range seats {
			if pid := firstCodex(tree, s.pid); pid > 0 {
				procs[s.name] = pid
				pids = append(pids, pid)
			}
		}
	}
	held := map[int][]string{}
	if len(pids) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), codexFilesBudget)
		held, err = c.open(ctx, pids)
		cancel()
	}
	if err != nil {
		LogWarn("codex", "a seat's conversation file could not be looked for; what is known stands", "err", err)
	}
	for _, s := range seats {
		if s.pid <= 0 {
			continue
		}
		was, have := c.known[s.name]
		next := codexSeatKnown{pid: s.pid, turns: s.turns, asked: now}
		if files := held[procs[s.name]]; len(files) > 0 {
			next.codexSeatFile = heldConversation(files)
		} else if have && was.pid == s.pid {
			next.codexSeatFile = was.codexSeatFile
		}
		if next.path == "" && s.resumed != "" {
			// Its Codex has not opened the file yet.
			next.codexSeatFile = ownFile(s.resumed)
		}
		if next.path != was.path {
			LogInfo("codex", "conversation file changed", "agent", s.name, "engine", EngineCodex,
				"id", codexlog.ID(next.path), "said_nothing", next.none, "same_process", have && was.pid == s.pid)
		}
		c.known[s.name] = next
	}
}

// heldConversation is the seat's own conversation among the files its Codex
// holds open: of several, after a clear or a resume inside the seat, the one
// written last. Holding other files and no conversation is having none yet. A
// conversation that may not be opened (a CODEX_HOME of its own, a file whose
// first line cannot be read) is not known, not none.
func heldConversation(files []string) codexSeatFile {
	var best string
	var at time.Time
	unread := false
	for _, f := range files {
		if !codexlog.Named(f) {
			continue
		}
		head, err := codexlog.HeadOf(f)
		if err != nil {
			unread = true
			continue
		}
		if !head.Own {
			continue
		}
		if st, err := os.Stat(f); err == nil && (best == "" || st.ModTime().After(at)) {
			best, at = f, st.ModTime()
		}
	}
	return codexSeatFile{path: best, none: best == "" && !unread}
}

// stopped is the conversation of a seat that does not run: the one Codex would
// resume in the seat's folder.
func (c *codexFiles) stopped(cfg PaneConfig) codexSeatFile {
	id, reason := codexWakeThread(cfg, c.thread)
	if reason != "" {
		LogWarn("codex", "a stopped seat's conversation is not known", "agent", cfg.Name, "reason", reason)
		return codexSeatFile{}
	}
	if id == "" {
		return codexSeatFile{none: true}
	}
	return ownFile(id)
}

// ownFile is the file of the conversation with this id, not known when it is
// gone or not a seat's own.
func ownFile(id string) codexSeatFile {
	path := codexlog.Find(id)
	if head, err := codexlog.HeadOf(path); err != nil || !head.Own {
		return codexSeatFile{}
	}
	return codexSeatFile{path: path}
}

// firstCodex is the first codex process at or below root, the seat's own, 0
// for none. What runs below it is not looked at: the seat can itself start a
// codex from its shell.
func firstCodex(t *procTree, root int) int {
	if t == nil || root <= 0 {
		return 0
	}
	for queue := []int{root}; len(queue) > 0; queue = queue[1:] {
		pid := queue[0]
		if e, ok := t.byPID[pid]; ok && (e.comm == "codex" || e.comm == "codex.exe") {
			return pid
		}
		queue = append(queue, t.children[pid]...)
	}
	return 0
}

// openFilesOf is the files each process holds open. A process it could not
// read is absent, which is not the same as one that holds none.
func openFilesOf(ctx context.Context, pids []int) (map[int][]string, error) {
	if _, err := os.Stat("/proc/self/fd"); err == nil {
		return procOpenFiles("/proc", pids), nil
	}
	if _, err := exec.LookPath("lsof"); err != nil {
		return nil, errors.New("no lsof on this machine")
	}
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	// -n and -P: no name lookups. It exits 1 when one process is gone, with the
	// others' answer whole.
	out, err := exec.CommandContext(ctx, "lsof", "-nP", "-p", strings.Join(list, ","), "-Fn").Output()
	if ctx.Err() != nil {
		return nil, errors.New("lsof took too long")
	}
	held := parseLsof(out)
	if len(held) == 0 && err != nil {
		return nil, errors.New("lsof gave no answer")
	}
	return held, nil
}

// parseLsof reads lsof -Fn: a p line for a process, then an n line for each
// file.
func parseLsof(out []byte) map[int][]string {
	held := map[int][]string{}
	pid := 0
	lines := bufio.NewScanner(bytes.NewReader(out))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		switch ln := lines.Text(); {
		case strings.HasPrefix(ln, "p"):
			pid, _ = strconv.Atoi(ln[1:])
		case strings.HasPrefix(ln, "n") && pid > 0:
			held[pid] = append(held[pid], ln[1:])
		}
	}
	return held
}

// procOpenFiles reads the open files from Linux's process folder.
func procOpenFiles(proc string, pids []int) map[int][]string {
	held := map[int][]string{}
	for _, pid := range pids {
		dir := filepath.Join(proc, strconv.Itoa(pid), "fd")
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			if to, err := os.Readlink(filepath.Join(dir, fd.Name())); err == nil {
				held[pid] = append(held[pid], to)
			}
		}
	}
	return held
}

// codexModelBack bounds how far back the last turn's model is looked for.
const codexModelBack = 8 << 20

// codexModels keeps the model of each conversation's last turn, by file, so a
// conversation is read again only where it grew. Safe from any goroutine.
type codexModels struct {
	mu    sync.Mutex
	known map[string]codexModelAt
}

type codexModelAt struct {
	size  int64
	model string
}

// of is the model the last turn of the conversation at path ran on, "" when it
// has had none.
func (c *codexModels) of(path string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := codexlog.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	was := c.known[path]
	if was.size > st.Size() {
		was = codexModelAt{}
	}
	next := codexModelAt{size: st.Size(), model: lastTurnModel(f, was.size, st.Size())}
	if next.model == "" {
		next.model = was.model
	}
	if c.known == nil {
		c.known = map[string]codexModelAt{}
	}
	c.known[path] = next
	return next.model
}

// lastTurnModel is the model of the last turn begun in f between from and end,
// "" for none. It reads backward, a line that from cuts included.
func lastTurnModel(f io.ReaderAt, from, end int64) string {
	const step = 256 << 10
	var tail []byte
	for pos := end; pos > 0 && end-pos < codexModelBack; {
		n := min(int64(step), pos)
		chunk := make([]byte, n, n+int64(len(tail)))
		if _, err := f.ReadAt(chunk, pos-n); err != nil && err != io.EOF {
			return ""
		}
		pos -= n
		tail = append(chunk, tail...)
		for {
			i := bytes.LastIndexByte(tail, '\n')
			if i < 0 && pos > 0 {
				break
			}
			var turn struct {
				Type    string `json:"type"`
				Payload struct {
					Model string `json:"model"`
				} `json:"payload"`
			}
			if ln := tail[i+1:]; bytes.Contains(ln, []byte(`"turn_context"`)) && json.Unmarshal(ln, &turn) == nil &&
				turn.Type == "turn_context" && turn.Payload.Model != "" {
				return turn.Payload.Model
			}
			if i < 0 {
				return ""
			}
			tail = tail[:i]
		}
		if pos+int64(len(tail)) <= from {
			return "" // the rest was read before
		}
	}
	return ""
}

// codexSeatFiles is the conversation of each Codex pane in views, by name.
// wanted is the pane whose conversation was asked for, "" for none. Never on
// the main loop: it can wait for a program.
func (t *TUI) codexSeatFiles(views []PaneView, wanted string) map[string]codexSeatFile {
	var seats []codexSeatState
	for _, v := range views {
		p, ok := v.(*Pane)
		if !ok || p == nil || p.Engine() != EngineCodex {
			continue
		}
		p.mu.Lock()
		s := codexSeatState{name: p.name, turns: p.activityTransitions, changed: p.activitySince, resumed: p.codexThread, cfg: p.cfg}
		if p.alive {
			s.pid = p.pid
		}
		p.mu.Unlock()
		seats = append(seats, s)
	}
	if len(seats) == 0 {
		return nil
	}
	t.codexFilesOnce.Do(func() {
		c := &t.codexFiles
		c.thread = t.codexLookup
		if c.now == nil {
			c.now = paneClock
		}
		if c.tree == nil {
			c.tree = t.processes.sample
		}
		if c.open == nil {
			c.open = openFilesOf
		}
	})
	return t.codexFiles.of(seats, wanted)
}

// fillCodex puts a Codex seat's conversation and model into its list entry.
func (t *TUI) fillCodex(info *PaneInfo, f codexSeatFile) {
	info.SessionFile, info.SessionNone = f.path, f.none
	if f.path == "" {
		return
	}
	if model := t.codexModels.of(f.path); model != "" {
		if info.Account == nil {
			info.Account = &PaneAccount{}
		}
		info.Account.Model = &model
	}
}
