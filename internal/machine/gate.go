package machine

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ClearAfter is how long all three numbers must stay under the ceiling
// before it clears, so a dip under for one reading does not let a start
// through only to engage again. Clearing's words say "one minute": change
// both together.
const ClearAfter = time.Minute

// Reading is one look at the machine. A number whose OK is false could not
// be read; it never engages the ceiling. FreeGB is reclaimable memory: what
// the system can hand out now, not the bare free pages. SwapGB, swap in use,
// is information for the fleet line and never engages the ceiling.
type Reading struct {
	Awake     int
	AwakeOK   bool
	FreeGB    float64
	FreeOK    bool
	CPU       float64 // whole-machine busy percentage
	CPUOK     bool
	CPUMinute bool // full minute since the previous reading
	Load      float64
	LoadOK    bool
	SwapGB    float64
	SwapOK    bool
	At        time.Time
}

// On macOS the fixed CPU limit takes precedence over the configured load limit.
const cpuLimit = 90

func (r Reading) cpuOrLoadOver(c Ceiling) bool {
	if r.CPUOK {
		return r.CPU >= cpuLimit
	}
	return r.LoadOK && r.Load >= c.Load
}

// Over reports whether an active measure is at its limit.
// Free memory is "at" the ceiling at or below its value.
func Over(r Reading, c Ceiling) bool {
	return (r.AwakeOK && r.Awake >= c.Sessions) ||
		(r.FreeOK && r.FreeGB <= c.FreeMemoryGB) ||
		r.cpuOrLoadOver(c)
}

// Gate holds whether the ceiling is engaged. It engages on the first reading
// at or above the ceiling and clears only once every reading for ClearAfter
// has been under it. Safe for use from any goroutine.
type Gate struct {
	mu         sync.Mutex
	engaged    bool
	underSince time.Time
	last       Reading
	ceiling    Ceiling
	seen       bool
	// admitted is how many starts and wakes Admit let through since the last
	// reading. They are awake before the next reading can count them, so
	// Admit counts them itself: a burst of wakes inside one minute cannot
	// carry the machine past the ceiling between two readings.
	admitted int
}

// Step records one reading against c at now and returns whether the gate is
// engaged after it, and whether this step cleared it.
func (g *Gate) Step(r Reading, c Ceiling, now time.Time) (engaged, cleared bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r.At.IsZero() {
		r.At = now
	}
	g.last, g.ceiling, g.seen = r, c, true
	g.admitted = 0
	if Over(r, c) {
		g.engaged = true
		g.underSince = time.Time{}
		return true, false
	}
	if !g.engaged {
		return false, false
	}
	if g.underSince.IsZero() {
		g.underSince = now
	}
	if now.Sub(g.underSince) >= ClearAfter {
		g.engaged = false
		g.underSince = time.Time{}
		return false, true
	}
	return true, false
}

// Admit asks to start or wake one agent. It refuses, with the refusal's
// words, when the gate is engaged or when the last reading's awake count
// plus the agents admitted since would be at the ceiling; otherwise it
// counts the agent and lets it through. A gate with no reading admits:
// the ceiling never engages on numbers it has not read.
func (g *Gate) Admit() (ok bool, words string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.seen {
		return true, ""
	}
	r := g.last
	if r.AwakeOK {
		r.Awake += g.admitted
	}
	if g.engaged && !Over(r, g.ceiling) && !g.underSince.IsZero() {
		return false, Clearing(r, g.ceiling, g.underSince, g.underSince.Add(ClearAfter))
	}
	if g.engaged || Over(r, g.ceiling) {
		return false, Refusal(r, g.ceiling)
	}
	if r.AwakeOK {
		g.admitted++
	}
	return true, ""
}

// AdmitExempt lets one agent through whatever the ceiling: the rig's
// coordinator (ini-o9dy), so a rig is never up with nobody to run it. It
// counts the agent as Admit does, so the coordinator still counts as an
// awake session for every start after it. used reports whether the ceiling
// would have refused it (engaged, or a figure at or over), and over names
// what was over in short form for the log: "load 30/30", or "clearing" in
// the hold. A gate with no reading has nothing to exempt from.
func (g *Gate) AdmitExempt() (used bool, over string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.seen {
		return false, ""
	}
	r := g.last
	if r.AwakeOK {
		r.Awake += g.admitted
		g.admitted++
	}
	if short := overShort(r, g.ceiling); short != "" {
		return true, short
	}
	if g.engaged {
		return true, "clearing"
	}
	return false, ""
}

// Engaged reports whether the gate is engaged now. A gate that has never
// had a reading is not engaged.
func (g *Gate) Engaged() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.engaged
}

// Snapshot is the gate's last reading, its ceiling, whether it is engaged,
// and whether it has had a reading at all.
func (g *Gate) Snapshot() (r Reading, c Ceiling, engaged, seen bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.last, g.ceiling, g.engaged, g.seen
}

// Refusal is the line a refused start or wake shows in the pane and in
// status. It names the figure or figures at or over the ceiling first, then
// the rest: "not started: the Mac is at its ceiling: CPU 93% over 2 s at or over 90%
// (0 awake sessions, 28.2 GB free, load 12)" (ini-o9dy). Free memory is over at or
// under its floor: "6.1 GB free at or under 8 GB". A figure that could not
// be read is never over. With none over, it gives every figure and the
// ceiling.
func Refusal(r Reading, c Ceiling) string {
	var over, rest []string
	if r.AwakeOK && r.Awake >= c.Sessions {
		over = append(over, fmt.Sprintf("%d awake sessions at or over %d", r.Awake, c.Sessions))
	} else {
		rest = append(rest, awakeText(r)+" awake sessions")
	}
	if r.FreeOK && r.FreeGB <= c.FreeMemoryGB {
		over = append(over, freeText(r)+" GB free at or under "+num(c.FreeMemoryGB)+" GB")
	} else {
		rest = append(rest, freeText(r)+" GB free")
	}
	if r.CPUOK {
		if r.cpuOrLoadOver(c) {
			over = append(over, cpuText(r)+" at or over "+num(cpuLimit)+"%")
		} else {
			rest = append(rest, cpuText(r))
		}
		rest = append(rest, "load "+loadText(r))
	} else if r.cpuOrLoadOver(c) {
		over = append(over, "load "+loadText(r)+" at or over "+num(c.Load))
		rest = append(rest, "CPU unreadable")
	} else {
		rest = append(rest, "load "+loadText(r))
	}
	if len(over) == 0 {
		return fmt.Sprintf("not started: the Mac is at its ceiling: %s; ceiling %d / %s GB / %s",
			strings.Join(rest, ", "), c.Sessions, num(c.FreeMemoryGB), activeLimit(r, c))
	}
	words := "not started: the Mac is at its ceiling: " + strings.Join(over, ", ")
	if len(rest) > 0 {
		words += " (" + strings.Join(rest, ", ") + ")"
	}
	return words
}

// overShort is the figures at or over the ceiling in short form, for the log
// of an exempt start: "load 30/30", "41/40 sessions", "6.1/8 GB free". ""
// when none is.
func overShort(r Reading, c Ceiling) string {
	var over []string
	if r.AwakeOK && r.Awake >= c.Sessions {
		over = append(over, fmt.Sprintf("%d/%d sessions", r.Awake, c.Sessions))
	}
	if r.FreeOK && r.FreeGB <= c.FreeMemoryGB {
		over = append(over, freeText(r)+"/"+num(c.FreeMemoryGB)+" GB free")
	}
	if r.cpuOrLoadOver(c) {
		if r.CPUOK {
			over = append(over, "CPU "+cpuPercent(r)+"%/"+num(cpuLimit)+"%")
		} else {
			over = append(over, "load "+loadText(r)+"/"+num(c.Load))
		}
	}
	return strings.Join(over, ", ")
}

// Clearing is the refusal during the hold, once every figure is under: the
// ceiling stays engaged until ClearAfter under, so the words say since when
// and when starts resume, instead of blaming figures that are under: "not
// started: the ceiling is clearing: every figure under since 14:02 (28/40
// sessions, 11.0 GB free over the 8 GB floor, load 12/30); starts again after
// one minute under, at 14:03". Times print in their own location (the
// readings' clock); an unread figure is "?".
func Clearing(r Reading, c Ceiling, since, resume time.Time) string {
	active := "load " + loadText(r) + "/" + num(c.Load)
	if r.CPUOK {
		active = cpuText(r) + ", limit " + num(cpuLimit) + "%"
	}
	return fmt.Sprintf("not started: the ceiling is clearing: every figure under since %s "+
		"(%s/%d sessions, %s GB free over the %s GB floor, %s); starts again after one minute under, at %s",
		since.Format("15:04"), awakeText(r), c.Sessions, freeText(r), num(c.FreeMemoryGB), active,
		resume.Format("15:04"))
}

// Deferred is what a sender hears when its send to a suspended agent is held
// at the ceiling, after "deferred to <agent> — ".
const Deferred = "the Mac is at its ceiling; will wake and deliver when it is under"

// StatusLine is status's fleet line: "fleet 41 awake · 6.1 GB free · swap 2.3
// GB · load 34 · ceiling 40 / 8 GB (default) / 30". It names where the free
// memory value came from; the refusal gives the value alone.
func StatusLine(r Reading, c Ceiling) string {
	swap := "?"
	if r.SwapOK {
		swap = strconv.FormatFloat(r.SwapGB, 'f', 1, 64)
	}
	load := "load " + loadText(r)
	if r.CPUOK {
		load += " · " + cpuText(r)
	}
	free := num(c.FreeMemoryGB) + " GB"
	if c.FreeSource != "" {
		free += " (" + c.FreeSource + ")"
	}
	return fmt.Sprintf("fleet %s awake · %s GB free · swap %s GB · %s · ceiling %d / %s / %s",
		awakeText(r), freeText(r), swap, load, c.Sessions, free, activeLimit(r, c))
}

// Hundredths distinguish the nearest readings either side of 90%
// (one percentage point in one of sixty intervals).
func cpuPercent(r Reading) string {
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(r.CPU, 'f', 2, 64), "0"), ".")
}

func cpuText(r Reading) string {
	seconds := cpuWindowSeconds
	if r.CPUMinute {
		seconds = cpuMinuteSeconds
	}
	return fmt.Sprintf("CPU %s%% over %d s", cpuPercent(r), seconds)
}

func activeLimit(r Reading, c Ceiling) string {
	if r.CPUOK {
		return num(cpuLimit) + "% CPU"
	}
	return num(c.Load)
}

func awakeText(r Reading) string {
	if !r.AwakeOK {
		return "?"
	}
	return strconv.Itoa(r.Awake)
}

func freeText(r Reading) string {
	if !r.FreeOK {
		return "?"
	}
	return strconv.FormatFloat(r.FreeGB, 'f', 1, 64)
}

func loadText(r Reading) string {
	if !r.LoadOK {
		return "?"
	}
	return num(r.Load)
}

// num prints a ceiling value without a trailing ".0": 8, 7.5.
func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
