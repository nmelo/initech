package tui

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/schedule"
)

// THE RIG'S OWN SCHEDULE (ini-6ib). Window 1 runs the jobs in
// the rig's two schedule files whenever the rig is up: a message, or the output
// of a one-line command, into a pane on a date, at a time or on an interval. It is not a
// job runner: one line, a fixed 30-second bound and a fixed 2 KB cut, no
// retries, no chaining.
//
// The main goroutine only kicks the scheduler, at most once a second; reading
// the file, claiming due jobs and delivering them all run off it. A due job is
// claimed before delivery by writing its last run or consuming a one-shot,
// so a restart, even inside the same minute, cannot run it twice.

const (
	scheduleCommandBound = 30 * time.Second
	scheduleOutputCut    = 2 * 1024
	scheduleKickEvery    = time.Second
)

// scheduleHost is what the scheduler needs from window 1: delivery through the
// send path, and one line to super.
type scheduleHost interface {
	// deliver sends text to the pane named to, as from, through the send path.
	// It reports whether the message was taken, and why not.
	deliver(to, text, from string) (ok bool, why string)
	// tellSuper sends super one line from initech. It never fails silently.
	tellSuper(text string)
}

// rigScheduler runs one rig's schedule.
type rigScheduler struct {
	root    string
	host    scheduleHost
	runLine func(ctx context.Context, dir, line string) (string, int, error)
	now     func() time.Time
	started time.Time
	bound   time.Duration
	// isAgent reports whether a name is an agent of this rig; nil accepts any.
	// It may hop onto the main goroutine, so it is never called from it.
	isAgent func(string) bool
	// identify names the agent behind an IPC connection; nil uses the
	// connection's own identity (identifyConnection). Tests set it.
	identify func(net.Conn) (string, error)

	busy     atomic.Bool
	lastKick atomic.Int64

	mu            sync.Mutex
	scheduleStore // Recurring jobs.
	once          scheduleStore
	inFlight      map[string]bool
	wg            sync.WaitGroup // Deliveries in flight, for tests.
}

// Each schedule file can change independently. The scheduler's mu guards both.
type scheduleStore struct {
	path     string
	file     *schedule.File // The last good read.
	modTime  time.Time
	revision uint64 // A write can replace a file without changing its mtime.
	loadErr  string // The parse error last reported to super, so it is said once.
}

func newRigScheduler(root string, host scheduleHost, now func() time.Time) *rigScheduler {
	path := schedule.Path(root)
	s := &rigScheduler{
		scheduleStore: scheduleStore{path: path, file: &schedule.File{}},
		once:          scheduleStore{path: filepath.Join(filepath.Dir(path), schedule.OnceFileName), file: &schedule.File{}},
		root:          root,
		host:          host,
		runLine:       iexec.RunLine,
		now:           now,
		started:       now(),
		bound:         scheduleCommandBound,
		inFlight:      map[string]bool{},
	}
	// The first read is the first tick's, off the main goroutine, because an
	// owner check may need the main loop running.
	return s
}

// kick runs one tick in the background unless one is running or the last was
// under a second ago. It is the only call the main goroutine makes, and it
// never waits.
func (s *rigScheduler) kick() {
	now := s.now().UnixNano()
	if now-s.lastKick.Load() < int64(scheduleKickEvery) {
		return
	}
	if !s.busy.CompareAndSwap(false, true) {
		return
	}
	s.lastKick.Store(now)
	go func() {
		defer s.busy.Store(false)
		s.tick()
	}()
}

// claim is a due job taken for one run.
type claim struct {
	job    schedule.Job
	due    time.Time
	missed bool
	late   time.Duration // how long ago due was (a run-late run names it)
}

// tick reads the file if it changed, claims what is due and starts each run.
func (s *rigScheduler) tick() {
	s.reloadIfChanged(&s.scheduleStore)
	s.reloadIfChanged(&s.once)
	now := s.now()
	var claims []claim
	skipped := false
	s.mu.Lock()
	for i := range s.file.Jobs {
		j := &s.file.Jobs[i]
		if s.inFlight[j.ID] {
			continue
		}
		dec := j.Decide(now, s.started)
		if dec.Skip {
			// Late past schedule.LateBound (ini-fzz5): the slot is claimed
			// as if run, so it never fires later, and said once in the job's
			// last result and the log; nothing is delivered, super is not
			// told. A quiet job's skip shows too: quiet hides runs, not skips.
			d := dec.Due
			j.LastRun = &d
			j.LastResult = schedule.SkipResult(dec.Late, dec.Runs)
			LogInfo("schedule", fmt.Sprintf("schedule %s (to %s): %s", j.ID, j.To, j.LastResult))
			skipped = true
			continue
		}
		if !dec.Fire {
			continue
		}
		d := dec.Due
		j.LastRun = &d
		j.LastResult = "running"
		s.inFlight[j.ID] = true
		claims = append(claims, claim{job: *j, due: dec.Due, missed: dec.Missed, late: dec.Late})
	}
	if len(claims) > 0 || skipped {
		s.saveLocked()
	}
	dated, interrupted := s.claimDatedLocked(now)
	s.mu.Unlock()
	for _, r := range interrupted {
		s.wg.Go(func() {
			line := fmt.Sprintf("schedule %s to %s: delivery unconfirmed after restart, the job will not run again", r.ID, r.To)
			if s.warnOwner(r.Owner, line) {
				s.record(r.ID, "", "", false)
			} else if r.Owner != superPaneName {
				s.host.tellSuper(line + " (could not notify " + r.Owner + ")")
			}
		})
	}
	for _, c := range append(claims, dated...) {
		s.wg.Add(1)
		go func(c claim) {
			defer s.wg.Done()
			s.fire(c)
		}(c)
	}
}

// fire runs one claimed job and records what became of it.
func (s *rigScheduler) fire(c claim) {
	j := c.job
	text, cmdFailure, quiet := s.compose(c)
	if quiet {
		// A quiet run makes no deliver call: nothing is typed, no suspended
		// pane wakes, super hears nothing (ini-7k3n). It is recorded in its
		// last result and one info line, never with the command's output;
		// told stays, since nothing was delivered.
		LogInfo("schedule", fmt.Sprintf("schedule %s: quiet run, exit 0, no output", j.ID))
		s.record(j.ID, quietResult, "", false)
		return
	}
	ok, why := s.host.deliver(j.To, text, j.Owner)
	result := "delivered"
	var tell string
	switch {
	case !ok:
		result = "not delivered: " + why
		tell = fmt.Sprintf("schedule %s (owner %s, to %s) did not deliver: %s", j.ID, j.Owner, j.To, why)
		if j.OneShot() {
			warned := s.warnOwner(j.Owner, tell)
			if j.Owner != superPaneName {
				s.host.tellSuper(tell)
			}
			if !warned {
				return // Retain the receipt for the next start.
			}
			tell = ""
		}
	case cmdFailure != "":
		result = "delivered; " + cmdFailure
		tell = fmt.Sprintf("schedule %s (owner %s, to %s): its command %s", j.ID, j.Owner, j.To, cmdFailure)
	}
	if s.record(j.ID, result, why, ok) {
		tell = "" // This delivery failure was already said.
	}
	if tell != "" {
		s.host.tellSuper(tell)
	}
}

// quietResult is a quiet run's last result (ini-7k3n).
const quietResult = "quiet: exit 0, no output"

// record ends a run: it frees the job and writes its result. A delivery
// failure is said once until the job delivers again, or until it fails for
// another reason; told rides in the file, so a restart does not say it again.
// record reports whether this failure was already told. A quiet run passes
// why "" and delivered false and leaves told as it was.
func (s *rigScheduler) record(id, result, why string, delivered bool) (alreadyTold bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.inFlight, id)
	if strings.HasPrefix(id, "o") {
		s.finishDatedLocked(id)
		return false
	}
	for i := range s.file.Jobs {
		f := &s.file.Jobs[i]
		if f.ID != id {
			continue
		}
		f.LastResult = result
		switch {
		case delivered:
			f.Told = ""
		case why == "":
		case f.Told == why:
			alreadyTold = true
		default:
			f.Told = why
		}
		s.saveLocked()
		break
	}
	return alreadyTold
}

// compose builds the text a run delivers, and says how a command failed. quiet
// is a quiet job's run that ran, exited 0 and printed nothing but whitespace
// (after the cut): it delivers nothing (ini-7k3n).
func (s *rigScheduler) compose(c claim) (text, cmdFailure string, quiet bool) {
	j := c.job
	var b strings.Builder
	fmt.Fprintf(&b, "[from %s, schedule %s] ", j.Owner, j.ID)
	switch {
	case c.missed && c.late > schedule.LateBound:
		// A run-late job's late run says how late (ini-fzz5).
		fmt.Fprintf(&b, "(due %s while initech was down, %s late) ", c.due.Format("2006-01-02 15:04"), schedule.LateWords(c.late))
	case c.missed:
		fmt.Fprintf(&b, "(due %s while initech was down) ", c.due.Format("2006-01-02 15:04"))
	case c.late > schedule.LateBound:
		fmt.Fprintf(&b, "(due %s, %s late) ", c.due.Format("2006-01-02 15:04"), schedule.LateWords(c.late))
	}
	if j.Command == "" {
		b.WriteString(j.Message)
		return b.String(), "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.bound)
	defer cancel()
	out, code, err := s.runLine(ctx, s.root, j.Command)
	out = cutAtRune(out, scheduleOutputCut)
	fmt.Fprintf(&b, "$ %s\n", j.Command)
	switch {
	case ctx.Err() != nil:
		cmdFailure = fmt.Sprintf("was stopped after %s", s.bound)
		fmt.Fprintf(&b, "stopped after %s\n", s.bound)
	case err != nil:
		cmdFailure = "did not run: " + err.Error()
		fmt.Fprintf(&b, "did not run: %v\n", err)
	default:
		if code != 0 {
			cmdFailure = fmt.Sprintf("exited %d", code)
		}
		fmt.Fprintf(&b, "exit %d\n", code)
		quiet = j.Quiet && code == 0 && strings.TrimSpace(out) == ""
	}
	b.WriteString(strings.TrimRight(out, "\n"))
	return strings.TrimRight(b.String(), "\n"), cmdFailure, quiet
}

// reloadIfChanged reads the file when it changed on disk. A file that does not
// parse keeps the last good schedule running and tells super once.
func (s *rigScheduler) reloadIfChanged(store *scheduleStore) {
	fi, err := os.Stat(store.path)
	if err != nil {
		return // No file: the schedule is what we hold (empty at first).
	}
	s.mu.Lock()
	revision, previous := store.revision, store.modTime
	s.mu.Unlock()
	if fi.ModTime().Equal(previous) {
		return
	}
	f, err := schedule.Load(store.path)
	if err == nil {
		err = s.checkOwners(store, f)
	}
	s.mu.Lock()
	// A concurrent claim or command may have superseded this read while
	// the owner check was visiting the main loop. Never revive that job.
	if store.revision != revision {
		s.mu.Unlock()
		return
	}
	store.revision++
	store.modTime = fi.ModTime()
	if err != nil {
		changed := err.Error() != store.loadErr
		store.loadErr = err.Error()
		s.mu.Unlock()
		if changed {
			name := filepath.Base(store.path)
			LogWarn("schedule", name+" refused; the last good schedule keeps running", "err", err)
			s.host.tellSuper(name + " does not parse, so the last good schedule keeps running: " + err.Error())
		}
		return
	}
	store.loadErr = ""
	// A job running now keeps the last run it claimed.
	for i := range f.Jobs {
		for _, old := range store.file.Jobs {
			if old.ID == f.Jobs[i].ID && s.inFlight[old.ID] {
				f.Jobs[i].LastRun, f.Jobs[i].LastResult = old.LastRun, old.LastResult
			}
		}
	}
	store.file = f
	s.mu.Unlock()
}

// checkOwners refuses a file holding a job whose owner is not an agent of this
// rig, naming the line, so a hand edit has to say who it is from. A job already
// held with that owner stays: a job of an agent since removed runs until super
// removes it.
func (s *rigScheduler) checkOwners(store *scheduleStore, f *schedule.File) error {
	if s.isAgent == nil {
		return nil
	}
	s.mu.Lock()
	known := map[string]string{}
	for _, j := range store.file.Jobs {
		known[j.ID] = j.Owner
	}
	s.mu.Unlock()
	for _, j := range f.Jobs {
		if known[j.ID] == j.Owner {
			continue
		}
		if !s.isAgent(j.Owner) {
			return fmt.Errorf("%s: line %d: job %q: owner %q is not an agent of this rig", store.path, j.Line, j.ID, j.Owner)
		}
	}
	return nil
}

// saveLocked writes the schedule. The caller holds mu.
func (s *rigScheduler) saveLocked() {
	if err := s.scheduleStore.save(s.file); err != nil {
		LogWarn("schedule", "could not write schedule.yaml", "err", err)
	}
}

// save publishes a change in memory only after the atomic write succeeds.
func (store *scheduleStore) save(f *schedule.File) error {
	if err := schedule.Save(store.path, f); err != nil {
		return err
	}
	store.saved(f)
	return nil
}

func (store *scheduleStore) saved(f *schedule.File) {
	store.revision++
	store.file = f
	if fi, err := os.Stat(store.path); err == nil {
		store.modTime = fi.ModTime()
	}
}

// change applies fn to the current schedule and saves it, for the commands.
func (s *rigScheduler) change(once bool, fn func(*schedule.File) error) error {
	store := &s.scheduleStore
	if once {
		store = &s.once
	}
	s.reloadIfChanged(store)
	s.mu.Lock()
	defer s.mu.Unlock()
	if store.loadErr != "" {
		return fmt.Errorf("%s does not parse, so it is not changed: %s", filepath.Base(store.path), store.loadErr)
	}
	next := *store.file
	if err := fn(&next); err != nil {
		return err
	}
	return store.save(&next)
}

// snapshot is the schedule as listed, owner first, with each job's next run.
func (s *rigScheduler) snapshot() []CronListing {
	s.reloadIfChanged(&s.scheduleStore)
	s.reloadIfChanged(&s.once)
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]CronListing, 0, len(s.file.Jobs)+len(s.once.file.Jobs))
	for _, f := range []*schedule.File{s.file, s.once.file} {
		for _, j := range f.Jobs {
			out = append(out, CronListing{Job: j, Next: j.Next(now, s.started)})
		}
	}
	return out
}

// ── window 1 as the host ────────────────────────────────────────────

// deliver sends text to the local pane named to, as from, through the send
// path, so a dialog or do-not-disturb holds it like any other message. A
// suspended pane queues it and wakes.
func (t *TUI) deliver(to, text, from string) (bool, string) {
	var p *Pane
	if !t.runOnMain(func() { p = t.findPane(to) }) {
		return false, "initech is shutting down"
	}
	if p == nil {
		return false, fmt.Sprintf("there is no pane named %q in window 1", to)
	}
	if !p.IsAlive() && !p.IsSuspended() {
		return false, fmt.Sprintf("%s is not running", to)
	}
	v := p.SendTextVerdictFrom(text, true, sendOrigin{From: from})
	if v.Outcome == DeliveryNotDelivered {
		return false, v.Reason
	}
	return true, ""
}

// tellSuper sends super one line from initech, through the shared helper
// (initech_line.go): the send path, with its holds, on its own goroutine.
func (t *TUI) tellSuper(text string) {
	t.sendInitechLine(text)
}

// cutAtRune cuts text to at most n bytes on a rune boundary, saying so.
func cutAtRune(text string, n int) string {
	if len(text) <= n {
		return text
	}
	end := n
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "\n[output cut at 2 KB]"
}
