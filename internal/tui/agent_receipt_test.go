package tui

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/watch"
)

// Watch the ID printed by send, without a restart or any receipt events.
func TestAgentHoldWatches(t *testing.T) {
	for _, tc := range []struct{ name, family, capture, action, reason string }{
		{"CodexAfter", "codex", "local-codex-0170-busy", "send_after", "running task"},
		{"AgyAfter", "generic", "local-agy-1511-busy", "send_after", "running task"},
		{"Dialog", "generic", "local-agy-1511-model-menu", "send", "at a dialog"},
		{"Draft", "codex", "local-codex-0170-draft", "send", "empty input box"},
		{"Starting", "codex", "", "send", "empty input box"},
		{"GrokWorking", "grok", "local-grok-w100-busy", "send", "running task"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				screen := ""
				if tc.capture != "" {
					screen = agentCapture(t, tc.capture)
				}
				var app *TUI
				var p *Pane
				var child *pkinFake
				if tc.family == "grok" {
					app, p, child = grokRig(t, screen)
				} else {
					app, p, child = agentCaptureRig(t, tc.family, screen)
				}
				p.startedAt = time.Now()
				_, now := fakeBook(p, time.Now())
				const body = "Check the reply"
				reply := narrowSend(t, app, p, tc.action, body)
				id := receiptOf(reply.Data)
				if !reply.OK || reply.Delivery != DeliveryHeld || !strings.Contains(reply.Data, tc.reason) || id == "" || p.QueueLen() != 1 {
					t.Fatalf("hold: %+v, queue %d", reply, p.QueueLen())
				}
				s := opsStore(t)
				for _, kind := range []watch.Kind{watch.KindSendHeld, watch.KindSendDelivered} {
					params := map[string]string{"pane": p.name, "receipt": id}
					if kind == watch.KindSendHeld {
						params["for"] = "10s"
					}
					req := WatchSetRequest{Kind: kind, Params: params, Why: "check reply", Deadline: now.Add(time.Minute)}
					if _, err := watchSet(s, app.watchValidate, "eng9", req, *now); err != nil {
						t.Errorf("%s: %v", kind, err)
					}
				}
				judgeWatches(s, app.watchWorld(*now), nil)
				if s.WaitingFor("eng9") != 2 {
					t.Fatalf("want both watches waiting: %+v", s.Snapshot(*now))
				}
				*now = now.Add(10 * time.Second)
				judgeWatches(s, app.watchWorld(*now), nil)
				if got := s.Owed(); len(got) != 1 || got[0].Kind != watch.KindSendHeld || got[0].State != watch.Fired || p.QueueLen() != 1 {
					t.Fatalf("still held: %+v, queue %d", got, p.QueueLen())
				}

				want, detail, writes := watch.Missed, "was withdrawn", ""
				if tc.action == "send_after" {
					paintAgentRelease(t, child, body)
					p.drainAgentQueue()
					want, detail, writes = watch.Fired, "was delivered", string(bracketedBody(body))+"\r"
				} else if v := narrowSend(t, app, p, "withdraw", id); !v.OK || v.Delivery != "withdrawn" {
					t.Fatalf("withdraw: %+v", v)
				}
				judgeWatches(s, app.watchWorld(*now), nil)
				if got := s.Owed(); len(got) != 2 || got[1].Kind != watch.KindSendDelivered || got[1].State != want || !strings.Contains(got[1].Detail, detail) {
					t.Errorf("want %s, %s: %+v", want, detail, got)
				}
				if got, _, _ := child.stream(); got != writes || p.QueueLen() != 0 {
					t.Errorf("writes %q, queue %d, want %q and empty", got, p.QueueLen(), writes)
				}
			})
		})
	}
}

func paintAgentRelease(t *testing.T, child *pkinFake, body string) {
	t.Helper()
	capture, prompt, hint := "local-codex-0170-idle", "› ", codexHint
	if child.p.agentReader() == agyReader {
		capture, prompt, hint = "local-agy-1511-idle", "> ", agyHint
	}
	idle := agentCapture(t, capture)
	child.shows = strings.Replace(idle, prompt+hint, prompt+body, 1)
	child.after = prompt + body + "\n\n" + idle
	child.paint(idle)
}

// The book rejects a late hold on an ended ID. Checking only the final
// state would therefore miss a window where the queue was visible first.
func TestAgentHoldBeforeRelease(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		_, p, child := agentCaptureRig(t, "codex", "")
		const body = "Ready to release"
		paintAgentRelease(t, child, body)
		p.receipts = newReceiptBook()
		done := make(chan struct{})
		startDrain := sync.OnceFunc(func() {
			attempt := make(chan bool)
			go func() {
				free := p.mu.TryLock()
				if free {
					p.mu.Unlock()
				}
				attempt <- free
				p.drainAgentQueue()
				close(done)
			}()
			if <-attempt {
				t.Error("release could take the queue before the book recorded the hold")
			}
		})
		// The first clock read is inside book.set, before it writes the entry.
		p.receipts.now = func() time.Time { startDrain(); return time.Now() }
		v := p.queueForWake(body, true, sendOrigin{From: "owner"})
		id := receiptOf(v.Reason)
		if v.Outcome != DeliveryHeld || p.book().state(p.name, id).State == ReceiptUnknown {
			t.Fatalf("hold did not register: %+v", v)
		}
		<-done
		got := p.book().state(p.name, id)
		if writes, _, _ := child.stream(); writes != string(bracketedBody(body))+"\r" || got.State != ReceiptTyped {
			t.Errorf("release wrote %q, receipt %+v", writes, got)
		}
	})
}

func TestAgentHoldAtLimit(t *testing.T) {
	p := &Pane{name: "seat", receipts: newReceiptBook()}
	if r, ok := p.book().lookup(p.name, "missing"); ok || r.State != ReceiptUnknown {
		t.Fatalf("empty book: %+v", r)
	}
	p.messageQueue = make([]QueuedMessage, maxMessageQueue-1)
	for i := range p.messageQueue {
		p.messageQueue[i].Message = made(Message{Text: "waiting"})
	}
	m := QueuedMessage{Message: made(Message{Text: "last", From: "owner", Time: opsT0})}
	first := p.holdAgentMessage(m, agentFrame{}, "busy")
	id := receiptOf(first.Reason)
	if first.Outcome != DeliveryHeld || id == "" || p.book().state(p.name, id).State != ReceiptHeld {
		t.Fatalf("last free place: %+v", first)
	}
	m.Message = made(Message{Receipt: "refused", Text: "last", From: "owner", Time: opsT0})
	v := p.holdAgentMessage(m, agentFrame{}, "busy")
	if v.Outcome != DeliveryNotDelivered || !strings.Contains(v.Reason, "its limit") || receiptOf(v.Reason) != "" || p.QueueLen() != maxMessageQueue {
		t.Fatalf("full queue: %+v, queue %d", v, p.QueueLen())
	}
	if _, ok := p.book().lookup(p.name, m.Receipt); ok || len(p.book().byID) != 1 {
		t.Fatalf("refused send left a receipt: %v", p.book().byID)
	}
}

func TestAgentReholdKeepsReceipt(t *testing.T) {
	p := NewParkedPane(PaneConfig{Name: "seat", AgentType: "codex"}, 10, 40)
	b, _ := fakeBook(p, opsT0)
	m := QueuedMessage{Message: made(Message{Receipt: "original", From: "owner", Time: opsT0.Add(-time.Minute)})}
	for _, state := range []string{ReceiptHeld, ReceiptTyped} {
		p.noteReceipt(m, state)
		v := p.queueForWake("message", true, sendOrigin{Msg: m.Message, From: m.From})
		q := p.DrainQueue()
		got := b.state(p.name, m.Receipt)
		if receiptOf(v.Reason) != m.Receipt || len(q) != 1 || q[0].Receipt != m.Receipt || q[0].From != m.From {
			t.Fatalf("re-hold of %s: %+v, queue %+v", state, v, q)
		}
		if got.From != m.From || !got.Since.Equal(m.Time) || got.State != state || len(b.byID) != 1 {
			t.Fatalf("re-hold of %s: %+v, queue %+v, receipt %+v", state, v, q, got)
		}
	}
}
