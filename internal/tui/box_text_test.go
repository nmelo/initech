package tui

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// boxSeat is a made-up agent with an input box, for each engine in the shape
// its real screen has. It remembers every turn it was given, so a test counts
// deliveries in the agent's own conversation and not in initech's words.
type boxSeat struct {
	p      *Pane
	f      *pkinFake
	family string
	events chan AgentEvent

	mu      sync.Mutex
	box     string
	turns   []string
	folds   bool          // a paste shows as the engine's label
	label   string        // the label instead of the right one
	late    time.Duration // how long after the paste the box shows it
	extra   string        // stands in the box behind the paste
	ignores int           // Enters the agent ignores, from the first
	working bool          // a turn runs
	head    string        // Codex: the row above the box in place of its timer
	asking  bool          // agy: the mode that asks before it acts
	silent  bool          // draws nothing of its own, like an idle Grok
	frozen  bool          // takes bytes and acts on none until it wakes
	pending int           // Enters a frozen agent has taken
	over    []string      // a Codex question over the box
	inFold  string        // what the label stands for
	read    int           // how much of the input take has used
	odd     bool          // Claude: a box drawn in a way initech does not know
	stash   string        // Claude: the draft Ctrl+S put away, back after the next turn
	noFile  bool          // Claude: what goes in is written to no conversation file
	only    string        // all that is drawn so far
}

func newBoxSeat(t *testing.T, family string) *boxSeat {
	t.Helper()
	s := &boxSeat{family: family}
	agent := map[string]string{"codex": "codex", "agy": "generic", "grok": "generic", "claude": "claude-code"}[family]
	_, s.p, s.f = agentCaptureRig(t, agent, "")
	if family == "claude" {
		s.p.noBracketedPaste = false
		s.f.key = func(b string) {
			if s.mu.Lock(); b == "\x13" && s.box != "" {
				s.stash, s.box = s.box, ""
			}
			s.mu.Unlock()
			s.f.paint(s.screen())
		}
	}
	if family == "grok" {
		s.p.cfg.Command = []string{"/opt/bin/grok"}
	}
	s.events = make(chan AgentEvent, 64)
	s.p.eventCh = s.events
	s.f.pasted = func() {
		s.f.shows = s.screen()
		s.mu.Lock()
		late := s.late
		s.mu.Unlock()
		if late == 0 {
			s.take()
			s.f.shows = s.screen()
			return
		}
		s.f.inFlight.Add(1)
		go func() {
			defer s.f.inFlight.Done()
			time.Sleep(late)
			s.take()
			s.draw()
		}()
	}
	s.f.takes = func(n int) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.frozen {
			s.pending++
			return false
		}
		if n <= s.ignores || s.box == "" || len(s.over) > 0 {
			return false
		}
		sent := s.box
		if s.inFold != "" {
			sent = strings.Replace(sent, s.foldLabel(s.inFold), s.inFold, 1)
		}
		s.turns, s.box, s.inFold = append(s.turns, sent), s.stash, ""
		if s.family == "claude" && !s.noFile {
			s.write(JournalEntry{Type: "user", Content: sent, Timestamp: time.Now()})
		}
		s.stash = ""
		s.f.after = s.render()
		return true
	}
	s.draw()
	return s
}

// write puts an entry into the agent's conversation file, as initech reads it.
func (s *boxSeat) write(e JournalEntry) {
	s.p.mu.Lock()
	s.p.journal = append(s.p.journal, e)
	s.p.mu.Unlock()
}

// take puts every whole paste that has arrived since the last call into the
// box. A long text comes to agy as several.
func (s *boxSeat) take() {
	all, _, _ := s.f.stream()
	s.mu.Lock()
	defer s.mu.Unlock()
	took := false
	for {
		rest := all[s.read:]
		i := strings.Index(rest, "\x1b[200~")
		if i < 0 {
			break
		}
		j := strings.Index(rest[i:], "\x1b[201~")
		if j < 0 {
			break
		}
		body := rest[i+6 : i+j]
		s.read += i + j + 6
		if s.folds {
			s.inFold = body
			body = s.foldLabel(body)
		}
		s.box += body
		took = true
	}
	if took {
		s.box += s.extra
	}
}

func (s *boxSeat) foldLabel(body string) string {
	lines := strings.Count(body, "\n") + 1
	switch {
	case s.label != "":
		return s.label
	case s.family == "codex":
		return fmt.Sprintf("[Pasted Content %d chars]", utf8.RuneCountInString(body))
	case s.family == "grok":
		return fmt.Sprintf("[Pasted: %d lines]", lines)
	case s.family == "claude" && lines == 1:
		return "[Pasted text #1]"
	case s.family == "claude": // it counts the breaks
		return fmt.Sprintf("[Pasted text #1 +%d lines]", lines-1)
	}
	return fmt.Sprintf("[Pasted text #1 +%d lines]", lines)
}

func (s *boxSeat) screen() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.render()
}

// wake lets a frozen agent act on what it took meanwhile.
func (s *boxSeat) wake() {
	s.set(func() {
		if s.frozen = false; s.pending > 0 && s.box != "" {
			s.turns, s.box = append(s.turns, s.box), ""
		}
	})
}

func (s *boxSeat) draw() {
	s.p.mu.Lock()
	s.p.lastOutputTime = time.Now()
	s.p.mu.Unlock()
	s.f.paint(s.screen())
	s.p.writes.Add(1)
}

func (s *boxSeat) set(change func()) {
	s.mu.Lock()
	change()
	s.mu.Unlock()
	s.draw()
}

func (s *boxSeat) render() string {
	if s.only != "" {
		return s.only
	}
	var rows []string
	indent := func(text string) string { return strings.ReplaceAll(text, "\n", "\n  ") }
	switch s.family {
	case "codex":
		for _, turn := range s.turns {
			rows = append(rows, "› "+indent(turn), "", "• Done.", "")
		}
		box := s.box
		if box == "" {
			box = codexHint
		}
		if s.working {
			rows = append(rows, "• Working (3s • esc to interrupt)")
		}
		if s.head != "" {
			rows = append(rows, s.head)
		}
		rows = append(rows, s.over...)
		return strings.Join(append(rows, "", "› "+indent(box), "", "  main · 3% used", "  ? for shortcuts"), "\n")
	case "agy":
		rule := strings.Repeat("─", 100)
		for _, turn := range s.turns {
			rows = append(rows, strings.Repeat("─", 60), "> "+indent(turn), "", "  Done.", "")
		}
		foot := "? for shortcuts      auto · Model · high"
		if s.working {
			foot = "esc to cancel      auto · Model · high"
		}
		if s.asking {
			foot = strings.Replace(foot, "auto · ", "", 1)
			if s.box != "" {
				foot = fmt.Sprintf("%100s", "Model · high") // as in the other modes, the hint goes
			}
		}
		return strings.Join(append(rows, rule, "> "+indent(s.box), rule, foot), "\n")
	}
	if s.odd {
		for _, turn := range s.turns {
			rows = append(rows, "• "+indent(turn), "")
		}
		return strings.Join(append(rows, "[ "+indent(s.box)+" ]", "  Model · 5%"), "\n")
	}
	if s.family == "claude" {
		rule := strings.Repeat("─", 100)
		for _, turn := range s.turns {
			rows = append(rows, "> "+indent(turn), "", "⏺ Done.", "")
		}
		return strings.Join(append(rows, "", rule, "❯ "+indent(s.box), rule, "  ⏵⏵ bypass permissions on"), "\n")
	}
	for _, turn := range s.turns {
		rows = append(rows, "  ❯ "+strings.ReplaceAll(turn, "\n", "\n    "), "", "  Done.", "")
	}
	if s.working {
		rows = append(rows, "  ⠼ Waiting for response… 2.3s      [stop]", "")
	}
	rows = append(rows, "", "  ╭"+strings.Repeat("─", 100)+"╮")
	for i, row := range strings.Split(s.box, "\n") {
		prefix := "  "
		if i == 0 {
			prefix = "❯ "
		}
		rows = append(rows, fmt.Sprintf("  │ %s%-97s│", prefix, row))
	}
	return strings.Join(append(rows, "  ╰"+strings.Repeat("─", 80)+" Model · auto-review ─╯", "", "  Shift+Tab:mode"), "\n")
}

func (s *boxSeat) send(text string) SendVerdict {
	return s.p.SendTextVerdictFrom(text, true, sendOrigin{From: "owner"})
}

// ticks runs initech's look at the pane once a second. The agent moves its
// screen now and then, as Codex and agy do, unless it is silent or frozen.
func (s *boxSeat) ticks(d time.Duration) {
	for end := time.Now().Add(d); time.Now().Before(end); {
		time.Sleep(time.Second)
		s.mu.Lock()
		still := s.silent || s.frozen
		s.mu.Unlock()
		if !still {
			s.draw()
		}
		s.p.tendBoxText()
	}
}

// got is how often each text reached the agent.
func (s *boxSeat) got(text string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, turn := range s.turns {
		if turn == text {
			n++
		}
	}
	return n
}

func eachBoxEngine(t *testing.T, test func(t *testing.T, s *boxSeat)) {
	eachSeat(t, []string{"codex", "agy", "grok", "claude"}, test)
}

// eachWaitingEngine is without Claude, which does not wait for a person's draft
// to go, but stashes it, and whose text outlives its pane.
func eachWaitingEngine(t *testing.T, test func(t *testing.T, s *boxSeat)) {
	eachSeat(t, []string{"codex", "agy", "grok"}, test)
}

func eachSeat(t *testing.T, families []string, test func(t *testing.T, s *boxSeat)) {
	for _, family := range families {
		t.Run(family, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) { test(t, newBoxSeat(t, family)) })
		})
	}
}

const boxNote = "Mend the fence behind the shed"

var boxLong = strings.Repeat("Mend the fence behind the shed\n", 11) + "and paint it green"

func TestBoxText_AFoldedMessageGoesInOnce(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.folds = true
		v := s.send(boxLong)
		s.ticks(30 * time.Second)
		if s.got(boxLong) != 1 || s.f.enters.Load() != 1 {
			t.Fatalf("got it %d times with %d Enters; first answer %+v", s.got(boxLong), s.f.enters.Load(), v)
		}
	})
}

// A label does not say whose text it stands for.
func TestBoxText_AFoldThatIsNotProvenOursGetsNoEnter(t *testing.T) {
	for name, prepare := range map[string]func(s *boxSeat){
		"another count": func(s *boxSeat) {
			s.label = map[string]string{"codex": "[Pasted Content 1242 chars]", "agy": "[Pasted text #1 +41 lines]", "grok": "[Pasted: 41 lines]", "claude": "[Pasted text #1 +41 lines]"}[s.family]
		},
		"a word behind it": func(s *boxSeat) { s.extra = " and mine" },
	} {
		t.Run(name, func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.folds = true
				prepare(s)
				s.send(boxLong)
				s.ticks(6 * time.Minute)
				if n := s.f.enters.Load(); n != 0 {
					t.Fatalf("%d Enters on a label that is not proven ours", n)
				}
			})
		})
	}
}

func TestBoxText_AMessageDrawnLateGoesInOnce(t *testing.T) {
	for _, late := range []time.Duration{1500 * time.Millisecond, 3 * time.Second, 4 * time.Minute} {
		t.Run(late.String(), func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				s.late = late
				v := s.send(boxNote)
				// Claude's own wait for its echo is as long as the shortest of these.
				if v.Outcome != DeliveryHeld && !(s.family == "claude" && late <= composerEchoWindow) {
					t.Errorf("answer %+v; initech still means to submit it", v)
				}
				s.ticks(late + 30*time.Second)
				if s.got(boxNote) != 1 || s.f.enters.Load() != 1 {
					t.Fatalf("got it %d times with %d Enters", s.got(boxNote), s.f.enters.Load())
				}
			})
		})
	}
}

// The twin: one more character than ours is somebody else's text.
func TestBoxText_ALateTextThatIsNotExactlyOursGetsNoEnter(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late, s.extra = 3*time.Second, "s"
		s.send(boxNote)
		s.ticks(6 * time.Minute)
		if n := s.f.enters.Load(); n != 0 {
			t.Fatalf("%d Enters on a text with one more character", n)
		}
	})
}

// Two Enters are ignored, the third is taken; each later one comes at least
// ten seconds after the one before.
func TestBoxText_AnIgnoredEnterIsPressedAgainLater(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 2
		s.send(boxNote)
		s.ticks(time.Minute)
		if s.got(boxNote) != 1 || s.f.enters.Load() != 3 {
			t.Fatalf("got it %d times with %d Enters, want once with 3", s.got(boxNote), s.f.enters.Load())
		}
		if gap := s.lastEnterGap(); gap < boxEnterGap {
			t.Fatalf("the last Enter came %v after the one before", gap)
		}
	})
}

func (s *boxSeat) lastEnterGap() time.Duration {
	at := s.enterTimes()
	return at[len(at)-1].Sub(at[len(at)-2])
}

func (s *boxSeat) enterTimes() []time.Time {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	var at []time.Time
	for _, w := range s.f.writes {
		if strings.ContainsAny(outsidePaste(w.b), "\r") {
			at = append(at, w.at)
		}
	}
	return at
}

func TestBoxText_ThreeEntersAreTheMost(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 99
		s.send(boxNote)
		s.ticks(6 * time.Minute)
		if n := s.f.enters.Load(); n != 3 {
			t.Fatalf("%d Enters, want 3", n)
		}
		if b := s.p.boxText; b == nil || !b.left {
			t.Fatal("the text still stands in the box and nobody knows whose it is")
		}
	})
}

func TestBoxText_APersonsKeyEndsIt(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late = 3 * time.Second
		s.send(boxNote)
		s.p.noteOperatorKey()
		s.ticks(time.Minute)
		if n := s.f.enters.Load(); n != 0 || s.p.boxText != nil {
			t.Fatalf("%d Enters after a person's key, record %v", n, s.p.boxText)
		}
	})
}

func TestBoxText_ADialogAfterThePasteGetsNoEnter(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.late = 3 * time.Second
		s.send(boxNote)
		s.set(func() { s.over = goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick) })
		s.ticks(2 * time.Minute)
		if n := s.f.enters.Load(); n != 0 {
			t.Fatalf("%d Enters answered the question", n)
		}
		s.set(func() { s.over = nil })
		s.ticks(30 * time.Second)
		if s.got(boxNote) != 1 || s.f.enters.Load() != 1 {
			t.Fatalf("after it closed: got it %d times with %d Enters", s.got(boxNote), s.f.enters.Load())
		}
	})
}

// An agent can put a text back into its box after an error or a stop. It had
// it once; initech presses nothing.
func TestBoxText_ATextPutBackAfterItsTurnGetsNoEnter(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.send(boxNote)
		s.set(func() { s.box = boxNote })
		s.ticks(time.Minute)
		if n := s.f.enters.Load(); n != 1 {
			t.Fatalf("%d Enters, want the first alone", n)
		}
	})
}

func TestBoxText_TheNextMessageWaitsBehindIt(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late = 3 * time.Second
		s.send(boxNote)
		v := s.send("Then feed the hens")
		if v.Outcome != DeliveryHeld || !strings.Contains(v.Reason, "unsent message from owner") {
			t.Errorf("the second answer %+v does not say whose text it waits for", v)
		}
		s.ticks(5 * time.Second)
		s.set(func() { s.late = 0 })
		s.ticks(30 * time.Second)
		s.mu.Lock()
		defer s.mu.Unlock()
		if got := strings.Join(s.turns, "|"); got != boxNote+"|Then feed the hens" {
			t.Fatalf("the agent got %q", got)
		}
	})
}

func TestBoxText_NeverSeenEndsWithNoEnter(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late = time.Hour
		s.f.pasted = func() { s.f.shows = s.screen() }
		s.send(boxNote)
		s.ticks(6 * time.Minute)
		if s.f.enters.Load() != 0 || s.p.boxText != nil {
			t.Fatalf("%d Enters, record %v", s.f.enters.Load(), s.p.boxText)
		}
	})
}

// An interrupt changes what the box and the agent hold: initech is out.
func TestBoxText_AnInterruptEndsIt(t *testing.T) {
	for name, interrupt := range map[string]func(t *testing.T, p *Pane) bool{
		"in this window": func(t *testing.T, p *Pane) bool {
			app := &TUI{panes: []PaneView{p}}
			return i35wIPC(t, func(c net.Conn) {
				app.handleIPCInterrupt(c, IPCRequest{Action: "interrupt", Target: p.name})
			}).OK
		},
		"in the daemon": func(_ *testing.T, p *Pane) bool {
			d := &Daemon{panes: []*Pane{p}}
			return d.interruptPane(ControlCmd{Target: p.name}).OK
		},
	} {
		t.Run(name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				s := newBoxSeat(t, "codex")
				s.late = 3 * time.Second
				v := s.send(boxNote)
				if !interrupt(t, s.p) {
					t.Fatal("the interrupt was refused")
				}
				s.ticks(time.Minute)
				if n := s.f.enters.Load(); n != 0 || s.p.boxText != nil {
					t.Fatalf("%d Enters after an interrupt, record %v", n, s.p.boxText)
				}
				if state, why := s.end(v); state != ReceiptUnconfirmed || !strings.Contains(why, "was interrupted") {
					t.Fatalf("ended %s %q", state, why)
				}
			})
		})
	}
}

// Two reads in a row decide: one look can fall into a repaint.
func TestBoxText_OneLookDecidesNothing(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late = 2 * time.Second
		s.send(boxNote)
		time.Sleep(3 * time.Second)
		s.p.tendBoxText()
		if n := s.f.enters.Load(); n != 0 {
			t.Fatalf("%d Enters after one look", n)
		}
		s.set(func() { s.box = "" })
		s.p.tendBoxText()
		if s.p.boxText == nil {
			t.Fatal("one empty look ended the record")
		}
		s.set(func() { s.box = boxNote })
		s.p.tendBoxText()
		s.p.tendBoxText() // the same instant is the same look
		if n := s.f.enters.Load(); n != 0 {
			t.Fatalf("%d Enters after one look behind an empty one", n)
		}
		s.ticks(5 * time.Second)
		if s.got(boxNote) != 1 || s.f.enters.Load() != 1 {
			t.Fatalf("got it %d times with %d Enters", s.got(boxNote), s.f.enters.Load())
		}
	})
}

// A dialog has its own, longer wait, and the box's wait starts again after it.
func TestBoxText_ALongDialogDoesNotEatTheWait(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.late = 3 * time.Second
		s.send(boxNote)
		s.set(func() { s.over = goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick) })
		s.ticks(emptyBoxHoldBound + 2*time.Minute)
		if s.p.boxText == nil {
			t.Fatal("the record ended while the question was up")
		}
		s.set(func() { s.over, s.box = nil, "" })
		s.ticks(time.Minute)
		s.set(func() { s.box = boxNote })
		s.ticks(10 * time.Second)
		if s.got(boxNote) != 1 || s.f.enters.Load() != 1 {
			t.Fatalf("got it %d times with %d Enters", s.got(boxNote), s.f.enters.Load())
		}
	})
}

// The turn shows late, and the same text stands in the box again. The agent may
// have had it, so no Enter follows; but what stands in the box is not in, so its
// sender hears that after the wait. Once the box is empty it did go in.
func TestBoxText_ALateTurnEndsIt(t *testing.T) {
	for _, family := range []string{"codex", "agy", "claude"} { // Grok's reader has no turns
		for _, clears := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, the box clears %v", family, clears), func(t *testing.T) {
				sendBubble(t, func(t *testing.T) {
					s := newBoxSeat(t, family)
					s.ignores = 99
					v := s.send(boxNote)
					before := s.f.enters.Load()
					s.set(func() { s.turns = append(s.turns, boxNote) })
					s.ticks(time.Minute)
					if n := s.f.enters.Load(); n != before || s.p.boxText == nil {
						t.Fatalf("%d more Enters behind a turn that is up, record %v", n-before, s.p.boxText)
					}
					want, told := ReceiptTyped, 0
					if clears {
						s.set(func() { s.box = "" })
					} else {
						want, told = ReceiptUnconfirmed, 1 // "not submitted: your text is in ..."
					}
					s.ticks(5 * time.Minute)
					if state, why := s.end(v); state != want || clears == strings.Contains(why, "not submitted: your text is in") || len(s.told()) != told || s.f.enters.Load() != before {
						t.Fatalf("ended as %s %q, want %s", state, why, want)
					}
				})
			})
		}
	}
}

// A label stands for our text only in a box that was read empty before.
// On Claude the label itself has to be new (TestUnknownRetry_TheCapturedShapes).
func TestBoxText_ALabelNeedsAnEmptyBoxBefore(t *testing.T) {
	eachWaitingEngine(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.box = s.foldLabel(boxLong) })
		f := s.p.readAgentFrame()
		for draft, want := range map[string]bool{"": true, "a person's words": false} {
			b := s.p.newBoxText(boxLong, agentFrame{box: true, draft: draft}, s.p.operatorKeys.Load())
			if got := b.holds(s.p, f); got != want {
				t.Errorf("before %q: ours=%v, want %v", draft, got, want)
			}
		}
		b := s.p.newBoxText(boxLong, agentFrame{}, s.p.operatorKeys.Load())
		if b.holds(s.p, f) {
			t.Error("the box was not read before, and the label counts as ours")
		}
	})
}

// The same words sent before are no proof for the new message.
func TestBoxText_AnOldTurnWithTheSameWordsDoesNotEndIt(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.turns = []string{boxNote} })
		s.late = 3 * time.Second
		s.send(boxNote)
		s.ticks(30 * time.Second)
		if s.got(boxNote) != 2 || s.f.enters.Load() != 1 {
			t.Fatalf("got it %d times with %d Enters, want the new one too", s.got(boxNote), s.f.enters.Load())
		}
	})
}

// During a Grok turn an emptied box cannot tell a queued text from a
// submitted one, so its Enter waits for the turn to end.
func TestBoxText_AWorkingGrokGetsNoEnter(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "grok")
		s.late = 2 * time.Second
		s.send(boxNote)
		s.set(func() { s.working = true })
		s.ticks(time.Minute)
		if n := s.f.enters.Load(); n != 0 {
			t.Fatalf("%d Enters into a working Grok", n)
		}
		s.set(func() { s.working = false })
		s.ticks(5 * time.Second)
		if s.got(boxNote) != 1 {
			t.Fatal("not submitted after the turn")
		}
	})
}

// end is the state and the reason the send's receipt ended with.
func (s *boxSeat) end(v SendVerdict) (state, why string) {
	_, id := SplitReceipt(v.Reason)
	r := s.p.book().state("", id)
	return r.State, r.Why
}

// "Send it again" is safe only when the box is read empty.
func TestBoxText_ATextThatCannotBeProvenIsNotCalledMissing(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.folds, s.extra = true, " #2"
		v := s.send(boxLong)
		s.ticks(6 * time.Minute)
		state, why := s.end(v)
		if state != ReceiptDropped || strings.Contains(why, "send it again;") || strings.Contains(why, "never showed") ||
			!strings.Contains(why, "cannot prove is yours; peek before you send it again") || s.f.enters.Load() != 0 {
			t.Fatalf("ended %s %q with %d Enters", state, why, s.f.enters.Load())
		}
	})
}

func TestBoxText_AnEmptyBoxIsSafeToSendAgain(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.f.pasted = func() { s.f.shows = s.screen() }
		v := s.send(boxNote)
		s.ticks(6 * time.Minute)
		if state, why := s.end(v); state != ReceiptDropped || !strings.Contains(why, "never showed") || !strings.Contains(why, "send it again") {
			t.Fatalf("ended %s %q", state, why)
		}
	})
}

// An older turn with the same words scrolls into view before ours is drawn.
func TestBoxText_AnOldTurnIsNoProofBeforeAnyEnter(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late = 20 * time.Second
		s.send(boxNote)
		s.ticks(3 * time.Second)
		s.set(func() { s.turns = []string{boxNote} })
		s.ticks(time.Minute)
		if s.got(boxNote) != 2 || s.f.enters.Load() != 1 {
			t.Fatalf("the agent has it %d times, want the old one and ours; %d Enters", s.got(boxNote), s.f.enters.Load())
		}
	})
}

// Seen in the box, no Enter, and a dialog that outlasts the wait: it is not
// submitted, and its sender may still press the key.
func TestBoxText_LeftBehindADialogItStaysTheSenders(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		s.late = 1500 * time.Millisecond
		v := s.send(boxNote)
		time.Sleep(time.Second)
		s.p.tendBoxText()
		s.set(func() { s.over = goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick) })
		s.ticks(11 * time.Minute)
		if state, why := s.end(v); state != ReceiptUnconfirmed || !strings.HasPrefix(why, "not submitted") {
			t.Fatalf("ended %s %q", state, why)
		}
		s.set(func() { s.over = nil })
		s.ticks(time.Minute)
		if s.f.enters.Load() != 0 || s.p.boxText == nil {
			t.Fatalf("%d automatic Enters after the end, record %v", s.f.enters.Load(), s.p.boxText)
		}
		app := &TUI{panes: []PaneView{s.p}, keystrokeIdentify: keyCaller("owner")}
		if r := keyCall(t, app, IPCRequest{Target: s.p.name, Keys: []string{"enter"}}); !r.OK {
			t.Fatalf("the sender's key: %+v", r)
		}
		s.ticks(5 * time.Second)
		if s.got(boxNote) != 1 {
			t.Fatal("the sender's key did not submit it")
		}
	})
}

// One torn frame looked at by a send and a drain at once is one read.
func TestBoxText_ATornFrameSeenTwiceAtOnceEndsNothing(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.ignores = 3
		s.send(boxNote)
		s.ticks(2 * time.Second)
		s.set(func() { s.box = "" })
		s.p.tendBoxText()
		s.p.tendBoxText()
		s.set(func() { s.box = boxNote })
		if s.p.boxText == nil {
			t.Fatal("one torn frame ended the record with the text in the box")
		}
	})
}

// An agent that stops reading takes the rest of the paste when it wakes. The
// text then stands in the box and must still go in.
func TestBoxText_APasteStuckInAFrozenAgentGoesInOnce(t *testing.T) {
	for _, frozen := range []time.Duration{5 * time.Second, 7 * time.Minute} {
		t.Run(frozen.String(), func(t *testing.T) {
			eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
				var once sync.Once
				s.f.stall = func(string) { once.Do(func() { time.Sleep(frozen) }) }
				body := strings.Repeat("x", 5000) // more than the agent takes in one read
				s.folds = s.family != "agy"       // agy gets it in pieces that show as text
				v := s.send(body)
				if v.Outcome != DeliveryHeld {
					t.Errorf("answer %+v", v)
				}
				s.ticks(frozen + time.Minute)
				if s.got(body) != 1 || s.f.enters.Load() != 1 {
					t.Fatalf("got it %d times with %d Enters", s.got(body), s.f.enters.Load())
				}
			})
		})
	}
}

// An Enter whose write is stuck may still be read: it counts.
func TestBoxText_AStuckEnterCountsAsPressed(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		var once sync.Once
		s.f.stall = func(b string) {
			if strings.Contains(b, "\x1b[201~") {
				once.Do(func() { time.Sleep(4 * time.Second) })
			}
		}
		s.ignores = 99
		s.send(boxNote)
		s.ticks(6 * time.Minute)
		if n := s.f.enters.Load(); n != 3 {
			t.Fatalf("%d Enters, want 3", n)
		}
		// Claude gets its second Enter within the send's own second.
		if gap := s.firstEnterGap(); gap < boxEnterGap && s.family != "claude" {
			t.Fatalf("the second Enter came %v after the first", gap)
		}
	})
}

func (s *boxSeat) firstEnterGap() time.Duration {
	at := s.enterTimes()
	return at[1].Sub(at[0])
}

// The wait is five minutes of an idle box: a long turn does not use it up.
func TestBoxText_ALongTurnDoesNotEatTheWait(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "grok")
		s.late = 2 * time.Second
		s.send(boxNote)
		s.set(func() { s.working = true })
		s.ticks(emptyBoxHoldBound + 2*time.Minute)
		s.set(func() { s.working = false })
		s.ticks(5 * time.Second)
		if s.got(boxNote) != 1 {
			t.Fatal("not submitted after a long turn")
		}
	})
}

// Nobody pressed a counted key and initech pressed none, so it did not go in.
func TestBoxText_ATextGoneWithoutAnEnterIsSafeToSendAgain(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late = 2 * time.Second
		v := s.send(boxNote)
		time.Sleep(3 * time.Second)
		s.p.tendBoxText()
		s.set(func() { s.box = "" })
		s.ticks(5 * time.Second)
		if state, why := s.end(v); state != ReceiptDropped || !strings.Contains(why, "without an Enter; send it again") {
			t.Fatalf("ended %s %q", state, why)
		}
	})
}

// A scrolled box shows only the end of a text, on every engine.
func TestBoxText_AScrolledTextNeedsAnEmptyBoxBefore(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		shows, body, _ := rwciScrolledScreens(t)
		_, p, f, _ := narrowRig(t, "generic", shows, 48)
		f.paint(shows)
		frame := p.readAgentFrame()
		for draft, want := range map[string]bool{"": true, "a person's words": false} {
			b := p.newBoxText(body, agentFrame{box: true, draft: draft}, p.operatorKeys.Load())
			if got := b.holds(p, frame); got != want {
				t.Errorf("before %q: ours=%v, want %v", draft, got, want)
			}
		}
	})
}

// The look at the end of the wait falls into a repaint.
func TestBoxText_ATornLookAtTheEndIsNotTheLastWord(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.extra = " and mine"
		v := s.send(boxNote)
		s.ticks(2 * time.Second)
		s.p.boxText.waitSince = time.Now().Add(-emptyBoxHoldBound)
		s.set(func() { s.box = "" })
		s.p.tendBoxText()
		s.set(func() { s.box = boxNote + " and mine" })
		s.ticks(2 * time.Second)
		if state, why := s.end(v); state != ReceiptDropped || !strings.Contains(why, "cannot prove") {
			t.Fatalf("ended %s %q", state, why)
		}
	})
}

// The same, with the first Enters ignored: the old turn is still up, and says
// nothing about the new message.
func TestBoxText_AnOldTurnDoesNotHideAnIgnoredEnter(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.set(func() { s.turns = []string{boxNote} })
		s.ignores = 2
		s.send(boxNote)
		s.ticks(time.Minute)
		if s.got(boxNote) != 2 || s.f.enters.Load() != 3 {
			t.Fatalf("the agent has it %d times after %d Enters, want the old one and ours after 3", s.got(boxNote), s.f.enters.Load())
		}
	})
}

// Do-not-disturb can begin after the paste. It stops the later Enter like
// every other key of an agent, and the wait stands still with it.
func TestBoxText_DoNotDisturbHoldsTheEnter(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.late = 3 * time.Second
		s.send(boxNote)
		dnd := func(on bool) {
			s.p.mu.Lock()
			s.p.dnd, s.p.dndSince = on, time.Now()
			s.p.mu.Unlock()
		}
		dnd(true)
		s.ticks(emptyBoxHoldBound + 2*time.Minute)
		if n := s.f.enters.Load(); n != 0 {
			t.Fatalf("%d Enters in do-not-disturb", n)
		}
		if s.family == "codex" { // a dialog's own wait stands still as well
			s.set(func() { s.over = goalOverlay(4, 72, 1, "Resume paused goal?", overlayPick) })
			dnd(false)
			s.ticks(time.Minute)
			dnd(true)
			s.ticks(heldMessageDeadline + time.Minute)
			dnd(false)
			s.ticks(2 * time.Second)
			s.set(func() { s.over = nil })
		}
		dnd(false)
		s.ticks(5 * time.Second)
		if s.got(boxNote) != 1 || s.f.enters.Load() != 1 {
			t.Fatalf("after it: got it %d times with %d Enters", s.got(boxNote), s.f.enters.Load())
		}
	})
}

// A paste that vanished: work does not keep the seat blocked over an empty box.
func TestBoxText_AnEmptyBoxEndsTheWaitWhileTheAgentWorks(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "grok")
		s.f.pasted = func() { s.f.shows = s.screen() }
		v := s.send(boxNote)
		s.set(func() { s.working = true })
		s.ticks(6 * time.Minute)
		if state, why := s.end(v); s.p.boxText != nil || state != ReceiptDropped || !strings.Contains(why, "never showed") {
			t.Fatalf("record %v, ended %s %q", s.p.boxText, state, why)
		}
	})
}

// A working Codex or agy takes a new message at once, past held mail. Not past
// mail that waits behind an unsent text: it was sent first.
func TestBoxText_ALaterMessageDoesNotOvertakeOneBehindIt(t *testing.T) {
	for _, family := range []string{"codex", "agy"} {
		t.Run(family, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				s := newBoxSeat(t, family)
				s.late = 3 * time.Second
				s.send(boxNote)
				s.send("Then feed the hens")
				dropped := s.send("Sweep the yard")
				s.set(func() { s.late, s.working = 0, true })
				s.ticks(20 * time.Second)
				if v := s.send("Last, lock the gate"); v.Outcome != DeliveryHeld {
					t.Errorf("the third is answered %+v", v)
				}
				// Those before it withdrawn, the last one still keeps its place.
				_, id := SplitReceipt(dropped.Reason)
				if _, err := s.p.withdrawReceipt(id, "owner"); err != nil {
					t.Fatal(err)
				}
				hens := s.p.takeQueued(func(m QueuedMessage) bool { return m.Text == "Then feed the hens" })
				if v := s.send("And count the sheep"); v.Outcome != DeliveryHeld {
					t.Errorf("the fourth is answered %+v", v)
				}
				s.p.requeueFront(hens[0])
				s.set(func() { s.working = false })
				s.ticks(time.Minute)
				s.mu.Lock()
				defer s.mu.Unlock()
				if got := strings.Join(s.turns, "|"); got != boxNote+"|Then feed the hens|Last, lock the gate|And count the sheep" {
					t.Fatalf("the agent got %q", got)
				}
			})
		})
	}
}

const silentWords = "not submitted so far: your text is still in eng2's box and eng2 has drawn nothing since Enter was pressed. Do not send it again; press Enter: initech keystroke eng2 enter"

// A frozen agent takes our bytes and acts on them when it wakes. It must find
// one Enter, not three: the second could answer what the first brought up.
func TestBoxText_AFrozenAgentGetsOneEnter(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.frozen = true
		v := s.send(boxNote)
		first := s.f.enters.Load()
		s.ticks(70 * time.Second)
		if n := s.f.enters.Load(); n != first {
			t.Fatalf("%d more Enters into an agent that draws nothing", n-first)
		}
		oneLine(t, s, v, silentWords)
		s.ticks(10 * time.Minute)
		s.wake()
		s.ticks(10 * time.Second)
		oneLine(t, s, v, "did go in, at ")
		if state, _ := s.end(v); state != ReceiptTyped || s.got(boxNote) != 1 || s.f.enters.Load() != first {
			t.Fatalf("receipt %s, got it %d times, %d Enters", state, s.got(boxNote), s.f.enters.Load())
		}
		s.ticks(time.Minute)
		if got := s.told(); len(got) != 0 {
			t.Fatalf("corrected twice: %+v", got)
		}
	})
}

// An idle Grok draws nothing. The sender hears it after a minute, and the key
// is his; it needs no draw.
func TestBoxText_ASilentAgentLeavesTheKeyToTheSender(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.silent = true
		s.ignores = 2 // Codex and Claude get their retry inside the send
		v := s.send(boxNote)
		s.ticks(70 * time.Second)
		oneLine(t, s, v, silentWords)
		app := &TUI{panes: []PaneView{s.p}, keystrokeIdentify: keyCaller("owner")}
		for range 3 {
			if s.got(boxNote) == 0 {
				keyCall(t, app, IPCRequest{Target: s.p.name, Keys: []string{"enter"}})
				s.ticks(5 * time.Second)
			}
		}
		if s.got(boxNote) != 1 {
			t.Fatalf("the sender's key: the agent has it %d times", s.got(boxNote))
		}
	})
}

// Output that began before the Enter says nothing about it.
func TestBoxText_AnOldDrawIsNoSignOfLife(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.silent, s.ignores = true, 99
		s.send(boxNote)
		first := s.f.enters.Load()
		s.p.mu.Lock()
		s.p.lastOutputTime = s.p.boxText.lastEnter.Add(-time.Millisecond)
		s.p.mu.Unlock()
		s.p.writes.Add(1) // drawn after the Enter, read from the pane before it
		s.ticks(50 * time.Second)
		if n := s.f.enters.Load(); n != first {
			t.Fatalf("%d more Enters", n-first)
		}
	})
}

// After the correcting line the same words again are already submitted.
func TestSameAgain_AfterTheCorrectionItIsAlreadySubmitted(t *testing.T) {
	eachBoxEngine(t, func(t *testing.T, s *boxSeat) {
		s.frozen = true
		s.resend(boxNote, "eng1", true, false)
		s.ticks(70 * time.Second)
		s.wake()
		s.ticks(10 * time.Second)
		if v := s.resend(boxNote, "eng1", true, false); !strings.Contains(v.Reason, "already submitted at ") || s.got(boxNote) != 1 {
			t.Fatalf("answer %+v, the agent has it %d times", v, s.got(boxNote))
		}
	})
}
