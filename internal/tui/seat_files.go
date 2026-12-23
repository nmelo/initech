package tui

// seat_files.go names the conversation file of each Codex, Grok and Antigravity
// (agy) seat, for the app and initech last (ini-k5he). A running Codex holds
// its conversation's file open, Grok one beside it and agy a lock with its id,
// so the seat's own process says which it is, and no folder is searched: the
// folder holds every rig's conversations, and beside it lies the sign-in.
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

	"github.com/nmelo/initech/internal/agylog"
	"github.com/nmelo/initech/internal/codexlog"
	"github.com/nmelo/initech/internal/groklog"
)

const (
	// seatFilesKeep is how long an answer stands when nothing changed.
	seatFilesKeep = time.Minute
	// seatFilesRetry is how long "not known" stands for a running seat.
	seatFilesRetry = 5 * time.Second
	// seatFilesSettle is how long after a seat's state changed an answer may
	// still miss the file of the turn that began.
	seatFilesSettle = 2 * time.Second
	// seatFilesBudget bounds one read of the open files.
	seatFilesBudget = 2 * time.Second
)

// seatFile is what is known of a seat's conversation: the path of its
// file, or none, that it holds none yet. Neither is not known.
type seatFile struct {
	path string
	none bool
}

// seatState is a Codex, Grok or agy pane as a list finds it.
type seatState struct {
	name    string
	engine  string
	pid     int       // the pane's process, 0 when it does not run
	changed time.Time // when its state last changed: a turn began or ended
	resumed string    // the conversation its process was started with, "" for a new one
	cfg     PaneConfig
}

type seatKnown struct {
	seatFile
	pid   int
	asked time.Time
	spoke bool // this process had a conversation at some read
}

// stands is how long the answer is good for when nothing changed.
func (k seatKnown) stands() time.Duration {
	if k.seatFile == (seatFile{}) {
		return seatFilesRetry
	}
	return seatFilesKeep
}

// seatFiles keeps each seat's conversation. Safe from any goroutine; a
// read holds it, so a second reader waits for the same answer.
type seatFiles struct {
	mu    sync.Mutex
	known map[string]seatKnown

	tree   func(since time.Time) (*procTree, error)
	open   func(ctx context.Context, pids []int) (map[int][]string, error)
	thread codexLookupFunc
	now    func() time.Time
}

// of is the conversation of each seat in seats. wanted is a seat whose
// conversation was asked for, "" for none: only for it, when it does not run
// and nothing is known of it, is Codex itself asked, which starts a program.
// Grok and agy are not asked: a stopped seat has what was known while it ran.
func (c *seatFiles) of(seats []seatState, wanted string) map[string]seatFile {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known == nil {
		c.known = map[string]seatKnown{}
	}
	now := c.now()
	ask := false
	for _, s := range seats {
		k, have := c.known[s.name]
		ask = ask || s.pid > 0 && (!have || k.pid != s.pid ||
			k.asked.Before(s.changed.Add(seatFilesSettle)) || now.Sub(k.asked) >= k.stands())
	}
	if ask {
		c.read(seats, now)
	}
	out := make(map[string]seatFile, len(seats))
	for _, s := range seats {
		k, have := c.known[s.name]
		if s.pid <= 0 && s.engine == EngineCodex && s.name == wanted && (!have || k.seatFile == seatFile{} && now.Sub(k.asked) >= seatFilesKeep) {
			k = seatKnown{seatFile: c.stopped(s.cfg), asked: now}
			c.known[s.name] = k
		}
		out[s.name] = k.seatFile
	}
	return out
}

// read asks once for the open files of every running seat's engine. A seat
// whose process gave no answer keeps the file known of it while the process is
// the same, and is never taken for one that has said nothing.
func (c *seatFiles) read(seats []seatState, now time.Time) {
	procs := map[string]int{}
	var pids []int
	tree, err := c.tree(now.Add(-seatFilesSettle))
	if err == nil {
		for _, s := range seats {
			if pid := firstOf(tree, s.pid, s.engine); pid > 0 {
				procs[s.name] = pid
				pids = append(pids, pid)
			}
		}
	}
	held := map[int][]string{}
	if len(pids) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), seatFilesBudget)
		held, err = c.open(ctx, pids)
		cancel()
	}
	if err != nil {
		LogWarn("conversation", "a seat's conversation file could not be looked for; what is known stands", "err", err)
	}
	for _, s := range seats {
		if s.pid <= 0 {
			continue
		}
		was, have := c.known[s.name]
		next := seatKnown{pid: s.pid, asked: now, spoke: have && was.pid == s.pid && was.spoke}
		if files := held[procs[s.name]]; len(files) > 0 {
			switch s.engine {
			case EngineGrok:
				next.seatFile = heldGrok(files)
			case EngineAgy:
				next.seatFile = heldAgy(files, next.spoke)
			default:
				next.seatFile = heldConversation(files)
			}
		} else if have && was.pid == s.pid {
			next.seatFile = was.seatFile
		}
		if next.path == "" && s.resumed != "" {
			// Its Codex has not opened the file yet.
			next.seatFile = ownFile(s.resumed)
		}
		if next.path != was.path {
			LogInfo("conversation", "conversation file changed", "agent", s.name, "engine", s.engine,
				"id", codexlog.ID(next.path)+groklog.ID(next.path)+agylog.ID(next.path), "said_nothing", next.none, "same_process", have && was.pid == s.pid)
		}
		next.spoke = next.spoke || next.path != ""
		c.known[s.name] = next
	}
}

// heldConversation is the seat's own conversation among the files its Codex
// holds open: of several, after a clear or a resume inside the seat, the one
// written last. Holding other files and no conversation is having none yet. A
// conversation that may not be opened (a CODEX_HOME of its own, a file whose
// first line cannot be read) is not known, not none.
func heldConversation(files []string) seatFile {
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
	return seatFile{path: best, none: best == "" && !unread}
}

// heldGrok is the seat's own conversation among those whose events file its
// Grok holds open: of several, after /new, /resume or /fork inside the seat, the
// one written last. Grok holds one from its start, so holding none is not known.
// Holding one that is not begun, and no other, is having said nothing yet; beside
// another it can be a subagent's.
func heldGrok(files []string) seatFile {
	var best string
	var at time.Time
	fresh, unread := false, false
	for _, f := range files {
		file, written, known, ok := groklog.Held(f)
		switch {
		case !ok:
			continue
		case !known:
			unread = true
			continue
		case !written:
			fresh = true
			continue
		}
		head, err := groklog.HeadOf(file)
		if err != nil {
			unread = true
			continue
		}
		if !head.Own {
			continue
		}
		if st, err := os.Stat(f); err == nil && (best == "" || st.ModTime().After(at)) {
			best, at = file, st.ModTime()
		}
	}
	return seatFile{path: best, none: best == "" && fresh && !unread}
}

// heldAgy is the conversation whose lock the seat's agy holds: that of the one
// it is in, even before its first word. A new seat holds no lock and no
// database: it has said nothing yet. Any other way to hold no lock is not known,
// so that an agy which names it otherwise does not read as one that is silent:
// a database held all the same, or, with spoke, a conversation the same process
// had before. Two locks that both have a conversation are not known either.
func heldAgy(files []string, spoke bool) seatFile {
	var found seatFile
	locks, database := 0, false
	for _, f := range files {
		id, ok := agylog.Held(f)
		if !ok {
			database = database || agylog.Database(f)
			continue
		}
		locks++
		path := agylog.Path(id)
		switch {
		case id == "" || found.path != "" && agylog.ID(path) != "":
			return seatFile{}
		case agylog.ID(path) != "":
			found.path = path
		}
	}
	found.none = found.path == "" && (locks > 0 || !database && !spoke)
	return found
}

// stopped is the conversation of a seat that does not run: the one Codex would
// resume in the seat's folder.
func (c *seatFiles) stopped(cfg PaneConfig) seatFile {
	id, reason := codexWakeThread(cfg, c.thread)
	if reason != "" {
		LogWarn("codex", "a stopped seat's conversation is not known", "agent", cfg.Name, "reason", reason)
		return seatFile{}
	}
	if id == "" {
		return seatFile{none: true}
	}
	return ownFile(id)
}

// ownFile is the file of the conversation with this id, not known when it is
// gone or not a seat's own.
func ownFile(id string) seatFile {
	path := codexlog.Find(id)
	if head, err := codexlog.HeadOf(path); err != nil || !head.Own {
		return seatFile{}
	}
	return seatFile{path: path}
}

// runs reports whether a process called comm is engine's. Grok's program file
// carries its version, as grok-1.0.116-macos-aarch64.
func runs(engine, comm string) bool {
	comm = strings.TrimSuffix(comm, ".exe")
	return comm == engine || engine == EngineGrok && strings.HasPrefix(comm, "grok-")
}

// firstOf is the first process of engine at or below root, the seat's own, 0
// for none. What runs below it is not looked at: the seat can itself start
// another from its shell.
func firstOf(t *procTree, root int, engine string) int {
	if t == nil || root <= 0 {
		return 0
	}
	for queue := []int{root}; len(queue) > 0; queue = queue[1:] {
		pid := queue[0]
		if e, ok := t.byPID[pid]; ok && runs(engine, e.comm) {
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

// lastModelBack bounds how far back a conversation's last model is looked for.
const lastModelBack = 8 << 20

// lastModels keeps the model of each conversation's last turn, by file, so a
// conversation is read again only where it grew. Safe from any goroutine.
type lastModels struct {
	mu    sync.Mutex
	known map[string]lastModelAt
}

type lastModelAt struct {
	size  int64
	model string
}

// of is the model the last turn of the conversation at path ran on, "" when it
// has had none. open opens it by its engine's rule, and modelOf is the model a
// line of it names, "" for most.
func (c *lastModels) of(path string, open func(string) (*os.File, error), modelOf func([]byte) string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := open(path)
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
		was = lastModelAt{}
	}
	next := lastModelAt{size: st.Size(), model: lastModelIn(f, was.size, st.Size(), modelOf)}
	if next.model == "" {
		next.model = was.model
	}
	if c.known == nil {
		c.known = map[string]lastModelAt{}
	}
	c.known[path] = next
	return next.model
}

// codexModelOf is the model of the turn a line of Codex's begins.
func codexModelOf(ln []byte) string {
	var turn struct {
		Type    string `json:"type"`
		Payload struct {
			Model string `json:"model"`
		} `json:"payload"`
	}
	if !bytes.Contains(ln, []byte(`"turn_context"`)) || json.Unmarshal(ln, &turn) != nil || turn.Type != "turn_context" {
		return ""
	}
	return turn.Payload.Model
}

// agyModelOf is the model that wrote the reply on a line of agy's.
func agyModelOf(ln []byte) string {
	var step struct {
		Type  string `json:"type"`
		Model string `json:"model"`
	}
	if !bytes.Contains(ln, []byte(`"PLANNER_RESPONSE"`)) || json.Unmarshal(ln, &step) != nil || step.Type != "PLANNER_RESPONSE" {
		return ""
	}
	return step.Model
}

// lastModelIn is the last model a line of f between from and end names, "" for
// none. It reads backward, a line that from cuts included.
func lastModelIn(f io.ReaderAt, from, end int64, modelOf func([]byte) string) string {
	const step = 256 << 10
	var tail []byte
	for pos := end; pos > 0 && end-pos < lastModelBack; {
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
			if model := modelOf(tail[i+1:]); model != "" {
				return model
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

// conversationsOf is the conversation of each Codex, Grok and agy pane in views,
// by name.
// wanted is the pane whose conversation was asked for, "" for none. Never on
// the main loop: it can wait for a program.
func (t *TUI) conversationsOf(views []PaneView, wanted string) map[string]seatFile {
	var seats []seatState
	for _, v := range views {
		p, ok := v.(*Pane)
		if !ok || p == nil {
			continue
		}
		engine := p.Engine()
		if engine != EngineCodex && engine != EngineGrok && engine != EngineAgy {
			continue
		}
		p.mu.Lock()
		s := seatState{name: p.name, engine: engine, changed: p.activitySince, resumed: p.codexThread, cfg: p.cfg}
		if p.alive {
			s.pid = p.pid
		}
		p.mu.Unlock()
		seats = append(seats, s)
	}
	if len(seats) == 0 {
		return nil
	}
	t.seatFilesOnce.Do(func() {
		c := &t.seatFiles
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
	return t.seatFiles.of(seats, wanted)
}

// fillSeat puts a Codex, Grok or agy seat's conversation and model into its
// list entry.
func (t *TUI) fillSeat(info *PaneInfo, f seatFile) {
	info.SessionFile, info.SessionNone = f.path, f.none
	if f.path == "" {
		return
	}
	model := ""
	switch info.Engine {
	case EngineGrok:
		head, _ := groklog.HeadOf(f.path)
		model = head.Model
	case EngineAgy:
		model = t.lastModels.of(f.path, agylog.Open, agyModelOf)
	default:
		model = t.lastModels.of(f.path, codexlog.Open, codexModelOf)
	}
	if model != "" {
		if info.Account == nil {
			info.Account = &PaneAccount{}
		}
		info.Account.Model = &model
	}
}
