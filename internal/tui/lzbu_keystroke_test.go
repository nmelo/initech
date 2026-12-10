package tui

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// ini-lzbu: an agent presses navigation keys in another pane, and answers
// only the account dialog, only as the rig's super, only with its named
// answer, judged on the screen at the instant of each key. A fake Claude
// draws the CTO's capture of the dialog (testdata/keystroke, addresses
// masked) and moves its cursor on the arrow keys.

var lzbuAccountLabels = []string{"Exit Claude Code", "Change login", "Copy to B@example.invalid and continue"}

// lzbuAccount is a fake Claude at the account dialog: up and down move the
// cursor, Enter answers with the label under it and puts back the input box.
type lzbuAccount struct {
	f      *pkinFake
	mu     sync.Mutex
	labels []string
	cursor int
	chosen string
	other  string // any other byte the child read
}

func (a *lzbuAccount) screen() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.chosen != "" {
		return strings.Repeat("─", 40) + "\r\n❯ \r\n" + strings.Repeat("─", 40)
	}
	rows := []string{"● Done.", "", strings.Repeat("▔", 62),
		"  This session belongs to another account",
		"  Started as    A@example.invalid",
		"  Logged in as  B@example.invalid"}
	for i, l := range a.labels {
		mark := "    "
		if i == a.cursor {
			mark = "  ❯ "
		}
		rows = append(rows, mark+l)
	}
	rows = append(rows, "  Enter to confirm · Esc to exit")
	return strings.Join(rows, "\r\n")
}

func (a *lzbuAccount) paint() {
	p := a.f.p
	p.emu.Write([]byte("\x1b[2J\x1b[H" + a.screen()))
	p.mu.Lock()
	p.lastOutputTime = time.Now() // as readLoop marks a child's output
	p.mu.Unlock()
}

// read takes the bytes the child read outside a paste.
func (a *lzbuAccount) read(b string) {
	a.mu.Lock()
	for b != "" {
		switch {
		case strings.HasPrefix(b, "\x1b[B"):
			a.cursor = min(a.cursor+1, len(a.labels)-1)
			b = b[3:]
		case strings.HasPrefix(b, "\x1b[A"):
			a.cursor = max(a.cursor-1, 0)
			b = b[3:]
		case b[0] == '\r':
			a.chosen = a.labels[a.cursor]
			b = b[1:]
		default:
			a.other += b[:1]
			b = b[1:]
		}
	}
	a.mu.Unlock()
	a.paint()
}

func (a *lzbuAccount) answer() (string, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.chosen, a.other
}

// lzbuAccountRig is a Claude pane cols wide at the account dialog.
func lzbuAccountRig(t *testing.T, cols int, labels []string) (*Pane, *lzbuAccount) {
	t.Helper()
	shortSubmitDelays(t)
	a := &lzbuAccount{labels: labels}
	a.f = &pkinFake{takes: func(int) bool { return false }, key: a.read}
	p, _ := pkinSendRigSized(t, a.f, cols, 40)
	if !p.isClaudePane() {
		t.Fatalf("fixture: %q is not a Claude pane", p.AgentType())
	}
	a.paint()
	return p, a
}

var lzbuSuper = sendOrigin{From: superPaneName}

// The fixture is the CTO's capture: the dialog's rows as the fake draws them.
func TestAccountDialogFixtureIsTheCapture(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "keystroke", "claude-account-dialog-w62.txt"))
	if err != nil {
		t.Fatal(err)
	}
	d := readAccountDialog(strings.Split(strings.TrimRight(string(b), "\n"), "\n"))
	if d == nil || d.cursor != 0 || strings.Join(d.labels, "|") != strings.Join(lzbuAccountLabels, "|") {
		t.Fatalf("the capture reads as %+v", d)
	}
}

// AC1, red first: super's down, down, Enter picks "Copy to <login> and
// continue" (red at base: a dialog refused every agent key, and down was no
// key at all).
func TestKeystroke_SuperAnswersTheAccountDialogByItsLabel(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 120, lzbuAccountLabels)
		v := keystrokeSequence(p, []string{"down", "down", "enter"}, lzbuSuper)
		synctest.Wait()
		chosen, other := a.answer()
		if v.Outcome != DeliveryDelivered || chosen != lzbuAccountLabels[2] || other != "" {
			t.Fatalf("verdict %+v, chosen %q, other bytes %q", v, chosen, other)
		}
	})
}

// AC1 at base, as one key: super's Enter with the cursor already on the
// answer (red at base: "a dialog is open; only the operator may answer it").
func TestKeystroke_SuperEnterOnTheAnswerGoesIn(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 120, lzbuAccountLabels)
		a.mu.Lock()
		a.cursor = 2
		a.mu.Unlock()
		a.paint()
		v := keystrokePane(p, "enter", lzbuSuper)
		synctest.Wait()
		if chosen, _ := a.answer(); v.Outcome != DeliveryDelivered || chosen != lzbuAccountLabels[2] {
			t.Fatalf("verdict %+v, chosen %q", v, chosen)
		}
	})
}

// lzbuNothingChosen asserts a refused call answered nothing.
func lzbuNothingChosen(t *testing.T, v SendVerdict, a *lzbuAccount, words string) {
	t.Helper()
	chosen, _ := a.answer()
	if v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, words) || chosen != "" {
		t.Fatalf("verdict %+v (want words %q), chosen %q", v, words, chosen)
	}
}

// F6, L6: Enter on "Exit Claude Code" (the cursor's first row) or on "Change
// login" is refused; so is Enter on the third row when a new version put
// another label there: the answer is its label, never its position.
func TestKeystroke_TheAccountDialogIsAnsweredOnlyByItsLabel(t *testing.T) {
	for _, c := range []struct {
		name   string
		labels []string
		keys   []string
		words  string
	}{
		{"enter on Exit", lzbuAccountLabels, []string{"enter"}, `selected option is "Exit Claude Code"`},
		{"enter on Change login", lzbuAccountLabels, []string{"down", "enter"}, `selected option is "Change login"`},
		{"third row relabelled", []string{"Exit Claude Code", "Copy to B@example.invalid and continue", "Change login"}, []string{"down", "down", "enter"}, `selected option is "Change login"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, a := lzbuAccountRig(t, 120, c.labels)
				v := keystrokeSequence(p, c.keys, lzbuSuper)
				synctest.Wait()
				lzbuNothingChosen(t, v, a, c.words)
			})
		})
	}
}

// L14 and the rest of the table: on the account dialog every key but up,
// down and Enter on the answer is refused, digits and Esc (which exits)
// included.
func TestKeystroke_TheAccountDialogRefusesEveryOtherKey(t *testing.T) {
	for _, key := range []string{"esc", "1", "2", "3", "tab", "space", "y", "n", "backspace", "ctrl-c", "left", "right"} {
		t.Run(key, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, a := lzbuAccountRig(t, 120, lzbuAccountLabels)
				v := keystrokePane(p, key, lzbuSuper)
				synctest.Wait()
				lzbuNothingChosen(t, v, a, "is refused there")
				if _, other := a.answer(); other != "" {
					t.Errorf("the child read %q", other)
				}
			})
		})
	}
}

// The right is super's: another agent's key on the account dialog is
// refused (item 6), the CTO's row included (an agent that is not the pane
// named super at this minute gets nothing).
func TestKeystroke_OnlySuperAnswersTheAccountDialog(t *testing.T) {
	for _, who := range []string{"eng2", "qa1", "lead1"} {
		t.Run(who, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, a := lzbuAccountRig(t, 120, lzbuAccountLabels)
				v := keystrokeSequence(p, []string{"down", "down", "enter"}, sendOrigin{From: who})
				synctest.Wait()
				lzbuNothingChosen(t, v, a, "only super or the operator may answer it")
			})
		})
	}
}

// Second width (the CTO): at 40 columns the frame wraps (its title and the
// answer's row), so it is no longer read as the account dialog, only as a
// dialog, and super's first key is refused; nothing is chosen. Wide, it goes
// in.
func TestKeystroke_TheAccountDialogAtAnotherWidth(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 40, lzbuAccountLabels)
		v := keystrokeSequence(p, []string{"down", "down", "enter"}, lzbuSuper)
		synctest.Wait()
		lzbuNothingChosen(t, v, a, keystrokeDialogReason)
	})
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 100, lzbuAccountLabels)
		v := keystrokeSequence(p, []string{"down", "down", "enter"}, lzbuSuper)
		synctest.Wait()
		if chosen, _ := a.answer(); v.Outcome != DeliveryDelivered || chosen != lzbuAccountLabels[2] {
			t.Fatalf("at 100 columns: verdict %+v, chosen %q", v, chosen)
		}
	})
}

// L5: the dialog's words quoted in the conversation, above a plain box, are
// not the dialog: super's keys are judged on the box.
func TestKeystroke_TheDialogsWordsAreNotTheDialog(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		f := &pkinFake{takes: func(int) bool { return false }}
		p, _ := pkinSendRig(t, f)
		f.paint("❯ ")
		p.emu.Write([]byte("\x1b[H  This session belongs to another account\r\n  ❯ Exit Claude Code\r\n    Copy to B@example.invalid and continue\r\n"))
		v := keystrokePane(p, "down", lzbuSuper)
		if v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "shows its input box") {
			t.Fatalf("verdict %+v, want refused on the box", v)
		}
	})
}

// F2: the screen changes under a sequence: once the dialog is gone, the next
// key is judged on the new screen and the sequence stops there.
func TestKeystroke_ASequenceStopsWhereTheScreenChanged(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 120, lzbuAccountLabels)
		a.mu.Lock()
		a.cursor = 2
		a.mu.Unlock()
		a.paint()
		v := keystrokeSequence(p, []string{"enter", "down", "enter"}, lzbuSuper)
		synctest.Wait()
		if v.Outcome != DeliveryNotDelivered || !strings.HasPrefix(v.Reason, "1 of 3 keys went in; down was refused") {
			t.Fatalf("verdict %+v", v)
		}
		if _, other := a.answer(); other != "" {
			t.Errorf("after the screen changed the child read %q", other)
		}
	})
}

// L15: a screen that keeps changing is never judged: refused once the
// settle bound passes.
func TestKeystroke_AScreenThatKeepsChangingIsRefused(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 120, lzbuAccountLabels)
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				case <-time.After(keystrokeSettle / 3):
					a.paint()
				}
			}
		}()
		v := keystrokeSequence(p, []string{"down"}, lzbuSuper)
		close(stop)
		<-done
		lzbuNothingChosen(t, v, a, "kept changing")
	})
}

// F3: an agent's key never lands while the operator is typing in that pane.
func TestKeystroke_NoKeyIntoTheOperatorsTyping(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 120, lzbuAccountLabels)
		p.noteOperatorKey()
		v := keystrokeSequence(p, []string{"down"}, lzbuSuper)
		lzbuNothingChosen(t, v, a, "the operator is typing")
	})
}

// F7, L9, L17: a smuggled name, a name near a real one, or a sequence over
// the limit is refused whole, before its first key.
func TestKeystroke_ACallWithABadNameOrTooManyKeysTypesNothing(t *testing.T) {
	for _, keys := range [][]string{
		{"down", "\x1b[200~ls\x1b[201~"},
		{"down", "Enter"},
		{"down", "enter "},
		{"down", "ctrl-x"},
		{"down", "down,enter"},
		{"down", "down", "down", "down", "down", "down", "down", "down", "down"},
		{},
	} {
		t.Run(fmt.Sprintf("%q", keys), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, a := lzbuAccountRig(t, 120, lzbuAccountLabels)
				v := keystrokeSequence(p, keys, lzbuSuper)
				synctest.Wait()
				a.mu.Lock()
				cursor := a.cursor
				a.mu.Unlock()
				if v.Outcome != DeliveryNotDelivered || cursor != 0 {
					t.Fatalf("verdict %+v, cursor moved to %d", v, cursor)
				}
			})
		})
	}
}

// L3: a pane too short to read its box is refused for an agent, never read
// as a plain screen.
func TestKeystroke_AShortPaneIsRefusedUnread(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		f := &pkinFake{takes: func(int) bool { return false }}
		p, _ := pkinSendRigSized(t, f, 120, shortPaneRows-1)
		f.paint("❯ ")
		v := keystrokePane(p, "enter", sendOrigin{From: "eng2"})
		if v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "could not be read") {
			t.Fatalf("verdict %+v", v)
		}
	})
}

// L7 and the CTO's (3): on a plain box an agent's Enter goes in only on a
// send's own untaken text; another draft, or any other key, is refused.
func TestKeystroke_EnterOnlyOnASendsOwnUntakenText(t *testing.T) {
	draft := l67zFixture(t, "local-agy-1512-w40-draft")
	for _, c := range []struct {
		name, untaken, key string
		goes               bool
	}{
		{"its own text", "fix tests", "enter", true},
		{"another draft", "something else", "enter", false},
		{"no send left text", "", "enter", false},
		{"a navigation key", "fix tests", "down", false},
		{"backspace", "fix tests", "backspace", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				p, typed := l67zAt(t, "agy", draft)
				p.mu.Lock()
				p.untakenText = c.untaken
				p.mu.Unlock()
				o := sendOrigin{From: "eng2"}
				if c.goes {
					r0q14Delivered(t, p, typed, c.key, o)
					return
				}
				v := keystrokePane(p, c.key, o)
				if v.Outcome != DeliveryNotDelivered || r0q9Typed(typed, "") != "" {
					t.Fatalf("verdict %+v, typed %q", v, typed())
				}
			})
		})
	}
}

// L10 and L13: a Codex approval prompt and a Claude numbered picker are
// dialogs an agent never answers.
func TestKeystroke_ApprovalPromptsAndPickersAreRefused(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, typed := l67zAt(t, "codex", l67zFixture(t, "local-codex-0170-approval"))
		r0q14Refused(t, p, typed, "enter", lzbuSuper, keystrokeDialogReason)
	})
	sendBubble(t, func(t *testing.T) {
		f := &pkinFake{takes: func(int) bool { return false }}
		p, _ := pkinSendRig(t, f)
		p.emu.Write([]byte("\x1b[2J\x1b[H Select model\r\n ❯ 1. Default (recommended)\r\n   2. Opus\r\n"))
		if v := keystrokePane(p, "down", lzbuSuper); v.Outcome != DeliveryNotDelivered || v.Reason != keystrokeDialogReason {
			t.Fatalf("a picker: %+v", v)
		}
	})
}

// L8, L16: a key never lands inside a send: it waits for the send lock, so
// a send's body comes whole before it.
func TestKeystroke_AKeyWaitsForTheSendInFlight(t *testing.T) {
	p, a := lzbuAccountRigReal(t)
	p.sendMu.Lock()
	done := make(chan SendVerdict)
	go func() { done <- keystrokeSequence(p, []string{"down"}, lzbuSuper) }()
	for i := 0; i < 100; i++ {
		runtime.Gosched()
	}
	select {
	case v := <-done:
		t.Fatalf("the key went before the send ended: %+v", v)
	default:
	}
	p.sendMu.Unlock()
	if v := <-done; v.Outcome != DeliveryDelivered {
		t.Fatalf("after the send: %+v", v)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cursor != 1 {
		t.Errorf("cursor %d, want 1", a.cursor)
	}
}

// lzbuAccountRigReal is lzbuAccountRig outside a bubble, for a test that
// waits on a mutex (a bubble's clock never passes a mutex wait).
func lzbuAccountRigReal(t *testing.T) (*Pane, *lzbuAccount) {
	t.Helper()
	old := keystrokeSettle
	keystrokeSettle = time.Millisecond
	t.Cleanup(func() { keystrokeSettle = old })
	return lzbuAccountRig(t, 120, lzbuAccountLabels)
}

// L20: past the rate, a sender is refused for that pane for the cool-down,
// logged once; another sender is not.
func TestKeystroke_AFloodOfKeysIsCooledDown(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, _ := lzbuAccountRig(t, 120, lzbuAccountLabels)
		logs := captureLogs(t)
		now := time.Now()
		if r, _ := p.keystrokeRateRefusal("eng2", keystrokeRateKeys, now); r != "" {
			t.Fatalf("at the rate: %s", r)
		}
		if r, first := p.keystrokeRateRefusal("eng2", 1, now); r == "" || !first {
			t.Fatalf("over the rate: %q first %v", r, first)
		}
		if r, first := p.keystrokeRateRefusal("eng2", 1, now.Add(keystrokeCoolDown/2)); r == "" || first {
			t.Fatalf("in the cool-down: %q first %v", r, first)
		}
		if r, _ := p.keystrokeRateRefusal("eng2", 1, now.Add(keystrokeCoolDown+time.Second)); r != "" {
			t.Fatalf("after the cool-down: %s", r)
		}
		if r, _ := p.keystrokeRateRefusal("eng3", 1, now); r != "" {
			t.Fatalf("another sender: %s", r)
		}
		_ = logs
	})
}

// L1, L19, the CTO's row: the sender is the verified caller, never the
// request's From: a request naming super from eng3's pane is eng3's.
func TestKeystroke_TheSenderIsTheVerifiedCallerNotTheName(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		p, a := lzbuAccountRig(t, 120, lzbuAccountLabels)
		tu := newTestTUI(p)
		tu.keystrokeIdentify = func(net.Conn, IPCRequest) (string, error) { return "eng3", nil }
		a.mu.Lock()
		a.cursor = 2
		a.mu.Unlock()
		a.paint()
		r := dndCall(t, func(c net.Conn) {
			dispatchIPC(tu, c, IPCRequest{Action: "keystroke", Target: p.name, Keys: []string{"enter"}, From: superPaneName, Urgent: true}, nil)
		})
		synctest.Wait()
		chosen, _ := a.answer()
		if r.OK || !strings.Contains(r.Error, "only super or the operator") || chosen != "" {
			t.Fatalf("reply %+v, chosen %q", r, chosen)
		}
	})
}

// L1, L2, the operator key: who the caller is, by the walk's end and the key.
func TestKeystrokeCaller_ByTheWalkAndTheKey(t *testing.T) {
	rig, err := loadOrCreatePaneKey(filepath.Join(t.TempDir(), "pane-key"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"super", "eng1"}
	for _, c := range []struct {
		name   string
		walked connIdentity
		end    walkEnd
		key    string
		want   string
		fails  bool
	}{
		{"a pane of this rig", connIdentity{agent: "eng1"}, walkPane, "", "eng1", false},
		{"outside, no key", connIdentity{}, walkOrphan, "", outsideSender, false},
		{"outside, the operator key", connIdentity{}, walkOrphan, rig.paneKeyFor(operatorSender), operatorSender, false},
		{"outside, an agent's key", connIdentity{}, walkOrphan, rig.paneKeyFor("super"), "super", false},
		{"outside, a foreign key", connIdentity{}, walkOrphan, "00ff", "", true},
		{"another rig or window", connIdentity{}, walkOtherInitech, "", "", true},
		{"another rig with this rig's operator key", connIdentity{}, walkOtherInitech, rig.paneKeyFor(operatorSender), "", true},
		{"a lost walk", connIdentity{}, walkLost, "", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := keystrokeCallerFrom(c.walked, c.end, c.key, names, rig)
			if (err != nil) != c.fails || got != c.want {
				t.Fatalf("got %q err %v", got, err)
			}
			if err != nil && strings.Contains(err.Error(), c.key) && c.key != "" {
				t.Errorf("the refusal names the key")
			}
		})
	}
}

// keystrokeSender: a caller outside every pane is refused whatever it
// claims; the operator is proved by the key, never by From.
func TestKeystrokeSender_OutsideNeverBecomesTheOperatorByName(t *testing.T) {
	p, _, _ := dndPane(t, "a")
	tu := newTestTUI(p)
	tu.keystrokeIdentify = func(net.Conn, IPCRequest) (string, error) { return outsideSender, nil }
	if _, err := keystrokeSender(tu, nil, IPCRequest{From: operatorSender}); err == nil {
		t.Error("a caller outside every pane became the operator by its From")
	}
	tu.keystrokeIdentify = func(net.Conn, IPCRequest) (string, error) { return operatorSender, nil }
	if got, err := keystrokeSender(tu, nil, IPCRequest{}); err != nil || got != operatorSender {
		t.Errorf("the operator by key: %q %v", got, err)
	}
}

// OperatorKey reads window 1's rig key and never makes one.
func TestOperatorKey_IsTheOperatorsHMACUnderTheRigKey(t *testing.T) {
	root := t.TempDir()
	if _, err := OperatorKey(root); err == nil {
		t.Fatal("a rig with no key gave an operator key")
	}
	if _, err := os.Stat(filepath.Join(layoutDir(root), paneKeyFileWindowOne)); !os.IsNotExist(err) {
		t.Fatalf("OperatorKey made a key file: %v", err)
	}
	rig, err := loadOrCreatePaneKey(filepath.Join(layoutDir(root), paneKeyFileWindowOne), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	k, err := OperatorKey(root)
	if err != nil || !rig.matches(k, operatorSender) || rig.matches(k, "super") {
		t.Fatalf("operator key: err %v, matches operator %v", err, rig.matches(k, operatorSender))
	}
}

// AC4, L12, L18: every call logs one line with who, to whom, the key names
// and the screen's kind before and after, never the screen's text; a name
// that is not a key is never logged raw.
func TestKeystroke_TheLogLineHasItsFieldsAndNoScreenText(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		logs := captureLogs(t)
		p, _ := lzbuAccountRig(t, 120, lzbuAccountLabels)
		keystrokeSequence(p, []string{"down", "down", "enter"}, lzbuSuper)
		keystrokeSequence(p, []string{"down"}, sendOrigin{From: "eng2"})
		tu := newTestTUI(p)
		dndCall(t, func(c net.Conn) {
			dispatchIPC(tu, c, IPCRequest{Action: "keystroke", Target: p.name, Keys: []string{"x\nkeystroke keys from=super result=delivered"}}, nil)
		})
		out := logs.String()
		for _, want := range []string{"from=super", "to=" + p.name, "keys=down,down,enter", "before=account", "result=\"delivered 3/3\"", "from=eng2", `result="refused`} {
			if !strings.Contains(out, want) {
				t.Errorf("the log lacks %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "example.invalid") || strings.Contains(out, "Copy to") {
			t.Errorf("the log carries screen text:\n%s", out)
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "keystroke keys from=super") {
				t.Errorf("a forged line was logged: %q", line)
			}
		}
	})
}
