package tui

// held_store.go keeps held mail across a restart of the process that holds it
// (ini-8rkg). A message told "held" (do-not-disturb, a suspended agent, an
// open dialog) lived only in its pane's in-memory queue, so a window 1 restart
// lost it and nobody heard. Each process that owns pane queues now writes its
// own file on every change to a queue, and reads it back at start.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// heldFileVersion is the held file's format version; another version is set
// aside, never read as this one.
const heldFileVersion = 1

// The held files, one per process that owns pane queues, never two writers to
// one file: window 1 and the serve daemon.
const (
	heldFileWindowOne = "held.yaml"
	heldFileServe     = "held-serve.yaml"
)

// Held entry kinds and states, as written.
const (
	heldKindDND       = "dnd"
	heldKindSuspended = "suspended"
	heldKindDialog    = "dialog"
	heldKindAgent     = "agent"
	heldStateHeld     = "held"
	heldStateTyping   = "typing"
)

// heldEntry is one held message on disk.
type heldEntry struct {
	Receipt  string     `yaml:"receipt,omitempty"`
	Pane     string     `yaml:"pane"`
	Text     string     `yaml:"text"`
	Enter    bool       `yaml:"enter"`
	Time     time.Time  `yaml:"time"`
	Kind     string     `yaml:"kind"`
	Released *time.Time `yaml:"released,omitempty"`
	From     string     `yaml:"from,omitempty"`
	State    string     `yaml:"state"`
	// WatchIDs names the watch endings a watch line carries (ini-kbpo), so
	// a line held before a stop is adopted, never sent twice. Optional:
	// the file stays version 1.
	WatchIDs []string `yaml:"watch_ids,omitempty"`
	// Two more optional fields on an entry in state typing. An initech that
	// does not know them types nothing and says "may or may not have arrived".
	// WentIn is when a message went in whose sender was only told "held": the
	// same words from him within alreadyInFor are that message.
	WentIn *time.Time `yaml:"went_in,omitempty"`
	// SeenUnsent: the text was seen in the agent's box and no Enter was pressed.
	SeenUnsent bool `yaml:"seen_unsent,omitempty"`
}

type heldFileBody struct {
	Version int         `yaml:"version"`
	Held    []heldEntry `yaml:"held"`
}

// heldKindOf names why a queued message is held.
func heldKindOf(m QueuedMessage) string {
	switch {
	case m.DND:
		return heldKindDND
	case m.HeldForDialog:
		return heldKindDialog
	case m.HeldForAgent:
		return heldKindAgent
	}
	return heldKindSuspended
}

func heldEntryOf(pane string, m QueuedMessage, state string) heldEntry {
	e := heldEntry{Receipt: m.Receipt, Pane: pane, Text: m.Text, Enter: m.Enter, Time: m.Since, Kind: heldKindOf(m), From: m.From, State: state, WatchIDs: m.WatchIDs}
	if !m.Released.IsZero() {
		r := m.Released
		e.Released = &r
	}
	return e
}

// heldSnapshot is this pane's held mail, oldest first: a message being typed
// (the drain's in-flight one, or the resume loop's), the text in the agent's
// box, the rest a loop has in hand, then the queue, and last what went in and
// nobody knows of yet.
func (p *Pane) heldSnapshot() []heldEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []heldEntry
	if p.redelivering != nil {
		out = append(out, heldEntryOf(p.name, *p.redelivering, heldStateTyping))
	}
	if p.heldTyping != nil {
		out = append(out, heldEntryOf(p.name, *p.heldTyping, heldStateTyping))
	}
	if e := p.heldBox; e != nil && !slices.ContainsFunc(out, func(o heldEntry) bool { return o.Receipt == e.Receipt }) {
		out = append(out, *e)
	}
	for _, m := range p.heldInHand {
		out = append(out, heldEntryOf(p.name, m, heldStateHeld))
	}
	for _, m := range p.messageQueue {
		out = append(out, heldEntryOf(p.name, m, heldStateHeld))
	}
	in := p.wentInEntries(time.Now())
	// A drain still names the message it has just typed. That it went in counts.
	out = slices.DeleteFunc(out, func(o heldEntry) bool {
		return slices.ContainsFunc(in, func(e heldEntry) bool { return e.Receipt == o.Receipt })
	})
	return append(out, in...)
}

// wentInEntries are the messages that went in within alreadyInFor and whose
// senders do not know it. Only the pane the agent has now writes them.
func (p *Pane) wentInEntries(now time.Time) []heldEntry {
	mail := p.newest.Load()
	if mail == nil || mail.owner.Load() != p {
		return nil
	}
	mail.mu.Lock()
	defer mail.mu.Unlock()
	var out []heldEntry
	for from, m := range mail.by {
		if from == "" || from == initechSender || len(m.WatchIDs) > 0 || m.running ||
			m.went.IsZero() || !m.told.IsZero() || now.Sub(m.went) >= alreadyInFor {
			continue
		}
		e, at := heldEntryOf(p.name, waitingFrom(m, m.Arrived), heldStateTyping), m.went
		e.WentIn = &at
		m.onDisk = true
		if mail.stale.IsZero() {
			mail.stale = m.went.Add(alreadyInFor)
		}
		out = append(out, e)
	}
	return out
}

// noteWentIn records that a message went in after its send was answered "held",
// and keeps that for a restart.
func (p *Pane) noteWentIn(m *Message) {
	mail := p.mailbox()
	mail.mu.Lock()
	mine := m.From != "" && mail.by[m.From] == m
	if mine {
		m.went = time.Now()
		mail.stale = m.went.Add(alreadyInFor)
	}
	mail.mu.Unlock()
	if mine {
		p.heldChanged()
	}
}

// expireWentIn rewrites the file once an entry about a message that went in has
// served its time. The maintenance tick calls it.
func (p *Pane) expireWentIn(now time.Time) {
	mail := p.newest.Load()
	if mail == nil {
		return
	}
	mail.mu.Lock()
	due := !mail.stale.IsZero() && !now.Before(mail.stale)
	if due {
		mail.stale = time.Time{}
	}
	mail.mu.Unlock()
	switch {
	case !due:
	case p.safeGo != nil:
		p.safeGo(p.heldChanged) // a write to disk may not hold up the main loop
	default:
		go p.heldChanged()
	}
}

// noteBoxHeld keeps the text in the box in the held file, as typing. unsent
// says that it was seen there and no Enter was pressed. The file has to stop
// saying that BEFORE the first Enter goes out: else a stop in between would ask
// the sender for a second copy. The caller holds sendMu.
func (p *Pane) noteBoxHeld(b *boxText, unsent bool) {
	var e *heldEntry
	if b != nil && b.kept && !b.left && b.msg.Message != nil {
		x := heldEntryOf(p.name, b.msg, heldStateTyping)
		x.SeenUnsent = unsent
		e = &x
	}
	p.mu.Lock()
	old := p.heldBox
	same := old == nil && e == nil || old != nil && e != nil && old.Receipt == e.Receipt && old.SeenUnsent == e.SeenUnsent
	p.heldBox = e
	p.mu.Unlock()
	if !same {
		p.heldChanged()
	}
}

// heldChanged tells the pane's owner its held mail changed, so the file is
// rewritten. Call it with p.mu NOT held.
func (p *Pane) heldChanged() {
	p.mu.Lock()
	hook := p.heldHook
	p.mu.Unlock()
	if hook != nil {
		hook(p)
	}
}

// setHeldHook wires a pane to its owner's held file.
func (p *Pane) setHeldHook(w *heldWriter) {
	if w == nil {
		return
	}
	p.mu.Lock()
	p.heldHook = w.update
	p.heldDurable = w.durable
	p.mu.Unlock()
}

// heldOnDisk writes the pane's held mail now and reports whether the held
// file holds it: a watch line is marked handed only once it is on disk
// (ini-kbpo). A pane with no held file reports true: there is no stop to
// survive.
func (p *Pane) heldOnDisk() bool {
	p.heldChanged()
	p.mu.Lock()
	durable := p.heldDurable
	p.mu.Unlock()
	return durable == nil || durable()
}

// durable reports whether the file holds what the writer has: it has been
// read back at start and its last write did not fail.
func (w *heldWriter) durable() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ready && !w.failed
}

// typeInHand marks msgs as taken off the queue by a loop that types them one
// at a time (resume): they stay in the file, the current one as typing.
func (p *Pane) typeInHand(msgs []QueuedMessage) {
	p.mu.Lock()
	p.heldInHand = append([]QueuedMessage(nil), msgs...)
	p.mu.Unlock()
	p.heldChanged()
}

// typingNext marks the next message in hand as being typed.
func (p *Pane) typingNext() {
	p.mu.Lock()
	if len(p.heldInHand) > 0 {
		m := p.heldInHand[0]
		p.heldTyping = &m
		p.heldInHand = p.heldInHand[1:]
	}
	p.mu.Unlock()
	p.heldChanged()
}

// typedOne clears the typing mark once the send has its verdict.
func (p *Pane) typedOne() {
	p.mu.Lock()
	p.heldTyping = nil
	p.mu.Unlock()
	p.heldChanged()
}

// heldWriter writes one process's held file. Writes are serialized, so the
// file always holds the latest state of every pane.
type heldWriter struct {
	mu   sync.Mutex
	path string
	// panes is keyed by pane OBJECT: a replaced pane and its successor
	// share a name for a moment, and neither may overwrite the other's mail.
	panes  map[*Pane][]heldEntry
	failed bool // a write failed; exit says what could not be kept
	// ready is false until the owner has read the file back at start: before
	// that a write would replace the file it has not read (an empty pane
	// removes it), so changes are only recorded.
	ready bool
}

// start marks the file read back and writes the current state once.
func (w *heldWriter) start() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ready = true
	if err := w.writeLocked(); err != nil {
		LogWarn("held", "held mail could not be written; it survives only while this process runs", "file", w.path, "err", err)
		w.failed = true
	}
}

func newHeldWriter(root, name string) *heldWriter {
	if root == "" {
		return nil
	}
	return &heldWriter{path: filepath.Join(layoutDir(root), name), panes: map[*Pane][]heldEntry{}}
}

// update records one pane's held mail and rewrites the file.
func (w *heldWriter) update(pane *Pane) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	entries := pane.heldSnapshot() // Sample under the writer lock so an older queued snapshot cannot undo a withdrawal.
	if len(entries) == 0 {
		delete(w.panes, pane)
	} else {
		w.panes[pane] = entries
	}
	if !w.ready {
		return
	}
	if err := w.writeLocked(); err != nil {
		if !w.failed {
			LogWarn("held", "held mail could not be written; it survives only while this process runs",
				"file", w.path, "panes", len(w.panes), "err", err)
		}
		w.failed = true
		return
	}
	w.failed = false
}

// all is every held entry, oldest first.
func (w *heldWriter) all() []heldEntry {
	var out []heldEntry
	for _, es := range w.panes {
		out = append(out, es...)
	}
	// Oldest first; a pane's own order breaks ties (its entries are already
	// in its order, and the sort is stable within equal times by pane).
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.Before(out[j].Time)
		}
		return out[i].Pane < out[j].Pane
	})
	return out
}

// writeLocked writes the file atomically (a temp file in the same folder,
// renamed over the old one), mode 0600; no entries removes it.
func (w *heldWriter) writeLocked() error {
	entries := w.all()
	if len(entries) == 0 {
		if err := os.Remove(w.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := yaml.Marshal(&heldFileBody{Version: heldFileVersion, Held: entries})
	if err != nil {
		return err
	}
	dir := filepath.Dir(w.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".held-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name) // after a successful rename there is nothing here
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, w.path)
}

// unkept is, after a failed write, one line per pane with held mail: what
// could not be kept. Empty when every write succeeded.
func (w *heldWriter) unkept() []string {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.failed {
		return nil
	}
	byName := map[string][]heldEntry{}
	for _, es := range w.panes {
		for _, e := range es {
			if e.WentIn == nil { // that one is not held any more
				byName[e.Pane] = append(byName[e.Pane], e)
			}
		}
	}
	var lines []string
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		senders := map[string]bool{}
		var list []string
		for _, e := range byName[n] {
			s := e.From
			if s == "" {
				s = "unknown"
			}
			if !senders[s] {
				senders[s] = true
				list = append(list, s)
			}
		}
		lines = append(lines, fmt.Sprintf("initech: %d held message(s) to %s (from %v) could not be kept across this restart", len(byName[n]), n, list))
	}
	return lines
}

// errHeldFileBad is a held file that does not parse or has another version.
var errHeldFileBad = errors.New("held file does not parse or has another version")

// readHeldFile reads a held file. A missing file is no entries; a bad one is
// errHeldFileBad.
func readHeldFile(path string) ([]heldEntry, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}
	var body heldFileBody
	if err := yaml.Unmarshal(data, &body); err != nil {
		return nil, fmt.Errorf("%w: %v", errHeldFileBad, err)
	}
	if body.Version != heldFileVersion {
		return nil, fmt.Errorf("%w: version %d", errHeldFileBad, body.Version)
	}
	return body.Held, nil
}

// setAside renames a bad held file to <name>.bad-<time>, never deleting it.
func setAsideHeldFile(path string, now time.Time) (string, error) {
	aside := path + ".bad-" + now.UTC().Format("20060102T150405Z")
	return aside, os.Rename(path, aside)
}

// heldLines are what a start says about held mail it could not put back, to
// whom: one line per message.
type heldLine struct{ to, text string }

// requeueHeld puts the held entries read at start back on their panes
// (ini-8rkg), each pane's in arrival order ahead of anything new, and returns
// the lines owed to senders. panes finds a live local pane by name.
//
// Do-not-disturb does not survive a restart, so dnd mail goes back released,
// as by dnd off; dialog mail waits for a dialog with its deadline counted from
// now; suspended mail stays queued. An entry marked typing is never typed
// again: its sender is told it may or may not have arrived, or that it was not
// submitted when it was seen in the box with no Enter, and nothing when it went
// in. What the agent may have is remembered (joinTyped). A pane that is
// gone, or a queue already full, is said to the sender.
func requeueHeld(entries []heldEntry, panes func(string) *Pane, now time.Time) []heldLine {
	var lines []heldLine
	byPane := map[string][]QueuedMessage{}
	var order []string
	for _, e := range entries {
		since := e.Time.Format("15:04")
		if e.State == heldStateTyping && e.WentIn != nil {
			restoredReceipt(e, ReceiptTyped, "")
			if p := panes(e.Pane); p != nil && now.Sub(*e.WentIn) < alreadyInFor && !wakesAnew(p.cfg.Command, false) {
				p.remember(e, func(m *Message) { m.went = *e.WentIn })
			}
			continue
		}
		if e.State == heldStateTyping && e.SeenUnsent {
			next := "send it again"
			if p := panes(e.Pane); p != nil && p.typesClaudeStyle() {
				next = "peek before you send it again" // the resumed session can bring it back
			}
			restoredReceipt(e, ReceiptDropped, "not submitted: initech restarted with the text in the box")
			lines = append(lines, heldLine{e.From, fmt.Sprintf("the message to %s held since %s was not submitted: initech restarted while it stood in the box; %s", e.Pane, since, next)})
			continue
		}
		if e.State == heldStateTyping {
			if p := panes(e.Pane); p != nil {
				p.remember(e, func(m *Message) { m.unknown = true })
			}
			// Neither held nor typed after the restart: unknown (ini-yjcy).
			restoredReceipt(e, ReceiptUnknown, "")
			lines = append(lines, heldLine{e.From, fmt.Sprintf("the message to %s held since %s may or may not have arrived (initech restarted while typing it)", e.Pane, since)})
			continue
		}
		if panes(e.Pane) == nil {
			restoredReceipt(e, ReceiptDropped, e.Pane+" no longer exists")
			lines = append(lines, heldLine{e.From, fmt.Sprintf("held message to %s since %s was not delivered: %s no longer exists", e.Pane, since, e.Pane)})
			continue
		}
		if e.Receipt == "" {
			// Held by an initech that minted none: one now, so it can be
			// withdrawn and watched (ini-yjcy). held.yaml stays version 1.
			LogInfo("held", "restored hold had no receipt; minted one", "pane", e.Pane, "kind", e.Kind)
		}
		m := waitingFrom(panes(e.Pane).remember(e, func(*Message) {}), e.Time)
		switch e.Kind {
		case heldKindDND:
			m.DND, m.Released = true, now
		case heldKindAgent:
			m.HeldForAgent = true
		case heldKindDialog:
			m.HeldForDialog, m.Released = true, now
		}
		if _, seen := byPane[e.Pane]; !seen {
			order = append(order, e.Pane)
		}
		byPane[e.Pane] = append(byPane[e.Pane], m)
	}
	for _, name := range order {
		p := panes(name)
		msgs := byPane[name]
		p.mu.Lock()
		// The same cap as a live send (ini-pt3j, queue_cap.go): the oldest
		// kept while they fit by count and by bytes, each other one told to
		// its sender. Checked against what is already queued plus what this
		// restore has kept so far.
		// The limit reads only count and bytes, so the kept ones are counted
		// behind the live ones and put in front at the end.
		live := append([]QueuedMessage(nil), p.messageQueue...)
		var keep, refused []QueuedMessage
		var limit string
		for _, m := range msgs {
			if len(refused) == 0 {
				if limit = p.queueLimitLocked(m); limit == "" {
					keep = append(keep, m)
					p.messageQueue = append(p.messageQueue, m)
					continue
				}
			}
			refused = append(refused, m) // past the first refused, all are
		}
		p.messageQueue = append(keep, live...)
		p.mu.Unlock()
		for _, m := range keep {
			p.noteReceipt(m, ReceiptHeld)
		}
		for _, m := range refused {
			p.dropReceipt(m, queueRefusal(name, limit, "it has typed what it holds"))
			lines = append(lines, heldLine{m.From, fmt.Sprintf("held message to %s since %s was not delivered: %s",
				name, m.Since.Format("15:04"), queueRefusal(name, limit, "it has typed what it holds"))})
		}
		LogInfo("held", "held mail put back after a restart", "pane", name, "count", len(keep), "refused", len(refused))
		p.heldChanged()
		if !p.IsSuspended() {
			p.startModalDrain() // suspended mail waits for the wake
		}
	}
	return lines
}

// remember makes the message of a held entry again and enters it as its sender's
// newest. The entries come oldest first, so the last one stays.
func (p *Pane) remember(e heldEntry, end func(*Message)) *Message {
	m := restoredMessage(e)
	end(m)
	if e.From == "" || e.From == initechSender || len(e.WatchIDs) > 0 {
		return m
	}
	mail := p.mailbox()
	mail.mu.Lock()
	defer mail.mu.Unlock()
	mail.by[e.From] = m
	if !m.went.IsZero() {
		mail.stale = m.went.Add(alreadyInFor)
	}
	return m
}

// restoredReceipt records the receipt of a held entry that does not go back
// on a pane: unknown when it was being typed, dropped when its pane is gone.
func restoredReceipt(e heldEntry, state, why string) {
	if e.Receipt != "" {
		receipts.set(e.Pane, e.Receipt, e.From, e.Kind, state, why, e.Time)
	}
}

// loadHeldMail reads window 1's held file at start, after the panes are built
// and before the main loop serves a send (ini-8rkg), puts the mail back, and
// says what it could not. Main goroutine.
func (t *TUI) loadHeldMail(now time.Time) {
	if t.held == nil {
		return
	}
	defer t.held.start()
	entries, err := readHeldFile(t.held.path)
	if errors.Is(err, errHeldFileBad) {
		aside, rerr := setAsideHeldFile(t.held.path, now)
		LogWarn("held", "held mail file did not parse; set aside", "file", t.held.path, "aside", aside, "err", err, "rename_err", rerr)
		t.sendInitechLine(fmt.Sprintf("the held mail file %s did not parse and was set aside as %s; the mail in it was not delivered", filepath.Base(t.held.path), filepath.Base(aside)))
		return
	}
	if err != nil {
		LogWarn("held", "held mail file could not be read", "file", t.held.path, "err", err)
		return
	}
	if len(entries) == 0 {
		return
	}
	local := func(name string) *Pane {
		for _, pv := range t.panes {
			if p, ok := pv.(*Pane); ok && p.name == name {
				return p
			}
		}
		return nil
	}
	for _, l := range requeueHeld(entries, local, now) {
		t.tellSender(l.to, l.text)
	}
}

// tellSender says one line to whoever sent a held message: an agent here
// through the send path, the operator or a sender outside any pane as a
// notice in window 1, anyone else
// (a peer, or no sender recorded) to super, naming them.
func (t *TUI) tellSender(from, text string) {
	switch {
	case from == operatorSender || from == outsideSender:
		t.notifications = append(t.notifications, notification{
			event:   AgentEvent{Type: EventAgentStalled, Detail: text, Time: time.Now()},
			expires: time.Now().Add(notificationTTL),
		})
		LogInfo("held", "operator told about held mail", "words", len(text))
	case from != "" && t.hasLocalPane(from):
		t.sendInitechLineTo(from, text)
	default:
		who := from
		if who == "" {
			who = "an unknown sender"
		}
		t.sendInitechLine(fmt.Sprintf("for %s: %s", who, text))
	}
}

// tellSenderPane is the pane tellSender would type into for from: the
// sender's own pane when it is local, the operator's notice (no pane, "")
// for the operator, super for anyone else. Main goroutine.
func (t *TUI) tellSenderPane(from string) string {
	switch {
	case from == operatorSender || from == outsideSender:
		return ""
	case from != "" && t.hasLocalPane(from):
		return from
	default:
		return superPaneName
	}
}

// hasLocalPane reports a local pane of that name. Main goroutine.
func (t *TUI) hasLocalPane(name string) bool {
	for _, pv := range t.panes {
		if p, ok := pv.(*Pane); ok && p.name == name {
			return true
		}
	}
	return false
}

// loadHeldMail is the serve daemon's start read of its own held file
// (ini-8rkg): the same rules as window 1's. A line goes to the sender's pane
// when the sender is one of this daemon's agents; otherwise it is logged, as
// the daemon has no super of its own.
func (d *Daemon) loadHeldMail(now time.Time) {
	if d.held == nil {
		return
	}
	defer d.held.start()
	entries, err := readHeldFile(d.held.path)
	if errors.Is(err, errHeldFileBad) {
		aside, rerr := setAsideHeldFile(d.held.path, now)
		LogWarn("held", "held mail file did not parse; set aside", "file", d.held.path, "aside", aside, "err", err, "rename_err", rerr)
		return
	}
	if err != nil || len(entries) == 0 {
		if err != nil {
			LogWarn("held", "held mail file could not be read", "file", d.held.path, "err", err)
		}
		return
	}
	for _, l := range requeueHeld(entries, d.findPane, now) {
		if p := d.findPane(l.to); p != nil {
			line := "[from " + initechSender + "] " + l.text
			go initechSend(p, line, sendOrigin{From: initechSender})
			continue
		}
		LogWarn("held", "held mail not delivered after a restart; its sender is not an agent here", "from", l.to, "words", len(l.text))
	}
}
