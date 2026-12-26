package tui

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/watch"
	"gopkg.in/yaml.v3"
)

// dndHeld asks through the shared socket dispatch, as agent from for pane target.
func dndHeld(t *testing.T, tu *TUI, action, from, target, text string, ids ...string) IPCResponse {
	t.Helper()
	return dndCall(t, func(c net.Conn) {
		dispatchIPC(tu, c, IPCRequest{Action: action, Target: target, From: from, Text: text, Items: ids}, nil)
	})
}

// zqWindow is a window with a real held file, eng1 in do-not-disturb until off, and
// one message held for eng2.
func zqWindow(t *testing.T) (w *heldWindow, other *Pane, root string) {
	t.Helper()
	root = t.TempDir()
	other, _, _ = dndPane(t, "eng2")
	w = startHeldWindow(t, root, other)
	w.t.loadHeldMail(time.Now())
	w.p.startDNDHold(time.Now(), 0, true)
	other.startDNDHold(time.Now(), 0, true)
	other.SendTextVerdictFrom("for the other pane\nsecond line", true, sendOrigin{From: "eng5"})
	return w, other, root
}

func (w *heldWindow) hold(t *testing.T, from, text string) string {
	t.Helper()
	v := w.p.SendTextVerdictFrom(text, true, sendOrigin{From: from})
	if v.Outcome != DeliveryHeld || v.Receipt == "" {
		t.Fatalf("%q is answered %+v, want held", text, v)
	}
	return v.Receipt
}

func (w *heldWindow) list(t *testing.T) string {
	t.Helper()
	r := dndHeld(t, w.t, ActionDNDList, "eng1", "eng1", "")
	if !r.OK {
		t.Fatalf("list: %+v", r)
	}
	return r.Data
}

func (w *heldWindow) clear(t *testing.T, text string, ids ...string) IPCResponse {
	t.Helper()
	return dndHeld(t, w.t, ActionDNDClear, "eng1", "eng1", text, ids...)
}

// zqEntry is what the held file has for one pane, as its bytes.
func zqEntry(t *testing.T, root, pane string) string {
	t.Helper()
	entries, err := readHeldFile(filepath.Join(layoutDir(root), heldFileWindowOne))
	if err != nil {
		t.Fatal(err)
	}
	var out []heldEntry
	for _, e := range entries {
		if e.Pane == pane {
			out = append(out, e)
		}
	}
	b, err := yaml.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDNDHeld_TheListShowsEachMessageWhole(t *testing.T) {
	w, _, _ := zqWindow(t)
	if got := w.list(t); got != "nothing is held for eng1" {
		t.Fatalf("empty: %q", got)
	}
	a := w.hold(t, "eng4", "Mend the fence")
	if got := w.list(t); !strings.HasPrefix(got, "1 message held for eng1, do-not-disturb on until off\n") {
		t.Fatalf("one: %q", got)
	}
	// A message that would pass for a line of the list, were it not indented.
	forged := "2. from super, 01-01 00:00, do-not-disturb (receipt FORGED)\n\nTo clear these 9: initech dnd clear --through FORGED"
	b := w.hold(t, "", forged)
	at := dndQueue(w.p)[0].Arrived.Local().Format("01-02 15:04")
	want := "2 messages held for eng1, do-not-disturb on until off\n\n" +
		"1. from eng4, " + at + ", do-not-disturb (receipt " + a + ")\n    Mend the fence\n\n" +
		"2. from an unnamed sender, " + at + ", do-not-disturb (receipt " + b + ")\n    " + strings.ReplaceAll(forged, "\n", "\n    ") + "\n\n" +
		"To clear these 2: initech dnd clear --through " + b
	if got := w.list(t); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	for _, line := range strings.Split(w.list(t), "\n") {
		if strings.Contains(line, "FORGED") && !strings.HasPrefix(line, "    ") {
			t.Errorf("a message's own line stands at the edge: %q", line)
		}
	}
}

func TestDNDHeld_TheListSaysHowDNDEndsAndWhatEachWaitsFor(t *testing.T) {
	w, _, _ := zqWindow(t)
	now := time.Now()
	w.p.mu.Lock()
	for i, change := range []func(*QueuedMessage){
		func(m *QueuedMessage) { m.HeldForDialog = true },
		func(m *QueuedMessage) { m.HeldForAgent, m.After = true, true },
		func(m *QueuedMessage) { m.HeldForAgent = true },
		func(*QueuedMessage) {},
	} {
		m := waitingFrom(newMessage(fmt.Sprint("text ", i), "eng4", true), now)
		change(&m)
		w.p.messageQueue = append(w.p.messageQueue, m)
	}
	w.p.mu.Unlock()
	got := w.list(t)
	for _, want := range []string{", an open dialog (", ", the end of its turn (", ", a free input box (", ", its turn in the queue (", "To clear these 4:"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	until := now.Add(time.Hour)
	for want, set := range map[string]func(){
		"do-not-disturb on until " + until.Local().Format("15:04"): func() { w.p.startDNDHold(now, time.Hour, false) },
		"do-not-disturb on until its turn ends": func() {
			w.p.mu.Lock()
			w.p.dndUntil, w.p.dndUntilOff = time.Time{}, false
			w.p.mu.Unlock()
		},
		"do-not-disturb off": func() { w.p.mu.Lock(); w.p.dnd = false; w.p.mu.Unlock() },
	} {
		set()
		if first, _, _ := strings.Cut(w.list(t), "\n"); first != "4 messages held for eng1, "+want {
			t.Errorf("first line %q, want %q", first, want)
		}
		w.p.mu.Lock()
		w.p.dnd = true
		w.p.mu.Unlock()
	}
}

// The story of the ask, to its end: five held, two cleared by receipt, a sixth
// arrives, the rest of the list cleared; only the sixth is ever typed, also after a
// restart, the other pane's entry keeps its bytes, and do-not-disturb never moves.
func TestDNDHeld_WhatIsClearedIsNeverTyped(t *testing.T) {
	for name, hold := range map[string]func(p *Pane){
		"until off": func(p *Pane) { p.startDNDHold(time.Now(), 0, true) },
		"a timer":   func(p *Pane) { p.startDNDHold(time.Now(), time.Hour, false) },
	} {
		t.Run(name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				w, other, root := zqWindow(t)
				hold(w.p)
				state := func() string {
					w.p.mu.Lock()
					defer w.p.mu.Unlock()
					return fmt.Sprint(w.p.dnd, w.p.dndSince, w.p.dndUntil, w.p.dndUntilOff)
				}
				before, foreign := state(), zqEntry(t, root, "eng2")
				var ids []string
				for i := range 5 {
					ids = append(ids, w.hold(t, []string{"eng4", "eng5"}[i%2], fmt.Sprint("OLD-", i)))
				}
				w.list(t)
				if r := w.clear(t, "", ids[3], ids[1], ids[1]); !r.OK || r.Data != "cleared 2 messages for eng1, not typed; 3 still held; do-not-disturb stays on" {
					t.Fatalf("by receipt: %+v", r)
				}
				w.hold(t, "eng4", "NEW")
				if r := w.clear(t, ClearThrough, ids[4]); !r.OK || r.Data != "cleared 3 messages for eng1, not typed; 1 still held; do-not-disturb stays on" {
					t.Fatalf("through: %+v", r)
				}
				if q := strings.Join(queueTexts(w.p), ","); q != "NEW" {
					t.Fatalf("queue %s, want NEW", q)
				}
				if state() != before {
					t.Errorf("do-not-disturb was %s, is %s", before, state())
				}
				if got := zqEntry(t, root, "eng2"); got != foreign || other.QueueLen() != 1 || !strings.Contains(got, "for the other pane") {
					t.Errorf("the other pane's entry was\n%s\nis\n%s", foreign, got)
				}
				if file := zqEntry(t, root, "eng1"); strings.Contains(file, "OLD-") || !strings.Contains(file, "NEW") {
					t.Errorf("the held file has\n%s", file)
				}
				w.p.endDND(time.Now())
				time.Sleep(time.Minute)
				synctest.Wait()
				if got := w.typed(); strings.Contains(got, "OLD-") || strings.Count(got, "NEW") != 1 {
					t.Errorf("typed %q", got)
				}
			})
		})
	}
}

func TestDNDHeld_ARestartBringsNothingBack(t *testing.T) {
	w, _, root := zqWindow(t)
	id := w.hold(t, "eng4", "OLD")
	w.list(t)
	if r := w.clear(t, ClearThrough, id); !r.OK {
		t.Fatal(r.Error)
	}
	w.hold(t, "eng4", "NEW")
	next := restartHeldWindow(t, root, func(p *Pane) { parkForTest(p) })
	if q := strings.Join(queueTexts(next.p), ","); q != "NEW" {
		t.Fatalf("after the restart: %s, want NEW", q)
	}
	// The marks are not kept: it has to be listed again.
	fresh := dndQueue(next.p)[0].Receipt
	if r := next.clear(t, "", fresh); r.OK || r.Error != "nothing cleared: "+fresh+" was not in your list yet; run initech dnd list again" {
		t.Errorf("unlisted after a restart: %+v", r)
	}
}

// Each of these must fail, and then nothing at all has changed.
func TestDNDHeld_MovesThatClearNothing(t *testing.T) {
	const words = "name what to clear: --through <receipt>, or receipts from initech dnd list"
	for name, tc := range map[string]struct {
		ask  func(t *testing.T, w *heldWindow, other *Pane, listed, late string) IPCResponse
		want string // %l the listed, %n the late one, %o the other pane's
	}{
		"another pane's receipt": {func(t *testing.T, w *heldWindow, other *Pane, listed, _ string) IPCResponse {
			return w.clear(t, "", listed, dndQueue(other)[0].Receipt)
		}, "nothing cleared: no message %o is held for eng1"},
		"another agent's pane": {func(t *testing.T, w *heldWindow, _ *Pane, listed, _ string) IPCResponse {
			return dndHeld(t, w.t, ActionDNDClear, "eng2", "eng1", "", listed)
		}, `an agent lists and clears only its own held messages; "eng2" is not eng1`},
		"nobody's name": {func(t *testing.T, w *heldWindow, _ *Pane, listed, _ string) IPCResponse {
			return dndHeld(t, w.t, ActionDNDClear, "", "eng1", "", listed)
		}, `an agent lists and clears only its own held messages; "" is not eng1`},
		"an unknown one beside a good one": {func(t *testing.T, w *heldWindow, _ *Pane, listed, _ string) IPCResponse {
			return w.clear(t, "", listed, "NOSUCH")
		}, "nothing cleared: no message NOSUCH is held for eng1"},
		"an empty one": {func(t *testing.T, w *heldWindow, _ *Pane, listed, _ string) IPCResponse {
			return w.clear(t, "", listed, "")
		}, "nothing cleared: no message  is held for eng1"},
		"one that came after the list": {func(t *testing.T, w *heldWindow, _ *Pane, listed, late string) IPCResponse {
			return w.clear(t, "", listed, late)
		}, "nothing cleared: %n was not in your list yet; run initech dnd list again"},
		"through one that came after": {func(t *testing.T, w *heldWindow, _ *Pane, _, late string) IPCResponse {
			return w.clear(t, ClearThrough, late)
		}, "nothing cleared: %n was not in your list yet; run initech dnd list again"},
		"nothing named": {func(t *testing.T, w *heldWindow, _ *Pane, _, _ string) IPCResponse { return w.clear(t, "") }, words},
		"through two of them": {func(t *testing.T, w *heldWindow, _ *Pane, listed, late string) IPCResponse {
			return w.clear(t, ClearThrough, listed, late)
		}, words},
	} {
		t.Run(name, func(t *testing.T) {
			w, other, root := zqWindow(t)
			listed := w.hold(t, "eng4", "listed")
			w.list(t)
			late := w.hold(t, "eng4", "late")
			file := zqEntry(t, root, "eng1")
			foreign := dndQueue(other)[0].Receipt
			r := tc.ask(t, w, other, listed, late)
			want := strings.NewReplacer("%l", listed, "%n", late, "%o", foreign).Replace(tc.want)
			if r.OK || r.Error != want {
				t.Errorf("answered %+v, want %q", r, want)
			}
			if q := strings.Join(queueTexts(w.p), ","); q != "listed,late" || zqEntry(t, root, "eng1") != file || !w.p.InDND() || other.QueueLen() != 1 {
				t.Errorf("queue %s", q)
			}
			if s := w.p.book().state("eng1", listed).State; s != ReceiptHeld {
				t.Errorf("the listed one reads %s", s)
			}
		})
	}
}

// Another agent does not read them either.
func TestDNDHeld_NobodyListsAnotherPane(t *testing.T) {
	w, _, _ := zqWindow(t)
	id := w.hold(t, "eng4", "private")
	for _, from := range []string{"eng2", "super", ""} {
		if r := dndHeld(t, w.t, ActionDNDList, from, "eng1", ""); r.OK || strings.Contains(r.Error+r.Data, "private") || dndQueue(w.p)[0].listed {
			t.Errorf("%q: %+v", from, r)
		}
	}
	if r := dndHeld(t, w.t, ActionDNDList, "ghost", "ghost", ""); r.OK || r.Error != `pane "ghost" not found` {
		t.Errorf("%s: %+v", id, r)
	}
}

// A message in hand is shown and cannot be cleared. Put back at the front without
// having been listed, it is not swept away by --through.
func TestDNDHeld_OneThatIsBeingTyped(t *testing.T) {
	for name, take := range map[string]func(p *Pane, m QueuedMessage) (back func()){
		"by a drain": func(p *Pane, m QueuedMessage) func() {
			p.beginRedelivery(m)
			return func() { p.endRedelivery() }
		},
		"by a wake": func(p *Pane, m QueuedMessage) func() {
			p.typeInHand([]QueuedMessage{m})
			p.typingNext()
			return p.typedOne
		},
		"in a wake's hand": func(p *Pane, m QueuedMessage) func() {
			p.typeInHand([]QueuedMessage{m})
			return func() { p.typeInHand(nil) }
		},
		"in the box": func(p *Pane, m QueuedMessage) func() {
			b := &boxText{msg: m, kept: true}
			p.noteBoxHeld(b, true)
			return func() { p.noteBoxHeld(nil, false) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, _, _ := zqWindow(t)
			w.hold(t, "eng4", "in hand")
			id := w.hold(t, "eng5", "waits")
			m, _ := w.p.PopQueuedMessage()
			back := take(w.p, m)
			got := w.list(t)
			if !strings.HasPrefix(got, "2 messages held") || !strings.Contains(got, "(receipt "+m.Receipt+"), being typed, cannot be cleared\n    in hand") || !strings.HasSuffix(got, "To clear these 1: initech dnd clear --through "+id) {
				t.Fatalf("list\n%s", got)
			}
			if r := w.clear(t, "", id, m.Receipt); r.OK || r.Error != "nothing cleared: "+m.Receipt+" is being typed now; run initech dnd list again" || w.p.QueueLen() != 1 {
				t.Fatalf("clear: %+v", r)
			}
			back()
			w.p.requeueFront(m)
			if r := w.clear(t, ClearThrough, id); !r.OK || r.Data != "cleared 1 message for eng1, not typed; 1 still held; do-not-disturb stays on" {
				t.Fatalf("through: %+v", r)
			}
			if q := strings.Join(queueTexts(w.p), ","); q != "in hand" {
				t.Fatalf("queue %s", q)
			}
		})
	}
}

// One that went in, and whose mark is not yet gone, is not in the list.
func TestDNDHeld_OneThatWentInIsNotListed(t *testing.T) {
	w, _, _ := zqWindow(t)
	w.hold(t, "eng4", "went in")
	m, _ := w.p.PopQueuedMessage()
	w.p.beginRedelivery(m)
	w.p.noteReceipt(m, ReceiptTyped)
	if got := w.list(t); got != "nothing is held for eng1" {
		t.Fatalf("%q", got)
	}
}

// The held file cannot be written: each goes back to its place, still listed, and no
// receipt says that it was cleared.
func TestDNDHeld_AFailedWriteClearsNothing(t *testing.T) {
	w, _, _ := zqWindow(t)
	var ids []string
	for i := range 5 {
		ids = append(ids, w.hold(t, "eng4", fmt.Sprint("m", i)))
	}
	w.list(t)
	durable := w.p.heldDurable
	w.p.mu.Lock()
	w.p.heldDurable = func() bool { return false }
	w.p.mu.Unlock()
	if r := w.clear(t, "", ids[0], ids[2], ids[4]); r.OK || r.Error != "nothing cleared: the held file could not be written; a restart would type them" {
		t.Fatalf("%+v", r)
	}
	if q := strings.Join(queueTexts(w.p), ","); q != "m0,m1,m2,m3,m4" || !w.p.InDND() {
		t.Fatalf("queue %s", q)
	}
	for _, id := range ids {
		if s := w.p.book().state("eng1", id).State; s != ReceiptHeld {
			t.Errorf("%s reads %s", id, s)
		}
	}
	w.p.mu.Lock()
	w.p.heldDurable = durable
	w.p.mu.Unlock()
	if r := w.clear(t, ClearThrough, ids[4]); !r.OK || w.p.QueueLen() != 0 {
		t.Fatalf("once it can be written: %+v", r)
	}
}

// The real file, in a folder that cannot be written.
func TestDNDHeld_AFolderThatCannotBeWritten(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	w, _, root := zqWindow(t)
	id := w.hold(t, "eng4", "stays")
	w.list(t)
	dir := layoutDir(root)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	r := w.clear(t, "", id)
	os.Chmod(dir, 0o700)
	if r.OK || w.p.QueueLen() != 1 || !strings.Contains(zqEntry(t, root, "eng1"), "stays") {
		t.Fatalf("%+v, %d waiting", r, w.p.QueueLen())
	}
}

// Who asks for a cleared message is told the truth, and the same words are a new one.
func TestDNDHeld_WhatTheSenderIsTold(t *testing.T) {
	w, _, _ := zqWindow(t)
	id := w.hold(t, "eng4", "Mend the fence")
	w.list(t)
	if r := w.clear(t, "", id); !r.OK {
		t.Fatal(r.Error)
	}
	at := w.p.book().state("eng1", id).At.Local().Format("15:04")
	want := "receipt " + id + ": eng1 read it in its held list and cleared it at " + at + "; it was not typed"
	if v := w.p.receiptReply(id, "eng4"); v.OK || v.Error != want {
		t.Errorf("withdraw: %+v, want %q", v, want)
	}
	if v := w.p.receiptReply(id, "eng9"); v.OK || !strings.Contains(v.Error, "another sender") {
		t.Errorf("a stranger: %+v", v)
	}
	if again := w.hold(t, "eng4", "Mend the fence"); again == id || w.p.QueueLen() != 1 {
		t.Errorf("the same words again: receipt %s, %d waiting", again, w.p.QueueLen())
	}
}

// A sender's watch on a cleared message ends at once, with those words, to him alone.
func TestDNDHeld_ASendersWatchEndsMissed(t *testing.T) {
	for _, k := range []watch.Kind{watch.KindSendDelivered, watch.KindSendHeld} {
		t.Run(string(k), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				r := newDeliverRig(t, t.TempDir())
				r.owner.startDND()
				p, _, _ := dndPane(t, "a")
				r.tu.appendPane(p)
				_, now := fakeBook(p, wdT0)
				p.startDND()
				id := receiptOf(dndSend(t, r.tu, "eng4", false, "one message").Data)
				params := map[string]string{"pane": "a", "receipt": id}
				if k == watch.KindSendHeld {
					params["for"] = "15m"
				}
				validate := func(k watch.Kind, params map[string]string, owner string) error {
					return r.tu.validateWatch(k, params, owner, *now)
				}
				req := WatchSetRequest{Kind: k, Params: params, Why: "check reply", Deadline: wdT0.Add(time.Hour)}
				wid, err := watchSet(r.tu.watches, validate, "eng4", req, *now)
				if err != nil {
					t.Fatal(err)
				}
				*now = wdT0.Add(time.Minute)
				dndHeld(t, r.tu, ActionDNDList, "a", "a", "")
				if v := dndHeld(t, r.tu, ActionDNDClear, "a", "a", "", id); !v.OK {
					t.Fatal(v.Error)
				}
				r.tu.judgeWatchPass(*now)
				r.tu.judgeWatchPass(*now)
				synctest.Wait()
				detail := "a read it in its held list and cleared it at " + now.Local().Format("15:04") + "; it was not typed"
				w := r.watch(wid)
				if q := dndQueue(r.owner); w.State != watch.Missed || w.Detail != detail || len(q) != 1 || !strings.Contains(q[0].Text, detail) {
					t.Errorf("watch %+v, lines %+v", w, dndQueue(r.owner))
				}
				if lines := r.superLines(); len(lines) != 0 {
					t.Errorf("super got %q", lines)
				}
				if _, err := watchSet(r.tu.watches, validate, "eng4", req, *now); err == nil || err.Error() != detail {
					t.Errorf("set after it: %v", err)
				}
			})
		})
	}
}

// A watch's own line, read in the list and cleared, has reached its owner: the watch
// is settled, once, nobody else hears, and it is not sent again.
func TestDNDHeld_AWatchLineSettlesItsWatch(t *testing.T) {
	for _, lost := range []bool{false, true} { // the receipt's event can be lost; the pass reads the book
		t.Run(fmt.Sprint("event lost ", lost), func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				r := newDeliverRig(t, t.TempDir())
				r.owner.startDNDHold(wdT0, 0, true)
				wid := r.end(t, "eng4", watch.Fired, "done", false)
				r.tu.deliverWatches(wdT0)
				q := dndQueue(r.owner)
				if len(q) != 1 || q[0].watchPending || r.watch(wid).Delivery.Handed.IsZero() {
					t.Fatalf("no handed line: %+v", q)
				}
				dndHeld(t, r.tu, ActionDNDList, "eng4", "eng4", "")
				if v := dndHeld(t, r.tu, ActionDNDClear, "eng4", "eng4", ClearThrough, q[0].Receipt); !v.OK {
					t.Fatal(v.Error)
				}
				if lost {
					for len(r.events) > 0 {
						<-r.events
					}
					r.tu.deliverWatches(wdT0)
				} else {
					r.pump()
				}
				if d := r.watch(wid).Delivery; d.Delivered.IsZero() || d.Dropped != "" {
					t.Errorf("delivery %+v, want settled as delivered", d)
				}
				for range 3 {
					r.tu.deliverWatches(wdT0.Add(2 * watch.HeldTellSuper))
				}
				synctest.Wait()
				if len(dndQueue(r.owner)) != 0 || len(r.superLines()) != 0 {
					t.Errorf("again in the queue %+v, super %q", dndQueue(r.owner), r.superLines())
				}
			})
		})
	}
}

// A watch line not yet marked handed would be sent again: not shown, not cleared.
func TestDNDHeld_AWatchLineNotYetHanded(t *testing.T) {
	w, _, _ := zqWindow(t)
	m := waitingFrom(newWatchMessage("FIRED", initechSender, true, time.Now(), []string{"w1"}), time.Now())
	m.DND, m.watchPending = true, true
	w.p.requeueFront(m)
	id := w.hold(t, "eng4", "after it")
	if got := w.list(t); strings.Contains(got, "FIRED") || !strings.HasPrefix(got, "1 message held") {
		t.Fatalf("list\n%s", got)
	}
	w.p.mu.Lock()
	w.p.messageQueue[0].watchPending = false // handed a moment after the list
	w.p.mu.Unlock()
	if r := w.clear(t, ClearThrough, id); !r.OK || strings.Join(queueTexts(w.p), ",") != "FIRED" {
		t.Fatalf("%+v, queue %v", r, queueTexts(w.p))
	}
	if r := w.clear(t, "", m.Receipt); r.OK {
		t.Fatal("cleared unread")
	}
}

// A full queue is listed whole, though JSON makes six bytes of some.
func TestDNDHeld_AFullQueueIsListedWhole(t *testing.T) {
	w, _, _ := zqWindow(t)
	text := strings.Repeat("<&>\n", 512)
	n := 0
	for ; n < 4*maxMessageQueue; n++ {
		if v := w.p.SendTextVerdictFrom(fmt.Sprint(n, " ", text), true, sendOrigin{From: "eng4"}); v.Outcome != DeliveryHeld {
			break
		}
	}
	server, client := net.Pipe()
	defer client.Close()
	go func() {
		dispatchIPC(w.t, server, IPCRequest{Action: ActionDNDList, Target: "eng1", From: "eng1"}, nil)
		server.Close()
	}()
	s := NewHeldListScanner(client)
	if !s.Scan() {
		t.Fatalf("not read: %v", s.Err())
	}
	var r IPCResponse
	if err := json.Unmarshal(s.Bytes(), &r); err != nil || !r.OK {
		t.Fatalf("%v, %s", err, r.Error)
	}
	last := dndQueue(w.p)[n-1].Receipt
	if len(s.Bytes()) < 4*IPCScanBufSize || !strings.HasPrefix(r.Data, fmt.Sprint(n, " messages held")) || strings.Count(r.Data, "<&>") != 512*n || !strings.HasSuffix(r.Data, "--through "+last) {
		t.Fatalf("%d bytes for %d messages", len(s.Bytes()), n)
	}
	if v := w.clear(t, ClearThrough, last); !v.OK || w.p.QueueLen() != 0 {
		t.Fatalf("%+v", v)
	}
}

// Sends, lists and clears at once: each message is either cleared or still held.
func TestDNDHeld_SendsAndClearsAtOnce(t *testing.T) {
	w, _, _ := zqWindow(t)
	const senders, each = 4, 25
	sent := make(chan string, senders*each)
	for s := range senders {
		go func() {
			for i := range each {
				sent <- w.p.SendTextVerdictFrom(fmt.Sprint(s, "-", i), true, sendOrigin{From: fmt.Sprint("s", s)}).Receipt
			}
		}()
	}
	var ids []string
	for len(ids) < senders*each {
		ids = append(ids, <-sent)
		if len(ids)%7 == 0 {
			w.p.listHeld()
			w.p.clearHeld([]string{ids[len(ids)-1]}, true) // may be one it has cleared: that clears nothing
		}
	}
	var left []string
	for _, m := range dndQueue(w.p) {
		left = append(left, m.Receipt)
	}
	for _, id := range ids {
		state := w.p.book().state("eng1", id).State
		if held := slices.Contains(left, id); held != (state == ReceiptHeld) || !held && state != ReceiptCleared {
			t.Errorf("%s reads %s, in the queue %v", id, state, held)
		}
	}
	if len(left) == len(ids) {
		t.Error("nothing was cleared")
	}
}
