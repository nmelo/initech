// Package schedule is a rig's own crontab: the jobs in its two schedule files,
// when each is due, and how to save them. Window 1 handles delivery.
//
// A job runs on one date, at a recurring time of day or on an interval, with
// either a message or a one-line command, for one pane. A claim records the
// last run of a recurring job or removes a dated job before delivery.
package schedule

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// FileName is the schedule's file inside a rig's .initech folder.
const FileName = "schedule.yaml"

// OnceFileName keeps dated sends out of older schedulers' reads and rewrites.
const OnceFileName = "schedule-once.yaml"

// MinInterval is the shortest interval a job may have.
const MinInterval = time.Minute

// LateBound is how late a job may run: a run due longer ago than this, after
// initech was stopped or the Mac slept, is skipped unless the job is RunLate,
// so a rig started after hours down sends no burst of stale messages.
const LateBound = 15 * time.Minute

// Job is one scheduled delivery.
type Job struct {
	ID      string `yaml:"id"`
	Owner   string `yaml:"owner"`
	SetFrom string `yaml:"set_from,omitempty" json:",omitempty"` // "terminal" or "another rig" for a named owner.
	To      string `yaml:"to"`
	At      string `yaml:"at,omitempty"`
	Every   string `yaml:"every,omitempty"`
	Message string `yaml:"message,omitempty"`
	Command string `yaml:"command,omitempty"`
	// Quiet is a command job whose run delivers nothing when the command
	// exits 0 with no output but whitespace (ini-7k3n).
	Quiet bool `yaml:"quiet,omitempty"`
	// RunLate is a job that still runs once when it is late by more than
	// LateBound, however many runs it missed; without it such a job is
	// skipped (ini-fzz5). A job stored before the field existed is false.
	RunLate bool      `yaml:"run_late,omitempty"`
	Created time.Time `yaml:"created"`
	// Due pins the instant chosen at add, with the original local offset.
	// At remains the user's text for listings.
	Due        *time.Time `yaml:"due,omitempty" json:"-"`
	LastRun    *time.Time `yaml:"last_run,omitempty"`
	LastResult string     `yaml:"last_result,omitempty"`
	// Told is the delivery failure super was last told of, so a repeat of it
	// is said once; a delivery clears it.
	Told string `yaml:"told,omitempty"`
	// UnconfirmedTold is independent of failures. Only a confirmed run
	// arms another warning, even across a restart or a change of reason.
	UnconfirmedTold bool `yaml:"unconfirmed_told,omitempty" json:"-"`
	// Line is where the job starts in the file it was read from; never written.
	Line int `yaml:"-"`
}

// Receipt identifies a dated job's pending notice. It holds no command or
// message, so a restart can report the outcome but cannot replay the job.
type Receipt struct {
	ID    string `yaml:"id"`
	Owner string `yaml:"owner"`
	To    string `yaml:"to"`
	// A skip is known at claim time. An interrupted send has neither a
	// skip nor a send time. A refused warning keeps the send details.
	SkippedLate time.Duration `yaml:"skipped_late,omitempty"`
	SentAt      time.Time     `yaml:"sent_at,omitempty"`
	Reason      string        `yaml:"reason,omitempty"`
}

// File holds either the recurring or the dated schedule.
type File struct {
	NextID      int       `yaml:"next_id"`
	Jobs        []Job     `yaml:"jobs"`
	Unconfirmed []Receipt `yaml:"unconfirmed,omitempty"`
}

// Path is the schedule file of the rig rooted at root.
func Path(root string) string { return filepath.Join(root, ".initech", FileName) }

// clock is either a single local minute or a time of day and its weekdays.
type clock struct {
	once      time.Time
	hour, min int
	days      [7]bool // indexed by time.Weekday
}

var dayNames = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

// OneShot reports whether At uses the dated form. Validate checks the date.
func (j Job) OneShot() bool { return len(j.At) > 4 && j.At[4] == '-' }

// parseAt reads a local date and time or HH:MM with an optional day pattern.
func (j Job) parseAt(loc *time.Location) (clock, error) {
	var c clock
	s := j.At
	if j.OneShot() {
		const layout = "2006-01-02 15:04"
		if j.Due != nil {
			if j.Due.Format(layout) != s || j.Due.Second() != 0 || j.Due.Nanosecond() != 0 {
				return c, fmt.Errorf("at %q does not match the saved due time", s)
			}
			return clock{once: *j.Due}, nil
		}
		due, err := time.ParseInLocation(layout, s, loc)
		// Round-trip to reject normalized times such as a missing DST hour.
		if err != nil || due.Format(layout) != s {
			return c, fmt.Errorf("at %q: want a local date and time YYYY-MM-DD HH:MM", s)
		}
		// ParseInLocation can choose either side of a backward transition.
		// If the previous offset gives the same minute, take the earlier one.
		if start, _ := due.ZoneBounds(); !start.IsZero() {
			_, before := start.Add(-time.Second).Zone()
			_, offset := due.Zone()
			first := due.Add(time.Duration(offset-before) * time.Second)
			if first.Before(due) && first.Format(layout) == s {
				due = first
			}
		}
		return clock{once: due}, nil
	}
	fields := strings.Fields(s)
	if len(fields) == 0 || len(fields) > 2 {
		return c, fmt.Errorf("at %q: want HH:MM, optionally followed by daily, weekdays, weekends or days like mon,thu", s)
	}
	hm := strings.Split(fields[0], ":")
	if len(hm) != 2 || len(hm[0]) != 2 || len(hm[1]) != 2 {
		return c, fmt.Errorf("at %q: the time is HH:MM", s)
	}
	h, err1 := strconv.Atoi(hm[0])
	m, err2 := strconv.Atoi(hm[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return c, fmt.Errorf("at %q: the time is HH:MM, 00:00 to 23:59", s)
	}
	c.hour, c.min = h, m
	pattern := "daily"
	if len(fields) == 2 {
		pattern = strings.ToLower(fields[1])
	}
	switch pattern {
	case "daily":
		for i := range c.days {
			c.days[i] = true
		}
	case "weekdays":
		for d := time.Monday; d <= time.Friday; d++ {
			c.days[d] = true
		}
	case "weekends":
		c.days[time.Saturday], c.days[time.Sunday] = true, true
	default:
		for _, name := range strings.Split(pattern, ",") {
			d, ok := dayNames[name]
			if !ok {
				return c, fmt.Errorf("at %q: unknown day %q (mon, tue, wed, thu, fri, sat, sun)", s, name)
			}
			c.days[d] = true
		}
	}
	return c, nil
}

// prevDue is the latest due time at or before now, or zero if none.
func (c clock) prevDue(now time.Time) time.Time {
	if !c.once.IsZero() {
		if c.once.After(now) {
			return time.Time{}
		}
		return c.once
	}
	for back := 0; back <= 7; back++ {
		d := now.AddDate(0, 0, -back)
		t := time.Date(d.Year(), d.Month(), d.Day(), c.hour, c.min, 0, 0, now.Location())
		if !t.After(now) && c.days[t.Weekday()] {
			return t
		}
	}
	return time.Time{}
}

// nextDue is the first due time after now.
func (c clock) nextDue(now time.Time) time.Time {
	if !c.once.IsZero() {
		if c.once.After(now) {
			return c.once
		}
		return time.Time{}
	}
	for ahead := 0; ahead <= 8; ahead++ {
		d := now.AddDate(0, 0, ahead)
		t := time.Date(d.Year(), d.Month(), d.Day(), c.hour, c.min, 0, 0, now.Location())
		if t.After(now) && c.days[t.Weekday()] {
			return t
		}
	}
	return time.Time{}
}

// Validate reports what is wrong with a job, or nil.
func (j Job) Validate() error {
	return j.validate(false)
}

func (j *Job) validate(adding bool) error {
	switch {
	case strings.TrimSpace(j.To) == "":
		return errors.New("a job needs a pane to deliver to")
	case strings.TrimSpace(j.Owner) == "":
		return errors.New("a job needs an owner")
	case (j.At == "") == (j.Every == ""):
		return errors.New("a job has exactly one of at and every")
	case (j.Message == "") == (j.Command == ""):
		return errors.New("a job has exactly one of message and command")
	case strings.ContainsAny(j.Command, "\r\n"):
		return errors.New("a command is one line")
	case j.Quiet && j.Command == "":
		return errors.New("--quiet goes with --command, not --message: only a command's run can be quiet")
	}
	if j.At != "" {
		c, err := j.parseAt(j.Created.Location())
		if err != nil {
			return err
		}
		// Only add checks the current minute. Reload must allow late jobs.
		if adding && j.OneShot() {
			if !c.once.After(j.Created) {
				return fmt.Errorf("at %q: choose a future local date and time", j.At)
			}
			j.Due = &c.once
		}
	}
	if j.Every != "" {
		d, err := time.ParseDuration(j.Every)
		if err != nil {
			return fmt.Errorf("every %q: %v", j.Every, err)
		}
		if d < MinInterval {
			return fmt.Errorf("every %q: the shortest interval is one minute", j.Every)
		}
	}
	return nil
}

// base is the time a job's schedule counts from.
func (j Job) base() time.Time {
	if j.LastRun != nil && j.LastRun.After(j.Created) {
		return *j.LastRun
	}
	return j.Created
}

// Decision is what a check of a job decides at one moment.
type Decision struct {
	// Due is the slot the run or skip claims (it becomes the last run), so
	// the same slot never fires again.
	Due time.Time
	// Missed is a due time before this initech started.
	Missed bool
	// Fire is a run now; Skip is a skip now, recorded and never delivered.
	Fire, Skip bool
	// Late is how long ago Due was; Runs is how many slots this claims.
	Late time.Duration
	Runs int
}

// Decide decides what j does at now. started is when this initech started.
//
// A time job takes its newest due time at or before now, and an interval job
// its newest slot (counting from the later of its last run and the start), so
// neither ever catches up one run per check. A slot late by more than
// LateBound is skipped, once for all the runs it covers, unless the job is
// RunLate, which then runs once. Lateness is judged at every check, so a slot
// slept through with initech running is late the same way as one missed while
// it was stopped. A due time at or before the last run never fires.
func (j Job) Decide(now, started time.Time) Decision {
	var d Decision
	if j.At != "" {
		c, err := j.parseAt(now.Location())
		if err != nil {
			return Decision{}
		}
		due := c.prevDue(now)
		base := j.base()
		if due.IsZero() || !due.After(base) {
			return Decision{}
		}
		d = Decision{Due: due, Missed: due.Before(started), Late: now.Sub(due), Runs: c.slotsSince(base, due)}
	} else {
		every, err := time.ParseDuration(j.Every)
		if err != nil || every < MinInterval {
			return Decision{}
		}
		from := j.base()
		if started.After(from) {
			from = started
		}
		first := from.Add(every)
		if now.Before(first) {
			return Decision{}
		}
		n := int(now.Sub(first)/every) + 1
		newest := from.Add(time.Duration(n) * every)
		d = Decision{Due: newest, Late: now.Sub(first), Runs: n}
	}
	if d.Late > LateBound && !j.RunLate {
		d.Skip = true
	} else {
		d.Fire = true
	}
	return d
}

// slotsSince counts the clock's due times after base up to and including due.
func (c clock) slotsSince(base, due time.Time) int {
	n := 0
	for t := due; t.After(base) && n < maxCountedSlots; n++ {
		t = c.prevDue(t.Add(-time.Second))
		if t.IsZero() {
			n++
			break
		}
	}
	return n
}

// maxCountedSlots bounds the count of runs a skip names.
const maxCountedSlots = 1000

// SkipResult is a skip's last result, as cron list shows it after the slot's
// day and time: how late it was, the bound, and how many runs it covers.
func SkipResult(late time.Duration, runs int) string {
	what := "runs"
	if runs == 1 {
		what = "run"
	}
	return fmt.Sprintf("skipped: %s late, allowed %s (%d %s skipped)", LateWords(late), LateWords(LateBound), runs, what)
}

// LateWords says a lateness in hours and minutes: 9h, 2h30m, 17m.
func LateWords(d time.Duration) string {
	d = d.Round(time.Minute)
	h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
	switch {
	case h > 0 && m > 0:
		return fmt.Sprintf("%dh%dm", h, m)
	case h > 0:
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dm", m)
}

// Check decides whether j runs at now (see Decide); a skip is not a run.
func (j Job) Check(now, started time.Time) (due time.Time, missed, fire bool) {
	d := j.Decide(now, started)
	if !d.Fire {
		return time.Time{}, false, false
	}
	return d.Due, d.Missed, true
}

// Next is the job's next run after now, for listings.
func (j Job) Next(now, started time.Time) time.Time {
	if j.At != "" {
		c, err := j.parseAt(now.Location())
		if err != nil {
			return time.Time{}
		}
		if due, _, fire := j.Check(now, started); fire {
			return due
		}
		return c.nextDue(now)
	}
	every, err := time.ParseDuration(j.Every)
	if err != nil {
		return time.Time{}
	}
	from := j.base()
	if started.After(from) {
		from = started
	}
	return from.Add(every)
}

// Add appends job with a fresh id and returns that id.
func (f *File) Add(job Job) (string, error) {
	job.Due = nil // Only the scheduler chooses the instant.
	if err := job.validate(true); err != nil {
		return "", err
	}
	prefix := "s"
	if job.OneShot() {
		prefix = "o"
	}
	f.NextID++
	job.ID = prefix + strconv.Itoa(f.NextID)
	f.Jobs = append(f.Jobs, job)
	return job.ID, nil
}

// Remove deletes the job with id when by owns it or by is super, and returns
// what was removed. Anyone else is refused with the owner named.
func (f *File) Remove(id, by string) (Job, error) {
	for i, j := range f.Jobs {
		if j.ID != id {
			continue
		}
		if by != j.Owner && by != "super" {
			return Job{}, fmt.Errorf("job %s belongs to %s: only %s or super removes it", id, j.Owner, j.Owner)
		}
		f.Jobs = append(f.Jobs[:i:i], f.Jobs[i+1:]...)
		return j, nil
	}
	return Job{}, fmt.Errorf("no job %s", id)
}

// Load reads the schedule at path. A missing file is an empty schedule. A file
// that does not parse, or holds a job that is not valid, is an error naming the
// line, so the caller keeps its last good schedule.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &File{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parse(path, data)
}

// A stale counter must never allocate an id still held by a job or receipt.
func (f *File) datedID(id string) bool {
	suffix, ok := strings.CutPrefix(id, "o")
	n, err := strconv.Atoi(suffix)
	return ok && err == nil && n > 0 && n <= f.NextID
}

func parse(path string, data []byte) (*File, error) {
	f := &File{}
	if len(bytes.TrimSpace(data)) == 0 {
		return f, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if err := doc.Decode(f); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	// Name the line of the first job that is not valid.
	var jobsNode *yaml.Node
	if len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode {
		m := doc.Content[0]
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == "jobs" {
				jobsNode = m.Content[i+1]
			}
		}
	}
	once := filepath.Base(path) == OnceFileName
	seen := map[string]bool{}
	for _, r := range f.Unconfirmed {
		if !once || !f.datedID(r.ID) || seen[r.ID] || strings.TrimSpace(r.Owner) == "" || strings.TrimSpace(r.To) == "" {
			return nil, fmt.Errorf("%s: invalid unconfirmed delivery %q", path, r.ID)
		}
		seen[r.ID] = true
	}
	for i, j := range f.Jobs {
		line := 0
		if jobsNode != nil && i < len(jobsNode.Content) {
			line = jobsNode.Content[i].Line
		}
		f.Jobs[i].Line = line
		if err := j.Validate(); err != nil {
			return nil, fmt.Errorf("%s: line %d: job %q: %v", path, line, j.ID, err)
		}
		if j.ID == "" || seen[j.ID] {
			return nil, fmt.Errorf("%s: line %d: a job needs an id of its own", path, line)
		}
		if once && (!j.OneShot() || !f.datedID(j.ID) || j.Due == nil) {
			return nil, fmt.Errorf("%s: line %d: job %q needs a dated time, due instant and allocated o id", path, line, j.ID)
		}
		if !once && (j.OneShot() || j.Due != nil || strings.HasPrefix(j.ID, "o")) {
			return nil, fmt.Errorf("%s: line %d: dated job %q belongs in %s", path, line, j.ID, OnceFileName)
		}
		seen[j.ID] = true
	}
	return f, nil
}

// Save writes the schedule to path atomically, readable by the owner only.
func Save(path string, f *File) error {
	return save(path, f, nil)
}

// SaveClaim makes a slot claim or dated removal durable before the caller starts delivery.
// A directory sync error after rename also prevents dispatch.
func SaveClaim(path string, f *File) error {
	return save(path, f, (*os.File).Sync)
}

func save(path string, f *File, syncFile func(*os.File) error) error {
	data, err := yaml.Marshal(f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // No-op after the rename.
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if syncFile != nil {
		if err := syncFile(tmp); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil || syncFile == nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return syncFile(dir)
}
