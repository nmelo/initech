package cmd

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A row starts unknown at the left edge. Changes before it set the
// opening state without adding time. The final change closes the row.
type utilRow struct {
	at    time.Time
	state string
	spent utilTimes
}

func (r *utilRow) change(at time.Time, next string) {
	if at.After(r.at) {
		r.spent[r.state] += at.Sub(r.at)
		r.at = at
	}
	if !slices.Contains(utilStates[:], next) {
		next = "unknown"
	}
	r.state = next
}

// parkPaneSuspended sets the state directly. Seeing a suspension later
// cannot tell us when the pane stopped being idle.
func (r *utilRow) observedPark() {
	if r.state == "idle" {
		r.state = "unknown"
	}
}

type utilLog struct {
	rows    map[string]*utilRow
	viewers map[string]bool
	last    time.Time
	end     time.Time
}

func utilHistory(root string, names []string, start, end time.Time, current map[string]string) (map[string]utilTimes, error) {
	log := utilLog{rows: make(map[string]*utilRow), viewers: make(map[string]bool), end: end}
	for _, name := range names {
		log.rows[name] = &utilRow{at: start, state: "unknown", spent: make(utilTimes)}
	}
	file := filepath.Join(root, ".initech", "initech.log")
	for _, name := range []string{file + ".1", file} {
		if err := log.read(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if current != nil && len(current) == 0 {
		// No TUI answered for an open-ended query. It may have died
		// without logging an exit. Don't extend that session to now.
		log.reset(log.last)
	}
	totals := make(map[string]utilTimes)
	for name, row := range log.rows {
		if current[name] == "suspended" {
			row.observedPark()
		}
		row.change(end, "unknown")
		totals[name] = row.spent
	}
	return totals, nil
}

func (l *utilLog) reset(at time.Time) {
	for _, row := range l.rows {
		row.change(at, "unknown")
	}
}

func (l *utilLog) read(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	in := bufio.NewReader(f)
	for {
		line, err := in.ReadString('\n')
		if err != nil && err != io.EOF {
			return err
		}
		l.record(strings.TrimSpace(line))
		if err == io.EOF {
			break
		}
	}
	return nil
}

// record reads the slog TextHandler prefix. Quoted text inside an unrelated
// message cannot start an interval. A perf line can establish liveness.
func (l *utilLog) record(line string) {
	stamp, rest, ok := strings.Cut(line, " ")
	if !ok || !strings.HasPrefix(stamp, "time=") {
		return
	}
	at, err := time.Parse(time.RFC3339Nano, stamp[len("time="):])
	if err != nil {
		return
	}
	_, rest, _ = strings.Cut(rest, " ")
	rest, ok = strings.CutPrefix(rest, `msg="`)
	if !ok {
		return
	}
	msg, fields, _ := strings.Cut(rest, `"`)
	field := func(key string) string {
		_, tail, _ := strings.Cut(fields, " "+key+"=")
		value, _, _ := strings.Cut(tail, " ")
		return value
	}

	// A viewer writes to the same log, with no local agents. Opening or
	// closing one leaves the session that owns the agents running.
	if msg == "[tui] starting" && field("agents") == "0" {
		l.viewers[field("pid")] = true
		return
	}
	if msg == "[tui] exiting" && l.viewers[field("pid")] {
		delete(l.viewers, field("pid"))
		return
	}
	// checkPreviousCrash logs at the next launch, before the start line.
	// Even a launch after --until can reveal a gap inside the period.
	switch msg {
	case "[logger] log hold on", "[logger] log hold off":
		// initLogger runs before the crash check, even for a viewer.
		// This line neither extends nor ends the previous session.
		return
	case "[pid] previous instance exited without clean shutdown",
		"[pid] previous PID reused by unrelated process — treating as crash",
		"[tui] starting", "[daemon] starting":
		delete(l.viewers, field("pid"))
		l.reset(l.last)
	}
	// A later resume or suspension can disprove an uninterrupted idle
	// interval. Let the next observation close each row, but charge no
	// time beyond the requested end, even if it is in the next file.
	if at.After(l.end) {
		at = l.end
	}
	if at.After(l.last) {
		l.last = at
	}
	switch msg {
	case "[tui] exiting", "[tui] killed by signal", "[tui] panic", "[daemon] shutdown":
		l.reset(at)
	case "[activity] state changed":
		if row := l.rows[field("pane")]; row != nil {
			row.change(at, field("to"))
		}
	case "[resource] agent suspended":
		if row := l.rows[field("agent")]; row != nil {
			row.change(at, "suspended")
		}
	case "[resource] resuming agent":
		if row := l.rows[field("agent")]; row != nil {
			row.observedPark()
			row.change(at, "unknown")
		}
	case "[live-tick] score":
		if row := l.rows[field("agent")]; row != nil {
			state := field("activity")
			// Pane.Activity derives both labels from the stored idle state.
			if state == "background" || state == "pending" {
				state = "idle"
			}
			row.change(at, state)
		}
	case "[live-tick] skip dead/suspended":
		if row := l.rows[field("agent")]; row != nil {
			suspended := field("suspended")
			if suspended == "true" {
				row.observedPark()
				row.change(at, "suspended")
			} else if suspended == "false" && field("alive") == "false" {
				row.change(at, "dead")
			}
		}
	case "[pane] started", "[pane] restarted", "[pane] removed":
		if row := l.rows[field("name")]; row != nil {
			row.change(at, "unknown")
		}
	}
}
