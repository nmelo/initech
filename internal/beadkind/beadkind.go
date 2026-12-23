// Package beadkind says what kind of change last moved each bead: filed,
// claimed, a comment, qa, waiting, blocked or nelson (commit comes from the
// commits that name a bead, never from here). It reads the beads events
// journal when the rig has turned it on, and checks it on every poll; when
// the journal misses a move or misbehaves, it says so once in the log and
// once to super and reads bd history instead for the rest of the session.
// The box that shows the kinds reads Kind and never knows which path ran.
//
// Every bd call is read-only (--readonly) and bounded; the package never
// writes to bd and never turns the journal on.
package beadkind

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kind is the kind of a bead's last change.
type Kind string

// The kinds, in the words the panel shows.
const (
	Filed   Kind = "filed"
	Claimed Kind = "claimed"
	Comment Kind = "comment"
	Commit  Kind = "commit" // set by the commit read, never by this package
	QA      Kind = "qa"
	Waiting Kind = "waiting"
	Blocked Kind = "blocked"
	Nelson  Kind = "nelson"
)

// Mode is which path reads the kinds.
type Mode int

const (
	// ModeUnknown is before the first poll.
	ModeUnknown Mode = iota
	// ModeJournal reads the beads events journal.
	ModeJournal
	// ModePlanB reads bd history for the beads that moved in the window.
	ModePlanB
)

const (
	// CallBudget bounds every bd call.
	CallBudget = 5 * time.Second
	// Window is how far back a move counts.
	Window = 30 * time.Minute
	// PlanBCap is how many beads plan B reads in one poll.
	PlanBCap = 20
	// PageSize and PagesPerPoll bound the journal read of one poll.
	PageSize     = 500
	PagesPerPoll = 4
)

// validID is the shape of a bead id this package will name to super or pass
// to bd: an id is store data, and both a line in super's pane and an argument
// to bd must not carry anything else.
var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Runner runs one command and returns its standard output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Bead is one bead as the last bd list poll saw it.
type Bead struct {
	ID        string
	Status    string
	Assignee  string
	UpdatedAt time.Time
	// CommentCount is bd's comment count. A comment moves nothing else, so a
	// change here is what says the journal has a comment's row to read. Plan B
	// does not read comments (they are not audit events).
	CommentCount int
}

// Options are what a Reader needs from its host.
type Options struct {
	Run       Runner
	Log       func(line string) // one line in the log
	TellSuper func(line string) // one line to super
}

type state struct{ status, assignee string }

// Reader keeps the kinds. Safe from any goroutine; Poll calls are expected
// one at a time.
type Reader struct {
	opt Options

	mu       sync.Mutex
	mode     Mode
	kinds    map[string]Kind
	kindAt   map[string]time.Time // when each kind's change was made
	seq      int64
	caughtUp bool
	more     bool                      // the last page read was full: rows may be left
	started  time.Time                 // the first poll's now
	firstRow time.Time                 // the oldest journal row read
	prev     map[string]state          // last state seen per bead
	rowSeen  map[string]map[int64]bool // per bead: the updated_at (unix) of each journal row
	lastPoll map[string]time.Time      // per bead: updated_at at the last poll
	listed   map[string]Bead           // the last poll's list; nil before the first
	readAt   map[string]time.Time      // plan B: updated_at when last read
}

// NewReader makes a Reader.
func NewReader(opt Options) *Reader {
	return &Reader{opt: opt, kinds: map[string]Kind{}, kindAt: map[string]time.Time{}, prev: map[string]state{},
		rowSeen: map[string]map[int64]bool{}, lastPoll: map[string]time.Time{}, readAt: map[string]time.Time{}}
}

// Kind is the kind of id's last change, if one is known.
func (r *Reader) Kind(id string) (Kind, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.kinds[id]
	return k, ok
}

// KindAt is the kind of id's last change and when that change was made. ok
// with a blank Kind means the newest change maps to no kind.
func (r *Reader) KindAt(id string) (Kind, time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.kinds[id]
	return k, r.kindAt[id], ok
}

// setKind records a kind with its time. Caller holds r.mu.
func (r *Reader) setKind(id string, k Kind, at time.Time) {
	r.kinds[id] = k
	r.kindAt[id] = at
}

// Mode is the path in use.
func (r *Reader) Mode() Mode {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mode
}

func (r *Reader) bd(ctx context.Context, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, CallBudget)
	defer cancel()
	return r.opt.Run(cctx, "bd", append([]string{"--readonly"}, args...)...)
}

// Poll reads what changed since the last poll. beads is the poll's bd list,
// taken before Poll is called, so every write it shows is already in the
// journal; now is the poll's time.
func (r *Reader) Poll(ctx context.Context, beads []Bead, now time.Time) {
	r.mu.Lock()
	if r.started.IsZero() {
		r.started = now
	}
	mode := r.mode
	r.mu.Unlock()

	if mode == ModeUnknown {
		out, err := r.bd(ctx, "config", "get", "events-journal")
		switch {
		case err != nil:
			r.switchToPlanB(trouble{"setting could not be read: " + firstLine(err.Error()), "setting could not be read"})
		case strings.TrimSpace(string(out)) == "true":
			r.setMode(ModeJournal)
		default:
			r.setMode(ModePlanB) // off: plan B, nothing to say
		}
	}
	if r.Mode() == ModeJournal && r.journalHasMore(beads) {
		if why := r.readJournal(ctx, beads, now); why.log != "" {
			r.switchToPlanB(why)
		}
	}
	if r.Mode() == ModePlanB {
		r.readHistory(ctx, beads, now)
	}
	r.mu.Lock()
	r.listed = make(map[string]Bead, len(beads))
	for _, b := range beads {
		r.listed[b.ID] = b
		r.lastPoll[b.ID] = b.UpdatedAt
		if _, ok := r.prev[b.ID]; !ok {
			r.prev[b.ID] = state{b.Status, b.Assignee}
		}
	}
	r.mu.Unlock()
}

// journalHasMore reports whether the journal may hold a row that matters and
// is not read: the first poll, a last page that was full (a catch-up or a
// burst not read to its end), or a list that differs from the last poll's. The
// status and assignee are compared as well as updated_at, whose whole seconds
// can hide a second write. An unchanged rig then starts no bd here (ini-s4uv).
func (r *Reader) journalHasMore(beads []Bead) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listed == nil || r.more || len(beads) != len(r.listed) {
		return true
	}
	for _, b := range beads {
		was := r.listed[b.ID] // the zero Bead, unlike any, for one not listed before
		if !was.UpdatedAt.Equal(b.UpdatedAt) || was.Status != b.Status || was.Assignee != b.Assignee || was.CommentCount != b.CommentCount {
			return true
		}
	}
	return false
}

func (r *Reader) setMode(m Mode) {
	r.mu.Lock()
	r.mode = m
	r.mu.Unlock()
}

// trouble is why the journal cannot be trusted: the full detail for the
// log, and fixed words for super, which never carry bd's output.
type trouble struct{ log, super string }

// switchToPlanB moves the session to plan B, saying why once in the log and
// once to super.
func (r *Reader) switchToPlanB(why trouble) {
	r.mu.Lock()
	if r.mode == ModePlanB {
		r.mu.Unlock()
		return
	}
	r.mode = ModePlanB
	r.mu.Unlock()
	if r.opt.Log != nil {
		r.opt.Log("change kinds: reading bd history for the rest of the session, the beads journal " + why.log)
	}
	if r.opt.TellSuper != nil {
		r.opt.TellSuper("rig panel: change kinds now come from bd history for this session; the beads journal " + why.super)
	}
}

// journalRow is the part of a journal record the kinds need.
type journalRow struct {
	Seq     int64  `json:"seq"`
	Op      string `json:"op"`
	IssueID string `json:"issue_id"`
	TS      string `json:"ts"`
	Issue   *struct {
		Status    string `json:"status"`
		Assignee  string `json:"assignee"`
		UpdatedAt string `json:"updated_at"`
	} `json:"issue"`
}

// readJournal reads up to PagesPerPoll pages after the last seq, applies
// them, and once caught up checks every move in the window has its row. It
// returns why the journal cannot be trusted, or a zero trouble.
func (r *Reader) readJournal(ctx context.Context, beads []Bead, now time.Time) trouble {
	for page := 0; page < PagesPerPoll; page++ {
		r.mu.Lock()
		since := r.seq
		r.mu.Unlock()
		out, err := r.bd(ctx, "events", "tail", "--since", strconv.FormatInt(since, 10), "--limit", strconv.Itoa(PageSize), "--json")
		if err != nil {
			return trouble{"could not be read: " + firstLine(err.Error()), "could not be read"}
		}
		n := 0
		for _, line := range strings.Split(string(out), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var row journalRow
			if err := json.Unmarshal([]byte(line), &row); err != nil {
				return trouble{"gave a row it could not read: " + firstLine(err.Error()), "gave a row it could not read"}
			}
			if row.Seq <= since || row.IssueID == "" {
				why := fmt.Sprintf("gave row %d out of order after %d", row.Seq, since)
				return trouble{why, why}
			}
			r.apply(row)
			since = row.Seq
			n++
		}
		r.mu.Lock()
		r.seq = since
		r.more = n == PageSize
		if !r.more {
			r.caughtUp = true
		}
		caught := r.caughtUp
		r.mu.Unlock()
		if caught {
			break
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.caughtUp {
		return trouble{} // still catching up: nothing to judge yet
	}
	floor := now.Add(-Window)
	// Moves before the journal's first row, or before this reader started
	// when the journal is empty, cannot have rows; they are not judged.
	since := r.started
	if !r.firstRow.IsZero() && r.firstRow.Before(since) {
		since = r.firstRow
	}
	if since.After(floor) {
		floor = since
	}
	for _, b := range beads {
		if b.UpdatedAt.Before(floor) {
			continue
		}
		if last, ok := r.lastPoll[b.ID]; ok && last.Equal(b.UpdatedAt) {
			continue
		}
		if !r.rowSeen[b.ID][b.UpdatedAt.Unix()] {
			name := "a bead"
			if validID.MatchString(b.ID) {
				name = b.ID
			}
			why := "has no row for " + name + "'s change at " + b.UpdatedAt.UTC().Format(time.RFC3339) + " (a row that came by bd dolt pull, or another machine's write)"
			return trouble{why, why}
		}
	}
	return trouble{}
}

// apply records one journal row. Caller does not hold r.mu.
func (r *Reader) apply(row journalRow) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t, err := time.Parse(time.RFC3339, row.TS); err == nil && (r.firstRow.IsZero() || t.Before(r.firstRow)) {
		r.firstRow = t
	}
	if row.Issue == nil {
		return // a delete: the bead leaves the panel
	}
	now := state{row.Issue.Status, row.Issue.Assignee}
	ts, _ := time.Parse(time.RFC3339, row.TS)
	if up, err := time.Parse(time.RFC3339, row.Issue.UpdatedAt); err == nil {
		if r.rowSeen[row.IssueID] == nil {
			r.rowSeen[row.IssueID] = map[int64]bool{}
		}
		r.rowSeen[row.IssueID][up.Unix()] = true
	}
	switch row.Op {
	case "create":
		r.setKind(row.IssueID, Filed, ts)
	case "comment":
		r.setKind(row.IssueID, Comment, ts)
	case "update":
		if prev, ok := r.prev[row.IssueID]; ok && prev != now {
			// The newest change decides, blank when it maps to no kind.
			k, _ := kindOfUpdate(prev, now)
			r.setKind(row.IssueID, k, ts)
		}
	}
	r.prev[row.IssueID] = now
}

// kindOfUpdate maps a change of status and assignee to its kind, by ruling:
// an assignee set with in_progress is claimed; a status to ready_for_qa,
// in_qa or qa_passed is qa; to waiting, blocked or waiting_on_nelson is
// waiting, blocked or nelson. Anything else is not a kind.
func kindOfUpdate(prev, now state) (Kind, bool) {
	if now.status == "in_progress" && now.assignee != "" && (prev.status != "in_progress" || prev.assignee != now.assignee) {
		return Claimed, true
	}
	if now.status == prev.status {
		return "", false
	}
	switch now.status {
	case "ready_for_qa", "in_qa", "qa_passed":
		return QA, true
	case "waiting":
		return Waiting, true
	case "blocked":
		return Blocked, true
	case "waiting_on_nelson":
		return Nelson, true
	}
	return "", false
}

// readHistory reads, newest move first, at most PlanBCap beads whose move
// is in the window and that moved since they were last read. A bead not
// read keeps its last kind.
func (r *Reader) readHistory(ctx context.Context, beads []Bead, now time.Time) {
	floor := now.Add(-Window)
	r.mu.Lock()
	var due []Bead
	for _, b := range beads {
		if b.UpdatedAt.Before(floor) {
			continue
		}
		if last, ok := r.readAt[b.ID]; ok && last.Equal(b.UpdatedAt) {
			continue
		}
		due = append(due, b)
	}
	r.mu.Unlock()
	sort.SliceStable(due, func(i, j int) bool { return due[i].UpdatedAt.After(due[j].UpdatedAt) })
	if len(due) > PlanBCap {
		due = due[:PlanBCap]
	}
	for _, b := range due {
		if !validID.MatchString(b.ID) {
			continue // never handed to bd as an argument
		}
		// --events is the bead's own audit trail. Plain bd history walks
		// the database's newest commits, so on a busy rig its newest
		// entries are other beads' writes and say nothing about this one.
		out, err := r.bd(ctx, "history", b.ID, "--events", "--json", "--limit", strconv.Itoa(EventsLimit))
		if err != nil {
			continue // keeps its last kind; tried again next poll
		}
		var evs []auditEvent
		if json.Unmarshal(out, &evs) != nil {
			continue
		}
		k, at, ok := kindOfEvents(evs, state{b.Status, b.Assignee})
		r.mu.Lock()
		if ok {
			r.setKind(b.ID, k, at)
		}
		r.readAt[b.ID] = b.UpdatedAt
		r.mu.Unlock()
	}
}

// EventsLimit is how many of a bead's audit events plan B reads.
const EventsLimit = 20

// auditEvent is one event from bd history <id> --events --json: old_value
// is the issue before the change, new_value the fields that changed (or
// words, for some types).
type auditEvent struct {
	EventType string `json:"event_type"`
	OldValue  string `json:"old_value"`
	NewValue  string `json:"new_value"`
	CreatedAt string `json:"created_at"`
}

// kindOfEvents is the kind of the newest change, newest first as bd lists
// events, with its time: created is filed; an event that moves the status or
// assignee maps as kindOfUpdate does, and one that maps to no kind is a blank
// kind (ok true, Kind ""), never an older one. Events that move neither are
// passed over. A comment is not an audit event; the comment kind comes from
// elsewhere.
func kindOfEvents(evs []auditEvent, cur state) (Kind, time.Time, bool) {
	type change struct {
		prev, now state
		at        time.Time
		filed     bool
	}
	var newest []change // the newest change, and any others in the same second
	for _, e := range evs {
		at, _ := time.Parse(time.RFC3339Nano, e.CreatedAt)
		if len(newest) > 0 && !at.Truncate(time.Second).Equal(newest[0].at.Truncate(time.Second)) {
			break
		}
		if e.EventType == "created" {
			newest = append(newest, change{at: at, filed: true})
			continue
		}
		// Any event that carries a state before and the fields it set
		// (status_changed, updated, reopened) is a change when it moves the
		// status or the assignee; the others (closed's words, dependencies,
		// labels, an edit of other fields) are passed over.
		var old, changed map[string]any
		if json.Unmarshal([]byte(e.OldValue), &old) != nil || json.Unmarshal([]byte(e.NewValue), &changed) != nil {
			continue
		}
		prev := state{str(old["status"]), str(old["assignee"])}
		now := prev
		if v, ok := changed["status"]; ok {
			now.status = str(v)
		}
		if v, ok := changed["assignee"]; ok {
			now.assignee = str(v)
		}
		if now == prev {
			continue
		}
		newest = append(newest, change{prev: prev, now: now, at: at})
	}
	if len(newest) == 0 {
		return "", time.Time{}, false
	}
	// bd lists events of the same second in no reliable order: of those,
	// the change that leads to the bead's state now is the newest.
	pick := newest[0]
	for _, c := range newest {
		if !c.filed && c.now == cur {
			pick = c
			break
		}
	}
	if pick.filed {
		return Filed, pick.at, true
	}
	// The newest change decides, even when it maps to no kind: then the kind
	// is blank, never an older one.
	k, _ := kindOfUpdate(pick.prev, pick.now)
	return k, pick.at, true
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
