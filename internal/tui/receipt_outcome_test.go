package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/watch"
)

// A writer alone gives no delivery proof. For positive controls the child
// paints each actual paste, then empties the box when it receives Enter.
func confirmingPane(t *testing.T, name string) (*Pane, <-chan AgentEvent, func() string) {
	t.Helper()
	f := &pkinFake{after: "❯ ", takes: func(int) bool { return true }}
	typed := func() string { all, _, _ := f.stream(); return all }
	f.pasted = func() {
		all := typed()
		const start = "\x1b[200~"
		if i := strings.LastIndex(all, start); i >= 0 {
			f.body = strings.TrimSuffix(all[i+len(start):], "\x1b[201~")
		}
	}
	p, events := pkinSendRig(t, f)
	p.name, p.startupSettled = name, true
	endDrainsWithTest(t, p)
	return p, events, typed
}

// Hold the watch's own line so we can count and read it independently of
// the send it describes. Judge from the book without pumping receipt events.
func TestReceiptDrainWatch(t *testing.T) {
	for _, tc := range []struct {
		name, agentType, state, reason string
		superLines                     int
	}{
		{"Unconfirmed", config.AgentTypeOpenCode, "unconfirmed", openCodeUncheckedReason, 1},
		{"Unchecked", config.AgentTypeGeneric, "unchecked", uncheckedVerdictReason, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				logs := captureLogs(t)
				r := newDeliverRig(t, t.TempDir())
				r.owner.startDND()
				p, _, typed := dndPane(t, "a")
				p.agentType, p.noBracketedPaste = tc.agentType, true
				p.safeGo = func(run func()) { run() }
				r.tu.appendPane(p)
				b, now := fakeBook(p, wdT0)
				p.startDND()
				id := receiptOf(dndSend(t, r.tu, "eng4", false, "one message").Data)
				if id == "" || b.state("a", id).State != ReceiptHeld {
					t.Fatal("missing original hold")
				}
				req := WatchSetRequest{Kind: watch.KindSendDelivered, Params: map[string]string{"pane": "a", "receipt": id}, Why: "check reply", Deadline: wdT0.Add(time.Hour)}
				validate := func(k watch.Kind, params map[string]string, owner string) error {
					return r.tu.validateWatch(k, params, owner, *now)
				}
				wid, err := watchSet(r.tu.watches, validate, "eng4", req, *now)
				if err != nil {
					t.Fatal(err)
				}
				r.tu.judgeWatchPass(*now)
				if r.watch(wid).State != watch.Waiting {
					t.Fatal("ended before release")
				}
				*now = wdT0.Add(time.Minute)
				p.endDND(*now)
				synctest.Wait()
				got := b.state("a", id)
				if got.State != tc.state || got.Why != tc.reason || !got.At.Equal(*now) || got.From != "eng4" || len(b.ended) != 1 {
					t.Errorf("receipt %+v, ended %v, want %s with reason", got, b.ended, tc.state)
				}
				if strings.Count(typed(), "one message") != 1 || strings.Contains(logs.String(), "held message delivered") {
					t.Errorf("writes %q, log %s", typed(), logs.String())
				}
				r.tu.judgeWatchPass(*now)
				r.tu.judgeWatchPass(*now)
				synctest.Wait()
				w := r.watch(wid)
				detail := "your send to a ended " + tc.state + ": " + tc.reason + "; peek a"
				want := "[from initech, watch " + wid + "] MISSED: " + detail + " (check reply)"
				q := dndQueue(r.owner)
				if w.State != watch.Missed || w.Detail != detail || len(q) != 1 || q[0].Text != want {
					t.Errorf("watch %+v, lines %+v, want %q once", w, q, want)
				}
				if lines := r.superLines(); len(lines) != tc.superLines || (len(lines) > 0 && !strings.Contains(lines[0], detail)) {
					t.Errorf("super got %q, want %d lines", lines, tc.superLines)
				}
				rows := buildWatchesView([]watch.Watch{w}, r.tu.watchWorld(*now), func(string) bool { return false }, *now).ended
				if len(rows) != 1 || !strings.Contains(rows[0].deadline, "missed, "+tc.state) || strings.Contains(watchSegsText(rows[0].waitsFor), "delivered") {
					t.Errorf("window misstates outcome: %+v", rows)
				}
				if _, err := watchSet(r.tu.watches, validate, "eng4", req, *now); err == nil || err.Error() != detail || len(r.tu.watches.Snapshot(*now)) != 1 {
					t.Errorf("later set: %v", err)
				}
				if err := validate(req.Kind, req.Params, "other"); err == nil || !strings.Contains(err.Error(), "not yours") {
					t.Errorf("another sender learned the state: %v", err)
				}
				if v := p.receiptReply(id, "eng4"); v.OK || v.Error != "receipt "+id+" ended "+tc.state+": "+tc.reason+"; peek a, cannot withdraw" {
					t.Errorf("withdraw: %+v", v)
				}
				if v := p.receiptReply(id, "other"); v.OK || !strings.Contains(v.Error, "another sender") {
					t.Errorf("another sender withdrew: %+v", v)
				}
				next := newDeliverRigWith(t, r.root, r.lines, nil)
				next.tu.judgeWatchPass(*now)
				synctest.Wait()
				if back := next.watch(wid); back.Detail != detail || back.State != watch.Missed || len(next.superLines()) != tc.superLines {
					t.Errorf("after restart: %+v, super %q", back, next.superLines())
				}
				held := sendCheck{kind: watch.KindSendHeld}.Judge(w, r.tu.watchWorld(*now))
				if !held.Never || held.Detail != detail {
					t.Errorf("held-for verdict %+v", held)
				}
			})
		})
	}
}

func TestReceiptVerdicts(t *testing.T) {
	p := &Pane{name: "a", receipts: newReceiptBook()}
	p.settleReceipt(QueuedMessage{Message: &Message{}}, SendVerdict{})
	if len(p.book().byID) != 0 {
		t.Fatal("minted a receipt during settlement")
	}
	for outcome, want := range map[string]string{
		DeliveryDelivered: ReceiptTyped, DeliverySteered: ReceiptTyped, DeliveryQueued: ReceiptTyped,
		DeliveryHeld: ReceiptHeld, DeliveryDeferred: ReceiptHeld, DeliveryNotDelivered: ReceiptDropped,
		"": "unconfirmed", "future": "unconfirmed", DeliveryUnchecked: "unchecked", DeliveryUnconfirmed: "unconfirmed",
	} {
		m := QueuedMessage{Message: made(Message{Receipt: "r-" + outcome, From: "eng4"})}
		p.noteReceipt(m, ReceiptHeld)
		p.settleReceipt(m, SendVerdict{Outcome: outcome})
		p.noteReceipt(m, ReceiptHeld)
		got := p.book().state(p.name, m.Receipt)
		if got.State != want || (want == "unconfirmed" || want == "unchecked") && got.Why == "" {
			t.Errorf("verdict %q: %+v, want %s", outcome, got, want)
		}
	}
}

// The same retry can prove delivery before or after a watch pass. Only
// the former changes what the owner hears from that watch.
func TestReceiptLateProof(t *testing.T) {
	for _, when := range []string{"before", "after"} {
		t.Run(when, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				nma5Window(t, 300*time.Millisecond)
				f := &pkinFake{body: nma5Body, shows: "Loading conversation...", after: "Loading conversation...", takes: func(int) bool { return true }}
				p, events := pkinSendRig(t, f)
				f.paint(f.shows)
				b, now := fakeBook(p, wdT0)
				p.setSendFrom("eng4")
				_, id := p.enqueueHeldReceipt(f.body, true, sendAgainWhenDialog)
				p.setSendFrom("")
				tu := newTestTUI(p)
				s := opsStore(t)
				wid, err := s.Add(watch.Watch{Owner: "eng4", Kind: watch.KindSendDelivered, Params: map[string]string{"pane": p.name, "receipt": id}, Why: "read reply", Deadline: wdT0.Add(time.Hour)}, *now)
				if err != nil {
					t.Fatal(err)
				}
				p.drainModalQueue()
				if got := b.state(p.name, id); got.State != "unconfirmed" || got.Why == "" || xl9Pending(p) == nil {
					t.Errorf("before proof: %+v", got)
				}
				repaintReports(events)
				if when == "after" {
					judgeWatches(s, tu.watchWorld(*now), nil)
				}
				*now = wdT0.Add(time.Minute)
				f.paint("❯ " + f.body)
				p.maybeRetryWithheldSubmit()
				p.maybeRetryWithheldSubmit()
				reports := repaintReports(events)
				if len(reports) != 1 || reports[0].From != "eng4" || !strings.Contains(reports[0].ToSender, id) || f.enters.Load() != 2 {
					t.Errorf("late reports %+v, Enters %d", reports, f.enters.Load())
				}
				// A retry can win sendMu before the drain publishes its verdict.
				p.settleReceipt(QueuedMessage{Message: made(Message{Receipt: id})}, SendVerdict{Outcome: DeliveryUnconfirmed, Reason: "old verdict"})
				got := b.state(p.name, id)
				if got.State != ReceiptTyped || got.Why != "" || got.From != "eng4" || !got.At.Equal(*now) || len(b.ended) != 1 {
					t.Errorf("late receipt %+v, ends %v", got, b.ended)
				}
				judgeWatches(s, tu.watchWorld(*now), nil)
				judgeWatches(s, tu.watchWorld(*now), nil)
				ws := s.Owed()
				if len(ws) != 1 || ws[0].ID != wid {
					t.Fatalf("owed %+v", ws)
				}
				if when == "before" {
					if ws[0].State != watch.Fired || !strings.Contains(ws[0].Detail, "delivered after the box repainted") {
						t.Errorf("waiting watch %+v", ws[0])
					}
				} else if ws[0].State != watch.Missed || !strings.Contains(ws[0].Detail, "ended unconfirmed") {
					t.Errorf("ended watch changed: %+v", ws[0])
				}
			})
		})
	}
}

// These are receipts for the watch notifications themselves. Ten actual
// drains, including a lost event, must cause neither a resend nor an alarm.
func TestReceiptWatchRestart(t *testing.T) {
	for _, tc := range []struct{ family, state string }{
		{config.AgentTypeOpenCode, "unconfirmed"},
		{config.AgentTypeGeneric, "unchecked"},
	} {
		t.Run(tc.family, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				root := t.TempDir()
				r := newDeliverRig(t, root)
				r.owner.agentType, r.owner.noBracketedPaste = tc.family, true
				r.owner.safeGo = func(run func()) { run() }
				b, now := fakeBook(r.owner, wdT0)
				var first watch.Watch
				for i := range 10 {
					id := r.end(t, "eng4", watch.Fired, "its deadline came", false)
					r.tu.deliverWatches(*now)
					synctest.Wait()
					if i == 0 {
						// No receipt event reaches window 1. Reconcile on a pass.
						r.tu.judgeWatchPass(*now)
						first = r.watch(id)
					} else {
						r.pump()
					}
					w := r.watch(id)
					mark, where := watchLine(w, r.tu.watchWorld(*now), false)
					if w.Delivery.Dropped == "" || !w.Delivery.Delivered.IsZero() || mark != tc.state || !strings.Contains(where, tc.state) || strings.Contains(where, "dropped") {
						t.Fatalf("line %d: %+v, window %q %q", i, w.Delivery, mark, where)
					}
				}
				r.tu.deliverWatches(now.Add(watch.HeldTellSuper))
				synctest.Wait()
				if n := strings.Count(r.typed(), "[from initech, watch "); n != 10 || len(r.superLines()) != 0 {
					t.Errorf("sent %d, super got %q", n, r.superLines())
				}
				next := newDeliverRigWith(t, root, r.lines, nil)
				next.tu.judgeWatchPass(*now)
				synctest.Wait()
				back := next.watch(first.ID)
				if back.Delivery.Dropped != first.Delivery.Dropped || !back.Delivery.Delivered.IsZero() || next.typed() != "" || len(next.superLines()) != 0 {
					t.Errorf("restart: %+v, typed %q, super %q", back, next.typed(), next.superLines())
				}
				// Back in the original session, proof on the same receipt
				// completes that line without sending it again.
				*now = now.Add(time.Minute)
				proof, _ := b.set("eng4", first.Delivery.Receipt, initechSender, "withheld", ReceiptTyped, "", *now)
				r.tu.watchReceiptChanged(proof)
				d := r.watch(first.ID).Delivery
				if d.Dropped != "" || !d.Delivered.Equal(*now) || len(r.tu.watches.Owed()) != 0 {
					t.Errorf("late proof: %+v", d)
				}
			})
		})
	}
}

// A reader may lose sight of a watch line after the paste. The generic
// release report would address "initech", which routes back to super.
func TestReceiptAgentNotification(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		nma5Window(t, 300*time.Millisecond)
		idle := agentCapture(t, "local-codex-0170-idle")
		_, p, f := agentCaptureRig(t, "codex", idle)
		f.shows = idle
		events := make(chan AgentEvent, 12)
		p.eventCh = events
		p.receipts = newReceiptBook()
		tu := newTestTUI(p, testPane("super"))
		lines := recordInitechLines(t)
		for _, m := range []QueuedMessage{
			{Message: made(Message{Text: "watch line", Enter: true, From: initechSender, WatchIDs: []string{"w1"}})},
			{Message: made(Message{Text: "ordinary message", Enter: true, From: "super"})},
		} {
			_, id := p.enqueueReceipt(m, sendAgainWhenTurnEnds)
			p.drainAgentQueue()
			synctest.Wait()
			// Never seen in the box: it is looked for until the wait is over.
			for range int(emptyBoxHoldBound/time.Second) + 60 {
				time.Sleep(time.Second)
				p.tendBoxText()
			}
			if got := p.book().state(p.name, id); got.State != ReceiptDropped || got.Why == "" {
				t.Fatalf("no echo, receipt %+v", got)
			}
			for len(events) > 0 {
				tu.handleAgentEvent(<-events)
			}
			synctest.Wait()
			if len(m.WatchIDs) > 0 && len(lines.all()) != 0 {
				t.Errorf("notification alarmed super: %q", lines.all())
			}
		}
		if got := lines.all(); len(got) != 1 || !strings.HasPrefix(got[0], "super|") || !strings.Contains(got[0], "never showed in eng2's box") {
			t.Errorf("only the ordinary sender should hear: %q", got)
		}
	})
}
