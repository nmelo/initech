package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/watch"
)

const (
	restMode     = "  ⏵⏵ bypass permissions on (shift+tab to cycle) · ← for agents"
	restProcs    = "100 1 02:00:00 claude\n300 1 02:00:00 codex\n"
	idleSetting  = 10 * time.Minute
	claudeIsFine = "" // the reason of an agent nothing keeps awake
)

// restRig is window 1 with one resting agent and the setting at ten minutes.
type restRig struct {
	t     *testing.T
	ui    *TUI
	p     *Pane
	log   *journalTail
	procs string
	lost  bool // the process list cannot be read
	lines []string
}

// inRestRig runs fn in a bubble of fake time with a Claude agent whose turn
// has ended and whose conversation, footer and processes all read clean.
func inRestRig(t *testing.T, fn func(*restRig)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		r := &restRig{t: t, log: &journalTail{}, procs: restProcs}
		old := procSampler
		procSampler = &treeSampler{read: r.table, now: time.Now, run: func(f func()) { f() }}
		defer func() { procSampler = old }()
		p := turnPane(t, "eng4")
		p.emu.Resize(100, 24)
		p.pid, p.startedAt = 100, time.Now()
		p.cfg = PaneConfig{Name: "eng4", Dir: t.TempDir(), AgentType: config.AgentTypeClaudeCode, Command: []string{"claude", "--continue"}}
		p.safeGo = func(fn func()) { fn() }
		r.p = p
		r.ui = &TUI{panes: []PaneView{p}, projectRoot: t.TempDir(), idleSuspend: idleSetting,
			quitCh: make(chan struct{}), agentEvents: make(chan AgentEvent, 256)}
		r.ui.idleProcesses = func() (*procTree, error) {
			out, err := r.table()
			return parseProcTable(out, time.Now()), err
		}
		r.says(nextQuestion, finishedReply)
		turnRows(t, p, "⏺ OK", restMode)
		fn(r)
	})
}

func (r *restRig) table() (string, error) {
	if r.lost {
		return "", errors.New("no process list")
	}
	return r.procs, nil
}

// says adds lines to the conversation, as Claude appends to its file.
func (r *restRig) says(lines ...string) {
	r.t.Helper()
	r.lines = append(r.lines, lines...)
	s484Transcript(r.t, r.p.jsonlDir, "local.jsonl", r.lines...)
	r.p.journalTick(r.log)
}

// rest lets d pass with the window's own ticks: every second the pane, every
// ten the sleep.
func (r *restRig) rest(d time.Duration) {
	r.t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); {
		time.Sleep(time.Second)
		for _, pv := range r.ui.panes {
			maintainPaneFrame(pv.(*Pane))
		}
		r.ui.modalMaintenance(time.Now())
		if time.Now().Unix()%10 == 0 {
			r.ui.idleSleepRound(time.Now())
		}
	}
}

func (r *restRig) reason() string {
	_, why := r.ui.idleSleepOf(r.p)
	return why
}

// staysAwake fails unless the agent is awake for exactly this reason.
func (r *restRig) staysAwake(why string) {
	r.t.Helper()
	if r.p.IsSuspended() || !r.p.IsAlive() || r.reason() != why {
		r.t.Errorf("suspended %v, alive %v, reason %q; want awake for %q", r.p.IsSuspended(), r.p.IsAlive(), r.reason(), why)
	}
}

func (r *restRig) sleeps() {
	r.t.Helper()
	if at, _ := r.ui.idleSleepOf(r.p); !r.p.IsSuspended() || at.IsZero() {
		r.t.Fatalf("not put to sleep: state %v, reason %q", r.p.Activity(), r.reason())
	}
}

// codex turns the agent into a Codex seat showing a capture.
func (r *restRig) codex(capture string) {
	r.t.Helper()
	p := r.p
	p.agentType, p.pid = config.AgentTypeCodex, 300
	p.cfg.AgentType, p.cfg.Command = config.AgentTypeCodex, []string{"codex", "-m", "test"}
	r.ui.codexLookup = func(context.Context, PaneConfig, string) (string, error) { return "thread-1", nil }
	r.shows(capture)
}

func (r *restRig) shows(capture string) {
	r.t.Helper()
	rows := strings.Split(strings.TrimRight(agentCapture(r.t, capture), "\n"), "\n")
	r.p.emu.Resize(130, max(40, len(rows)))
	paintRows(r.t, r.p, rows)
	r.p.lastOutputTime = time.Now()
	r.p.markFrameChanged()
}

func jobAt(line string, at time.Time) string {
	return strings.ReplaceAll(line, "2026-01-01T12:00:02Z", at.UTC().Format(time.RFC3339))
}

// The positive twin of every row below: an agent nothing speaks for sleeps,
// at its time and not before, and says so.
func TestIdleSleep_AnIdleAgentGoesToSleepAtItsTime(t *testing.T) {
	inRestRig(t, func(r *restRig) {
		r.rest(idleSetting - 15*time.Second)
		if r.p.IsSuspended() {
			t.Fatal("asleep before its time")
		}
		r.rest(40 * time.Second)
		r.sleeps()
		if !r.ui.fleetState().IsSuspended("eng4") {
			t.Error("the sleep is not recorded for a restart of the window")
		}
		if ev := <-r.ui.agentEvents; ev.Type != EventAgentSuspended || ev.Detail != "eng4 put to sleep: idle for 10m" {
			t.Errorf("event %v %q", ev.Type, ev.Detail)
		}
	})
	inRestRig(t, func(r *restRig) {
		r.codex("local-codex-0170-idle")
		r.rest(idleSetting + 40*time.Second)
		r.sleeps()
	})
}

// a. A build behind an idle pane: seen in the conversation, in the footer, in
// the process list, or on Codex's screen, each alone is enough.
func TestIdleSleep_ABuildBehindAnIdlePaneKeepsItAwake(t *testing.T) {
	for name, build := range map[string]func(*restRig){
		"the footer": func(r *restRig) {
			turnRows(r.t, r.p, "⏺ OK", "  ⏵⏵ bypass permissions on · 1 shell · ↓ to manage")
		},
		"the process list": func(r *restRig) { r.procs += "101 100 01:00:00 zsh\n" },
		"Codex's screen":   func(r *restRig) { r.codex("local-codex-0170-bgterm-idle") },
		"a shell under Codex": func(r *restRig) {
			r.codex("local-codex-0170-idle")
			r.procs += "301 300 01:00:00 codex-code-mode\n302 301 01:00:00 zsh\n"
		},
	} {
		t.Run(name, func(t *testing.T) {
			inRestRig(t, func(r *restRig) {
				build(r)
				r.rest(idleSetting + 2*time.Minute)
				if !r.p.IsAlive() {
					t.Fatal("the build died with its agent")
				}
				if r.p.Activity() == StateIdle {
					r.staysAwake(awakeWork)
				}
			})
		})
	}
	t.Run("the conversation", func(t *testing.T) {
		inRestRig(t, func(r *restRig) {
			r.says(jobAt(jobBash, time.Now()), jobAt(jobResult, time.Now()), finishedReply)
			r.procs += "101 100 01:00:00 zsh\n"
			r.rest(idleSetting + 2*time.Minute)
			if !r.p.IsAlive() || r.p.Activity() != StateBackground {
				t.Fatalf("alive %v, %v", r.p.IsAlive(), r.p.Activity())
			}
		})
	})
	// The build ends a minute before the time is over: the wait starts there,
	// whoever saw it.
	for name, c := range map[string]struct{ build, end func(*restRig) }{
		"the footer": {func(r *restRig) { turnRows(r.t, r.p, "⏺ OK", "  ⏵⏵ bypass permissions on · 1 shell") },
			func(r *restRig) { turnRows(r.t, r.p, "⏺ OK", restMode) }},
		"Codex's screen": {func(r *restRig) { r.codex("local-codex-0170-bgterm-idle") },
			func(r *restRig) { r.shows("local-codex-0170-idle") }},
	} {
		t.Run("it ends late, "+name, func(t *testing.T) {
			inRestRig(t, func(r *restRig) {
				c.build(r)
				r.rest(idleSetting - time.Minute)
				c.end(r)
				r.rest(idleSetting - time.Minute)
				r.staysAwake("")
				r.rest(2 * time.Minute)
				r.sleeps()
			})
		})
	}
	// Only the process list saw it, first when the time was over.
	t.Run("it ends late, the process list", func(t *testing.T) {
		inRestRig(t, func(r *restRig) {
			r.procs += "101 100 01:00:00 zsh\n"
			r.rest(idleSetting + 5*time.Minute)
			r.staysAwake(awakeWork)
			r.procs = restProcs
			r.rest(idleSetting - time.Minute)
			r.staysAwake("")
			r.rest(2 * time.Minute)
			r.sleeps()
		})
	})
}

// b. A monitor, also a persistent one after the five minutes Claude gives any
// other; and a watch of initech's own wakes the agent it belongs to.
func TestIdleSleep_AMonitorKeepsItAwakeAndAWatchWakesIt(t *testing.T) {
	for name, lines := range map[string][]string{
		"persistent":                {lastingMonitor, lastingMonitorResult},
		"persistent, a text result": {lastingMonitor, lastingMonitorText},
	} {
		t.Run(name, func(t *testing.T) {
			inRestRig(t, func(r *restRig) {
				var now []string
				for _, l := range lines {
					now = append(now, jobAt(l, time.Now()))
				}
				r.says(append(now, finishedReply)...)
				r.procs += "101 100 01:00:00 zsh\n"
				r.rest(idleSetting + 2*time.Minute)
				if !r.p.IsAlive() || r.p.Activity() != StateBackground {
					t.Fatalf("alive %v, %v: the monitor is forgotten", r.p.IsAlive(), r.p.Activity())
				}
			})
		})
	}
	t.Run("a watch", func(t *testing.T) {
		inRestRig(t, func(r *restRig) {
			if err := os.MkdirAll(filepath.Join(r.ui.projectRoot, ".initech"), 0o700); err != nil {
				t.Fatal(err)
			}
			r.p.receipts = newReceiptBook()
			r.ui.loadWatches(r.ui.projectRoot, time.Now())
			defer func() { onReceipt = nil }()
			woke := 0
			r.p.onSuspendedMessage = func(*Pane) { woke++ }
			id, err := r.ui.watches.Add(watch.Watch{Owner: "eng4", Kind: watch.KindDeadline, Why: "check the build",
				Deadline: time.Now().Add(20 * time.Minute)}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			r.rest(idleSetting + time.Minute)
			r.sleeps()
			if err := r.ui.watches.End(id, watch.Fired, "", time.Now(), time.Now()); err != nil {
				t.Fatal(err)
			}
			r.ui.deliverWatches(time.Now())
			if woke != 1 || r.p.QueueLen() != 1 {
				t.Errorf("woke %d times with %d lines, want 1 and 1", woke, r.p.QueueLen())
			}
		})
	})
}

// c. Words in the box that were never sent.
func TestIdleSleep_UnsentWordsKeepItAwake(t *testing.T) {
	inRestRig(t, func(r *restRig) {
		rule := strings.Repeat("─", r.p.emu.Width())
		paintRows(t, r.p, []string{"⏺ OK", "", rule, "❯\u00a0half a thought", rule, restMode})
		r.rest(idleSetting + 2*time.Minute)
		if !r.p.IsAlive() || r.p.Activity() != StatePendingInput {
			t.Fatalf("alive %v, %v: the words are gone", r.p.IsAlive(), r.p.Activity())
		}
		// They come between the last look and the sleep.
		turnRows(t, r.p, "⏺ OK", restMode)
		r.rest(idleSetting - 20*time.Second)
		r.ui.idleProcesses = func() (*procTree, error) {
			paintRows(t, r.p, []string{"⏺ OK", "", rule, "❯\u00a0half a thought", rule, restMode})
			return parseProcTable(r.procs, time.Now()), nil
		}
		r.rest(time.Minute)
		if !r.p.IsAlive() {
			t.Fatal("words typed at the last moment are gone")
		}
	})
	// Words of any shape, also those the panel's own reading leaves out, for
	// the sleep by idleness and for initech suspend, which shares the park.
	for name, show := range unsentWords {
		t.Run(name, func(t *testing.T) {
			inRestRig(t, func(r *restRig) {
				show(r)
				r.rest(idleSetting + 2*time.Minute)
				if !r.p.IsAlive() {
					t.Fatal("the words are gone")
				}
				if r.p.Activity() == StateIdle {
					r.staysAwake(awakeDraft)
				}
				err := r.ui.suspendAgent("eng4")
				if err == nil || !r.p.IsAlive() || err.Error() != "eng4 cannot be suspended (holding unsent text in its input box)" {
					t.Errorf("initech suspend: %v, alive %v", err, r.p.IsAlive())
				}
			})
		})
	}
	// A low pane cuts the lower edge off a scrolled box, so there is no whole
	// frame. The state is still the idle one of the last tick: only the park's
	// own look at the box can see the words.
	t.Run("a scrolled box without its lower edge", func(t *testing.T) {
		inRestRig(t, func(r *restRig) {
			r.rest(20 * time.Second)
			if r.p.Activity() != StateIdle {
				t.Fatalf("not idle before the look: %v", r.p.Activity())
			}
			rows := w6Rows(t, "haiku326_scrolled_open_w55h6.txt")
			r.p.emu.Resize(55, 6)
			paintRows(t, r.p, rows)
			err := r.ui.suspendAgent("eng4")
			if err == nil || !r.p.IsAlive() || err.Error() != "eng4 cannot be suspended (holding unsent text in its input box)" {
				t.Errorf("initech suspend: %v, alive %v", err, r.p.IsAlive())
			}
		})
	})
}

var unsentWords = map[string]func(*restRig){
	"a numbered list":    func(r *restRig) { r.box("❯\u00a01. fix the gate", "  2. then the rest") },
	"a blank first line": func(r *restRig) { r.box("❯\u00a0", "  look at the build") },
	"plain words":        func(r *restRig) { r.box("❯\u00a0half a thought") },
	"a scrolled box": func(r *restRig) {
		raw, err := os.ReadFile("testdata/haiku346_scrolled_box_w48.txt")
		if err != nil {
			r.t.Fatal(err)
		}
		rows := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		r.p.emu.Resize(48, max(24, len(rows)))
		paintRows(r.t, r.p, rows)
		r.p.lastOutputTime = time.Now()
	},
	"Codex": func(r *restRig) { r.codex("local-codex-0170-draft") },
}

// box draws Claude's input box with these rows in it.
func (r *restRig) box(rows ...string) {
	r.t.Helper()
	rule := strings.Repeat("─", r.p.emu.Width())
	paintRows(r.t, r.p, append(append([]string{"⏺ OK", "", rule}, rows...), rule, restMode))
	r.p.lastOutputTime = time.Now()
}

// A shell behind Codex settles it: no process is started every round to ask
// for its conversation, and other Codex agents still get their turn.
func TestIdleSleep_AShellBehindCodexAsksNoMore(t *testing.T) {
	inRestRig(t, func(r *restRig) {
		r.codex("local-codex-0170-idle")
		asked := map[string]int{}
		r.ui.codexLookup = func(_ context.Context, cfg PaneConfig, _ string) (string, error) {
			asked[cfg.Name]++
			return "thread-1", nil
		}
		r.procs += "302 300 01:00:00 zsh\n"
		first := r.p
		add := func(name string, pid int, procs string) *Pane {
			p := turnPane(t, name)
			p.safeGo, p.startedAt = first.safeGo, time.Now()
			p.cfg = first.cfg
			p.cfg.Name, p.cfg.Dir = name, t.TempDir()
			r.p = p
			lookup := r.ui.codexLookup
			r.codex("local-codex-0170-idle")
			r.ui.codexLookup, p.pid = lookup, pid
			p.cfg.Name = name
			r.procs += procs
			r.ui.panes = append(r.ui.panes, p)
			return p
		}
		add("eng5", 400, "400 1 02:00:00 codex\n401 400 01:00:00 zsh\n")
		third := add("eng6", 500, "500 1 02:00:00 codex\n")
		r.p = first
		r.rest(2*idleSetting + time.Minute)
		if asked["eng4"]+asked["eng5"] != 0 || asked["eng6"] != 1 {
			t.Errorf("lookups %v, want one, for eng6", asked)
		}
		if !third.IsSuspended() || !first.IsAlive() {
			t.Errorf("eng6 asleep %v, eng4 alive %v", third.IsSuspended(), first.IsAlive())
		}
	})
}

// Codex starts to work between the last look and the sleep: that is work, not
// a screen nobody can read.
func TestIdleSleep_CodexStartsAtTheLastMoment(t *testing.T) {
	inRestRig(t, func(r *restRig) {
		r.codex("local-codex-0170-idle")
		r.ui.idleProcesses = func() (*procTree, error) {
			rows := strings.Split(strings.TrimRight(agentCapture(t, "local-codex-0170-bgterm-working-low-quota"), "\n"), "\n")
			paintRows(t, r.p, rows)
			return parseProcTable(r.procs, time.Now()), nil
		}
		for r.p.Activity() != StateRunning || time.Since(r.p.startedAt) < idleSetting {
			r.rest(time.Second)
			if time.Since(r.p.startedAt) > 2*idleSetting {
				t.Fatal("the last moment never came")
			}
			if !r.p.IsAlive() {
				t.Fatal("put to sleep at work")
			}
		}
		for len(r.ui.agentEvents) > 0 {
			if ev := <-r.ui.agentEvents; ev.Type == EventAgentStaysAwake {
				t.Errorf("a working agent was given a reason: %q", ev.Detail)
			}
		}
	})
}

// Bytes read and not drawn yet can be a new turn.
func TestIdleSleep_OutputNotDrawnYetWaits(t *testing.T) {
	inRestRig(t, func(r *restRig) {
		r.p.outputPending.Store(true)
		r.rest(idleSetting + time.Minute)
		if !r.p.IsAlive() {
			t.Fatal("put to sleep under output nobody has seen")
		}
		r.p.outputPending.Store(false)
		r.rest(20 * time.Second)
		r.sleeps()
	})
}

// d. A question to a person.
func TestIdleSleep_AnOpenQuestionKeepsItAwake(t *testing.T) {
	inRestRig(t, func(r *restRig) {
		r.p.SetWaitingInputTier("Which one?", WaitingTierChime)
		r.rest(idleSetting + 2*time.Minute)
		if !r.p.IsAlive() || r.p.Activity() != StateWaitingInput {
			t.Fatalf("alive %v, %v: the question is gone", r.p.IsAlive(), r.p.Activity())
		}
	})
	inRestRig(t, func(r *restRig) {
		r.codex("local-codex-0170-approval")
		r.rest(idleSetting + 2*time.Minute)
		if !r.p.IsAlive() {
			t.Fatal("Codex's question is gone")
		}
	})
}

// e. Protected, and super protected or not. A pin in Live protects nothing.
func TestIdleSleep_AProtectedAgentNeverSleeps(t *testing.T) {
	protect := func(r *restRig) {
		// In the store alone, as for an agent added while the window runs.
		if err := r.ui.setProtected("eng4", true); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		do  func(*restRig)
		why string
	}{
		"protected": {protect, awakeProtected},
		"super":     {func(r *restRig) { r.p.name = superPaneName }, awakeSuper},
	} {
		t.Run(name, func(t *testing.T) {
			inRestRig(t, func(r *restRig) {
				c.do(r)
				r.rest(4 * idleSetting)
				r.staysAwake(c.why)
			})
		})
	}
	t.Run("pinned in Live only", func(t *testing.T) {
		inRestRig(t, func(r *restRig) {
			if err := r.ui.setLiveSlot("eng4", 1, true); err != nil {
				t.Fatal(err)
			}
			r.rest(idleSetting + time.Minute)
			r.sleeps()
		})
	})
}

// f. Woken again soon after it fell asleep, an agent waits twice as long the
// next time, and never longer than four times.
func TestIdleSleep_AWokenAgentIsNotPutBackAtOnce(t *testing.T) {
	inRestRig(t, func(r *restRig) {
		wake := func() {
			t.Helper()
			np := turnPane(t, "eng4")
			np.emu.Resize(100, 24)
			np.jsonlDir, np.cfg, np.pid, np.safeGo = r.p.jsonlDir, r.p.cfg, 100, r.p.safeGo
			np.startedAt = time.Now()
			r.p, r.log = np, &journalTail{}
			r.ui.panes[0] = np
			np.journalTick(r.log)
			turnRows(t, np, "⏺ OK", restMode)
		}
		for i, times := range []time.Duration{1, 2, 4, 4} {
			r.rest(times*idleSetting - 15*time.Second)
			if r.p.IsSuspended() {
				t.Fatalf("sleep %d came before %d times the set time", i+1, times)
			}
			if times > 1 && !strings.HasPrefix(r.reason(), "woken again soon, waits until ") {
				t.Errorf("sleep %d: reason %q", i+1, r.reason())
			}
			r.rest(45 * time.Second)
			r.sleeps()
			time.Sleep(time.Minute)
			wake()
		}
		// Left alone for longer than the set time, it starts afresh.
		r.rest(4*idleSetting + 45*time.Second)
		r.sleeps()
		time.Sleep(2 * idleSetting)
		wake()
		r.rest(idleSetting + 45*time.Second)
		r.sleeps()
	})
}

// g. Another engine is judged by its own screen, and one initech cannot bring
// back stays awake.
func TestIdleSleep_AnotherEngineIsNotJudgedIdleWrongly(t *testing.T) {
	for name, c := range map[string]struct {
		do  func(*restRig)
		why string // "-": it is not even idle
	}{
		"Codex at work": {func(r *restRig) { r.codex("local-codex-0170-bgterm-working-low-quota") }, "-"},
		// Silence alone reads idle in the panel; it does not end a process.
		"Codex, a screen nobody knows": {func(r *restRig) {
			r.codex("local-codex-0170-idle")
			paintRows(t, r.p, []string{"Codex says something new", "without its box"})
		}, awakeFooter},
		// Its row of terminals would stand just above what this pane shows.
		"Codex in a low pane": {func(r *restRig) {
			r.codex("local-codex-0170-idle")
			rows := strings.Split(strings.TrimRight(agentCapture(r.t, "local-codex-0170-idle"), "\n"), "\n")
			for i, row := range rows {
				if strings.HasPrefix(row, "›") {
					rows = rows[i-2:]
					break
				}
			}
			r.p.emu.Resize(130, len(rows))
			paintRows(r.t, r.p, rows)
			if !codexReader.read(rows).free() {
				r.t.Fatal("the low pane does not show a free box")
			}
		}, awakeFooter},
		// A working line cut before its time keeps the state it had: idle.
		"Codex, its working line cut": {func(r *restRig) {
			r.codex("local-codex-0170-idle")
			r.rest(20 * time.Second)
			cut := strings.Replace(agentCapture(r.t, "local-codex-0170-idle"), "› Ask Codex", "• Waiting for background terminal…\n\n› Ask Codex", 1)
			rows := strings.Split(strings.TrimRight(cut, "\n"), "\n")
			if f := codexReader.read(rows); !f.codexCut || len(f.transcript) < codexRowsAbove {
				r.t.Fatal("the line is not read as cut")
			}
			paintRows(r.t, r.p, rows)
		}, awakeFooter},
		"Codex, its conversation not found": {func(r *restRig) {
			r.codex("local-codex-0170-idle")
			r.ui.codexLookup = func(context.Context, PaneConfig, string) (string, error) { return "", nil }
		}, awakeComesBackNew},
		"Codex behind a wrapper": {func(r *restRig) {
			r.codex("local-codex-0170-idle")
			r.p.cfg.Command = []string{"run-codex"}
		}, awakeComesBackNew},
		"Grok": {func(r *restRig) {
			r.p.agentType, r.p.cfg.AgentType = config.AgentTypeGeneric, config.AgentTypeGeneric
			r.p.cfg.Command = []string{"grok"}
			r.shows("local-grok-w100-idle")
		}, "initech cannot put grok to sleep"},
		"OpenCode": {func(r *restRig) {
			r.p.agentType, r.p.cfg.AgentType = config.AgentTypeOpenCode, config.AgentTypeOpenCode
		}, "initech cannot put opencode to sleep"},
	} {
		t.Run(name, func(t *testing.T) {
			inRestRig(t, func(r *restRig) {
				c.do(r)
				r.rest(idleSetting + 2*time.Minute)
				if c.why == "-" {
					if !r.p.IsAlive() || r.p.Activity() == StateIdle {
						t.Fatalf("alive %v, %v", r.p.IsAlive(), r.p.Activity())
					}
					return
				}
				r.staysAwake(c.why)
			})
		})
	}
}

// One row for each remaining reason.
func TestIdleSleep_EveryOtherReason(t *testing.T) {
	timers := func(dir, body string) {
		if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".claude", "scheduled_tasks.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		do  func(*restRig)
		why string
	}{
		"in focus":        {func(r *restRig) { r.ui.layoutState.Focused = "eng4" }, awakeFocus},
		"do-not-disturb":  {func(r *restRig) { r.p.dnd, r.p.dndUntilOff = true, true }, awakeDND},
		"mail in its box": {func(r *restRig) { r.p.boxStands.Store(true) }, awakeMail},
		"after a resize": {func(r *restRig) {
			// The width is the one of this read: at the old one the line,
			// whole at 100 columns, would count as cut.
			turnRows(r.t, r.p, "⏺ OK", "  ⏵⏵ bypass permissions on")
			r.ui.idleProcesses = func() (*procTree, error) {
				r.p.mu.Lock()
				r.p.lastEmuCols = 28
				r.p.mu.Unlock()
				return parseProcTable(r.procs, time.Now()), nil
			}
		}, claudeIsFine},
		"a send is typing":  {func(r *restRig) { r.p.sendMu.Lock() }, awakeMail},
		"a cron":            {func(r *restRig) { r.says(cronCall, cronMade, finishedReply) }, awakeTimer},
		"a cron, unread":    {func(r *restRig) { r.says(cronCall, finishedReply) }, awakeTimersUnread},
		"a durable timer":   {func(r *restRig) { timers(r.p.cfg.Dir, `{"tasks":[{"id":"a"}]}`) }, awakeTimer},
		"a broken file":     {func(r *restRig) { timers(r.p.cfg.Dir, `{"tasks`) }, awakeTimersUnread},
		"no durable timers": {func(r *restRig) { timers(r.p.cfg.Dir, `{"tasks":[]}`) }, claudeIsFine},
		"no conversation":   {func(r *restRig) { r.p.jobs.known = false }, awakeConversation},
		"an unknown word in the footer": {func(r *restRig) {
			turnRows(r.t, r.p, "⏺ OK", "  ⏵⏵ bypass permissions on · 3 helpers")
		}, awakeFooter},
		"a new word in the footer": {func(r *restRig) {
			turnRows(r.t, r.p, "⏺ OK", "  ⏵⏵ bypass permissions on · helpers running")
		}, awakeFooter},
		"no process list":              {func(r *restRig) { r.lost = true }, awakeProcesses},
		"no claude in the list":        {func(r *restRig) { r.procs = "100 1 02:00:00 node\n" }, awakeProcesses},
		"an MCP server":                {func(r *restRig) { r.procs += "101 100 01:00:00 sh\n" }, claudeIsFine},
		"a command without --continue": {func(r *restRig) { r.p.cfg.Command = []string{"claude"} }, awakeComesBackNew},
		"a wrapper with --continue": {func(r *restRig) {
			r.p.cfg.Command = []string{"env", "A=1", "claude", "--continue"}
		}, claudeIsFine},
	} {
		t.Run(name, func(t *testing.T) {
			inRestRig(t, func(r *restRig) {
				c.do(r)
				r.rest(idleSetting + 2*time.Minute)
				if c.why == claudeIsFine {
					r.sleeps()
					return
				}
				r.staysAwake(c.why)
			})
		})
	}
}

// Why an agent stays awake goes to the log and shows no notification; that one
// was put to sleep does.
func TestIdleSleep_OnlyTheSleepItselfIsANotification(t *testing.T) {
	ui := newTestTUI(testPane("eng4"))
	ui.handleAgentEvent(AgentEvent{Type: EventAgentStaysAwake, Pane: "eng4", Detail: "eng4 stays awake past 10m idle: in focus"})
	if len(ui.notifications) != 0 || !ui.panes[0].(*Pane).lastEventTime.IsZero() {
		t.Errorf("%d notifications, last event %v", len(ui.notifications), ui.panes[0].(*Pane).lastEventTime)
	}
	ui.handleAgentEvent(AgentEvent{Type: EventAgentSuspended, Pane: "eng4", Detail: "eng4 put to sleep: idle for 10m"})
	if len(ui.notifications) != 1 {
		t.Errorf("%d notifications for the sleep, want 1", len(ui.notifications))
	}
}

// Facts nobody read keep every engine awake.
func TestIdleSleep_NothingReadIsNotAYes(t *testing.T) {
	for _, engine := range []string{EngineClaude, EngineCodex, EngineGrok, EngineAgy, EngineOpenCode, ""} {
		if why := (idleFacts{engine: engine}).staysAwake(); why == "" {
			t.Errorf("%q sleeps on no fact at all", engine)
		}
	}
}

// A break of two seconds is forgiven only when nothing happened in it.
func TestIdleSleep_AShortBreak(t *testing.T) {
	for name, c := range map[string]struct {
		length time.Duration
		in     func(*restRig)
		anew   bool
	}{
		"one unread screen":   {2 * time.Second, func(*restRig) {}, false},
		"four seconds":        {4 * time.Second, func(*restRig) {}, true},
		"with a new record":   {2 * time.Second, func(r *restRig) { r.says(nextQuestion, finishedReply) }, true},
		"with a message":      {2 * time.Second, func(r *restRig) { r.p.lastMessageReceived = time.Now() }, true},
		"with a key":          {2 * time.Second, func(r *restRig) { r.p.noteTyping() }, true},
		"do-not-disturb ends": {0, func(r *restRig) { r.p.dnd = true; r.p.noteRest(time.Now()); r.p.dnd = false }, true},
	} {
		t.Run(name, func(t *testing.T) {
			inRestRig(t, func(r *restRig) {
				r.rest(5 * time.Minute)
				c.in(r)
				if c.length > 0 {
					turnRows(t, r.p, "✻ Thinking…", restMode)
					r.rest(c.length)
					turnRows(t, r.p, "⏺ OK", restMode)
				}
				r.rest(idleSetting - 5*time.Minute + 20*time.Second)
				if r.p.IsSuspended() == c.anew {
					t.Errorf("suspended %v, want the clock anew: %v", r.p.IsSuspended(), c.anew)
				}
				r.rest(6 * time.Minute)
				r.sleeps()
			})
		})
	}
}

// The pane is replaced between the slow look and the sleep.
func TestIdleSleep_AReplacedPaneIsNotPutToSleep(t *testing.T) {
	inRestRig(t, func(r *restRig) {
		// It looks exactly as rested, so only being another pane speaks for it.
		other := turnPane(t, "eng4")
		other.emu.Resize(100, 24)
		other.jsonlDir, other.cfg, other.pid, other.safeGo = r.p.jsonlDir, r.p.cfg, r.p.pid, r.p.safeGo
		other.startedAt = r.p.startedAt
		other.journalTick(&journalTail{})
		turnRows(t, other, "⏺ OK", restMode)
		r.ui.idleProcesses = func() (*procTree, error) {
			other.mu.Lock()
			other.activity, other.activitySince, other.rest = StateIdle, r.p.activitySince, r.p.rest
			other.journalReads, other.lastEmuCols = r.p.journalReads, r.p.lastEmuCols
			other.mu.Unlock()
			r.ui.panes[0] = other
			return parseProcTable(r.procs, time.Now()), nil
		}
		// Stop in the very round of the swap: in a later one the new pane is
		// looked at for itself, and may sleep.
		for r.ui.panes[0] == PaneView(r.p) {
			r.rest(time.Second)
			if time.Since(r.p.startedAt) > 2*idleSetting {
				t.Fatal("no round came to the slow look")
			}
		}
		if r.p.IsSuspended() || other.IsSuspended() || !other.IsAlive() {
			t.Error("a pane nobody looked at was put to sleep")
		}
	})
}

// The reason goes to the log once, and again when it changes.
func TestIdleSleep_ReasonIsSaidOnceUntilItChanges(t *testing.T) {
	inRestRig(t, func(r *restRig) {
		r.ui.layoutState.Focused = "eng4"
		r.rest(idleSetting + 5*time.Minute)
		r.ui.layoutState.Focused = ""
		r.p.dnd, r.p.dndUntilOff = true, true
		r.rest(time.Minute)
		close(r.ui.agentEvents)
		var said []string
		for ev := range r.ui.agentEvents {
			said = append(said, ev.Detail)
		}
		want := "eng4 stays awake past 10m idle: in focus|eng4 stays awake past 10m idle: in do-not-disturb"
		if got := strings.Join(said, "|"); got != want {
			t.Errorf("said %q, want %q", got, want)
		}
	})
}
