package tui

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// model_watch.go compares the model and effort a Claude seat runs with what
// initech.yaml gave it, and tells super once per change. The evidence is the
// seat's own conversation file, never the screen, so a hidden or narrow pane
// reads the same as any other. It only reports: nothing here sets a model or
// an effort, or types into the seat.
//
// Two records say what a seat runs. Claude Code writes a typed switch record
// when it moves a seat itself, naming both models, and every reply names the
// model and effort that wrote it. What the file gives is the --model and
// --effort this process was started with. Anything that cannot be read
// cleanly is "not known", which is never a difference.

// The states a compared value can have.
const (
	ModelSame     = "same"
	ModelDiffers  = "differs"
	ModelNotKnown = "not known"
)

// ModelValue is one compared value. Given is what initech.yaml gave the seat
// at its start, an alias included; Running what its records show. nil is not
// known. Reason says why a State is not known.
type ModelValue struct {
	Given   *string `json:"given"`
	Running *string `json:"running"`
	State   string  `json:"state"`
	Reason  string  `json:"reason,omitempty"`
}

// ModelCheck is a seat's model and effort in the list reply and in
// initech status --json. Reports counts the changes initech reported since
// this process of the seat started.
type ModelCheck struct {
	Model   ModelValue `json:"model"`
	Effort  ModelValue `json:"effort"`
	Reports int        `json:"reports"`
}

// Why a value is not known.
const (
	modelNotReported    = "not reported by this initech"
	modelNotClaude      = "not a Claude seat"
	modelNotRunning     = "not running"
	modelNoRecord       = "no record yet"
	modelNoSessionFile  = "no usable session file for its process"
	modelOtherSession   = "its conversation file is not its own session's"
	modelNoSeatReply    = "no reply from its own terminal session"
	modelAliasGiven     = "initech.yaml names an alias"
	modelNoneGiven      = "initech.yaml names no model"
	modelNoEffortGiven  = "initech.yaml names no effort"
	modelNoEffortRecord = "its last reply names no effort"
	modelEffortOneTurn  = "seen in one turn only"
)

// ModelCheckUnknown is the check for a seat nothing was read from, and why.
// An empty reason stands for an initech that sent no check.
func ModelCheckUnknown(reason string) ModelCheck {
	if reason == "" {
		reason = modelNotReported
	}
	v := ModelValue{State: ModelNotKnown, Reason: reason}
	return ModelCheck{Model: v, Effort: v}
}

// Differs reports whether the seat runs anything else than it was given.
func (c ModelCheck) Differs() bool {
	return c.Model.State == ModelDiffers || c.Effort.State == ModelDiffers
}

// Text is the check as status prints it for a Claude seat.
func (c ModelCheck) Text() string {
	run := strings.TrimSpace(strOr(c.Model.Running, "") + " " + strOr(c.Effort.Running, ""))
	given := strings.TrimSpace(strOr(c.Model.Given, "") + " " + strOr(c.Effort.Given, ""))
	switch {
	case run == "":
		return "model not known: " + c.Model.Reason
	case c.Differs() && given == "":
		return "runs " + run + ", switched since its start"
	case c.Differs():
		return "runs " + run + ", initech.yaml gives " + given
	case c.Model.State == ModelNotKnown && given != "":
		return run + " (initech.yaml: " + given + ")"
	}
	return run
}

func strOr(s *string, other string) string {
	if s == nil {
		return other
	}
	return *s
}

// subtypeModelSwitch is Claude Code's record of a switch it made itself.
const subtypeModelSwitch = "model_refusal_fallback"

// plainToken bounds a model or effort value that may reach super's pane.
var plainToken = regexp.MustCompile(`^[A-Za-z0-9._:/@\[\]-]{1,80}$`)

// modelID is one exact Claude model without its date, provider or window:
// family then version, or version then family as the older ones have it. Any
// other ending is a form initech does not know.
var modelID = regexp.MustCompile(`^claude-(?:[a-z]+-[0-9]{1,2}(?:-[0-9]{1,2})?|[0-9]{1,2}(?:-[0-9]{1,2})?-(?:opus|sonnet|haiku))$`)

var modelDate = regexp.MustCompile(`[-@][0-9]{8}(?:-v[0-9]+(?::[0-9]+)?)?$`)

// exactModel is raw as the model it names, so the same model written with a
// provider prefix, a date or a window compares equal. "" for an alias, an
// unknown form or a value that is not a plain token: nothing to compare.
func exactModel(raw string) string {
	if !plainToken.MatchString(raw) {
		return ""
	}
	id := strings.ToLower(raw)
	id = strings.TrimSuffix(id, "[1m]")
	id = modelDate.ReplaceAllString(id, "")
	if i := strings.LastIndexAny(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	if _, after, ok := strings.Cut(id, "anthropic."); ok {
		id = after
	}
	if !modelID.MatchString(id) {
		return ""
	}
	return id
}

// exactEffort is raw as an effort level; "" for auto or an unknown word.
func exactEffort(raw string) string {
	switch e := strings.ToLower(raw); e {
	case "low", "medium", "high", "xhigh", "max":
		return e
	}
	return ""
}

// givenFlags reads --model and --effort from a seat's arguments, in either
// form; the last one wins, as Claude Code reads them.
func givenFlags(argv []string) (model, effort string) {
	for i := 0; i < len(argv); i++ {
		flag, value, inline := strings.Cut(argv[i], "=")
		if flag != "--model" && flag != "--effort" {
			continue
		}
		if !inline {
			if i+1 >= len(argv) {
				break
			}
			i++
			value = argv[i]
		}
		if !plainToken.MatchString(value) {
			value = ""
		}
		if flag == "--model" {
			model = value
		} else {
			effort = value
		}
	}
	return model, effort
}

// switchNoticeRe is the first sentence of Claude Code's own notice.
var switchNoticeRe = regexp.MustCompile(`^[A-Z][A-Za-z]{1,20} [0-9]{1,2}(?:\.[0-9]{1,2})?'s safeguards flagged this message\.(?:\s|$)`)

// switchNoticeText is the one sentence of the notice that is quoted, or ""
// for words initech does not recognise. The details after it are never used.
func switchNoticeText(content string) string {
	return strings.TrimSpace(switchNoticeRe.FindString(content))
}

// modelFields is what the journal keeps of a record for this watch.
type modelFields struct {
	notSeat  bool   // not written by the seat's own terminal session
	message  string // the reply's id; one reply spans several records
	effort   string
	oneTurn  bool // the reply's own effort differs from the session's
	from, to string
	notice   string
}

// rawModelFields are decoded one by one: a field that changes its type is
// not there, and never costs the job and turn readers the whole record.
type rawModelFields struct {
	Entrypoint json.RawMessage `json:"entrypoint"`
	Effort     json.RawMessage `json:"effort"`
	PerTurn    json.RawMessage `json:"perTurnEffort"`
	Original   json.RawMessage `json:"originalModel"`
	Fallback   json.RawMessage `json:"fallbackModel"`
}

// seatEntrypoint is how Claude Code marks what its terminal interface wrote,
// as every seat runs it. A claude -p in the seat's shell can continue the
// seat's own session and write into the same file, under another mark.
const seatEntrypoint = "cli"

// fields is what this watch reads of a record, nil for one that says nothing
// about a model.
func (r rawModelFields) fields(typ, subtype string, messageID, content json.RawMessage) *modelFields {
	str := func(raw json.RawMessage) string {
		var s string
		if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
			return ""
		}
		return s
	}
	isReply, isSwitch := typ == "assistant", typ == "system" && subtype == subtypeModelSwitch
	switch {
	case !isReply && !isSwitch:
		return nil
	case str(r.Entrypoint) != seatEntrypoint:
		return &modelFields{notSeat: true}
	case isReply:
		m := &modelFields{message: str(messageID), effort: str(r.Effort)}
		one := str(r.PerTurn)
		m.oneTurn = one != "" && one != m.effort
		return m
	default:
		return &modelFields{from: str(r.Original), to: str(r.Fallback), notice: switchNoticeText(str(content))}
	}
}

// modelWatch is one process's reading, under Pane.mu. A restart makes a new
// pane, so it starts with nothing known and nothing told.
type modelWatch struct {
	model, effort string // what the seat runs, as its records write it; "" not known
	// before is the model a seat ran before Claude Code first switched it,
	// for one whose file names no exact model.
	before string
	// told is what super was last told the seat runs, "" while that is what
	// the file gives.
	toldModel, toldEffort string

	// A differing effort counts once it outlives the turn it began in.
	newEffort    string
	newEffortMsg string // the reply that ended that turn

	last    time.Time // newest record counted: a re-read reports nothing twice
	claude  int       // the seat's own claude process, once found
	unowned string    // why the last records could not be counted, "" when they were
	reports int
	due     []modelReport
}

// modelReport is one change owed to super.
type modelReport struct {
	givenModel, givenEffort string // as the file writes them
	model, effort           string
	before                  string
	bySwitch, back          bool
	notice                  string
}

// maxModelPending bounds the records kept until their session is known.
const maxModelPending = 64

// observeModel folds newly read records into the seat's reading. A record
// whose session is not the seat's own waits in the tail and is looked at
// again on the next poll: after /clear the conversation file can be there
// before Claude Code names it, and a claude the seat started stays unowned.
func (p *Pane) observeModel(t *journalTail, entries []JournalEntry) {
	fresh := t.modelPending
	for _, e := range entries {
		// Records from before this process are an earlier run's, brought
		// back by --continue. A subagent's records are not the seat's.
		if e.model == nil || e.Sidechain || e.SessionID == "" || e.Timestamp.IsZero() || e.Timestamp.Before(p.startedAt) {
			continue
		}
		fresh = append(fresh, e)
	}
	if len(fresh) == 0 {
		return
	}
	own, why := p.ownSession()
	var pending []JournalEntry
	p.mu.Lock()
	defer p.mu.Unlock()
	w := &p.modelWatch
	for _, e := range fresh {
		switch {
		case e.model.notSeat:
			// Never a reading, and never the end of one. With no other
			// reply it is why the seat is not known.
			if w.model == "" && own != "" && e.SessionID == own {
				w.unowned = modelNoSeatReply
			}
		case e.Timestamp.Before(w.last):
		case own == "" || e.SessionID != own:
			pending = append(pending, e)
		default:
			w.last, w.unowned = e.Timestamp, ""
			w.observe(e, p.cfg.Command)
		}
	}
	if n := len(pending) - maxModelPending; n > 0 {
		pending = pending[n:]
	}
	t.modelPending = pending
	if own == "" {
		w.unowned = why
	} else if w.model == "" && len(pending) > 0 {
		w.unowned = modelOtherSession
	}
}

// observe takes one record of the seat's own session.
func (w *modelWatch) observe(e JournalEntry, argv []string) {
	bySwitch := e.model.to != ""
	if bySwitch {
		if exactModel(e.model.from) == "" || exactModel(e.model.to) == "" {
			return
		}
		if w.before == "" {
			w.before = e.model.from
		}
		w.model = e.model.to
		w.effort = "" // the record names none; the next reply does
	} else {
		if exactModel(e.Model) == "" {
			return // a reply Claude Code made itself, or a form we cannot name
		}
		w.model = e.Model
		w.observeEffort(e, argv)
	}

	givenModel, givenEffort := givenFlags(argv)
	model, modelNew := changed(w.modelBase(argv), w.model, w.toldModel, exactModel)
	effort, effortNew := changed(givenEffort, w.settledEffort(argv), w.toldEffort, exactEffort)
	if !modelNew && !effortNew {
		return
	}
	w.toldModel, w.toldEffort = model, effort
	w.reports++
	w.due = append(w.due, modelReport{
		givenModel: givenModel, givenEffort: givenEffort, model: w.model, effort: w.effort,
		before: w.before, bySwitch: bySwitch, notice: e.model.notice,
		back: model == "" && effort == "",
	})
}

// modelBase is the one place that decides whether evidence may be reported.
// A file that names an exact model is the measure for every record. A file
// that names an alias or nothing gives none, so an ordinary reply says
// nothing; a switch Claude Code recorded names both models itself, and the
// one it left is the measure from then on.
func (w *modelWatch) modelBase(argv []string) string {
	given, _ := givenFlags(argv)
	if exactModel(given) != "" {
		return given
	}
	return w.before
}

// changed compares running with base and with what super was last told. It
// returns what super is told now ("" for as given) and whether that is news.
// An unknown side is never news and leaves what was told as it is.
func changed(base, running, told string, exact func(string) string) (string, bool) {
	b, r := exact(base), exact(running)
	if b == "" || r == "" {
		return told, false
	}
	now := r
	if r == b {
		now = ""
	}
	return now, now != told
}

// observeEffort reads a reply's effort. The records do not say whether an
// effort holds for one turn or for the session, so a new one is settled only
// by a reply from a later turn.
func (w *modelWatch) observeEffort(e JournalEntry, argv []string) {
	w.effort = ""
	if e.model.oneTurn || exactEffort(e.model.effort) == "" {
		return
	}
	w.effort = e.model.effort
	if w.newEffort != w.effort {
		w.newEffort, w.newEffortMsg = w.effort, ""
	}
	if w.newEffortMsg == "" && e.StopReason != "" && e.StopReason != "tool_use" {
		w.newEffortMsg = e.model.message
	}
	if w.newEffortMsg != "" && w.newEffortMsg != e.model.message {
		w.newEffortMsg = effortSettled
	}
}

// effortSettled marks an effort that outlived its first turn. No reply has
// this id.
const effortSettled = "\x00settled"

// settledEffort is the effort to compare: at once when it is what the file
// gives, else only once it is settled.
func (w *modelWatch) settledEffort(argv []string) string {
	_, given := givenFlags(argv)
	if w.newEffortMsg == effortSettled || exactEffort(w.effort) == exactEffort(given) {
		return w.effort
	}
	return ""
}

// modelCheck is the seat's reading for the list reply.
func (p *Pane) modelCheck() ModelCheck {
	if !p.usesClaudeTurns() {
		return ModelCheckUnknown(modelNotClaude)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	w, argv := &p.modelWatch, p.cfg.Command
	model, effort := givenFlags(argv)
	noModel, noEffort := "", ""
	switch {
	case !p.alive || p.suspended:
		noModel, noEffort = modelNotRunning, modelNotRunning
	case w.model == "":
		noModel = w.unowned
		if noModel == "" {
			noModel = modelNoRecord
		}
		noEffort = noModel
	case w.effort == "":
		noEffort = modelNoEffortRecord
	}
	c := ModelCheck{Reports: w.reports}
	c.Model = compareValue(model, w.modelBase(argv), w.model, w.model, noModel, exactModel)
	c.Effort = compareValue(effort, effort, w.effort, w.settledEffort(argv), noEffort, exactEffort)
	if c.Model.State == ModelNotKnown && c.Model.Reason == "" {
		c.Model.Reason = modelAliasGiven
		if model == "" {
			c.Model.Reason = modelNoneGiven
		}
	}
	if c.Effort.State == ModelNotKnown && c.Effort.Reason == "" {
		c.Effort.Reason = modelEffortOneTurn
		if exactEffort(effort) == "" {
			c.Effort.Reason = modelNoEffortGiven
		}
	}
	return c
}

// compareValue is one value of the check. unread says why running cannot be
// used, "" when it can; settled is the part of running that may be compared.
func compareValue(given, base, running, settled, unread string, exact func(string) string) ModelValue {
	v := ModelValue{State: ModelNotKnown, Reason: unread}
	if given != "" {
		v.Given = &given
	}
	if unread != "" {
		return v
	}
	v.Running = &running
	if exact(base) == "" || exact(settled) == "" {
		return v
	}
	v.State = ModelSame
	if exact(base) != exact(settled) {
		v.State = ModelDiffers
	}
	return v
}

// text is the line super reads, built from checked values.
func (r modelReport) text(seat string) string {
	join := func(model, effort string) string { return strings.TrimSpace(model + " " + effort) }
	given := join(r.givenModel, r.givenEffort)
	exact := exactModel(r.givenModel) != ""
	var b strings.Builder
	switch {
	case r.back && (exact || r.before == ""):
		fmt.Fprintf(&b, "%s is back on %s, what initech.yaml gives it.", seat, given)
		return b.String()
	case r.back:
		fmt.Fprintf(&b, "%s is back on %s, what it ran before Claude Code switched it.", seat, join(r.model, r.effort))
		return b.String()
	case r.bySwitch:
		fmt.Fprintf(&b, "%s was switched by Claude Code and runs %s", seat, join(r.model, r.effort))
	default:
		fmt.Fprintf(&b, "%s runs %s", seat, join(r.model, r.effort))
	}
	switch {
	case exact || (given != "" && r.before == ""):
		fmt.Fprintf(&b, "; initech.yaml gives it %s.", given)
	case given != "":
		fmt.Fprintf(&b, "; it ran %s before, and initech.yaml gives it %s.", r.before, given)
	default:
		fmt.Fprintf(&b, "; it ran %s before, and initech.yaml names no model for it.", r.before)
	}
	if r.notice != "" {
		fmt.Fprintf(&b, " Claude Code's notice: %q", r.notice)
	}
	b.WriteString(" initech changed nothing.")
	return b.String()
}

// takeModelReports returns the changes the seat owes a report, once.
func (p *Pane) takeModelReports() []modelReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	due := p.modelWatch.due
	p.modelWatch.due = nil
	return due
}

// log is the one entry each report leaves, with how the line to super went,
// so the count outlives the window.
func (r modelReport) log(seat, outcome string) {
	LogWarn("model", "a seat's model or effort changed", "pane", seat,
		"given_model", r.givenModel, "given_effort", r.givenEffort,
		"running_model", r.model, "running_effort", r.effort,
		"by_tool", r.bySwitch, "back", r.back, "told_super", outcome)
}

// modelSender sends reports one after another, so super reads a seat's
// switch before its return.
type modelSender struct {
	mu      sync.Mutex
	waiting []seatReport
	running bool
}

type seatReport struct {
	seat string
	modelReport
}

// sendModelReports hands super every change its local seats owe, super's own
// seat included. It runs on the main loop beside the other notices, and only
// the window that owns a seat has its records, so two windows send one line.
func (t *TUI) sendModelReports() {
	var due []seatReport
	for _, pv := range t.panes {
		if p, ok := pv.(*Pane); ok {
			for _, r := range p.takeModelReports() {
				due = append(due, seatReport{p.name, r})
			}
		}
	}
	if len(due) == 0 {
		return
	}
	s := &t.modelSender
	s.mu.Lock()
	s.waiting = append(s.waiting, due...)
	start := !s.running
	s.running = true
	s.mu.Unlock()
	if start {
		t.safeGo(t.drainModelReports)
	}
}

func (t *TUI) drainModelReports() {
	s := &t.modelSender
	for {
		s.mu.Lock()
		if len(s.waiting) == 0 {
			s.running = false
			s.mu.Unlock()
			return
		}
		r := s.waiting[0]
		s.waiting = s.waiting[1:]
		s.mu.Unlock()
		r.log(r.seat, t.sendInitechLineNow("", r.text(r.seat)))
	}
}
