package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// setSendFrom names whose message an inner step of the send path is typing,
// for a test that calls that step alone.
func (p *Pane) setSendFrom(from string) {
	if from == "" {
		p.setSending(nil)
		return
	}
	p.setSending(&Message{From: from, Receipt: newAgentReceipt()})
}

// made is a message a test builds by hand: with a receipt, as every one has.
func made(m Message) *Message {
	if m.Receipt == "" {
		m.Receipt = newAgentReceipt()
	}
	return &m
}

// A message is made in one place when it arrives and in one when held mail is
// read back, and only there gets a receipt. Everything else points at it.
func TestCensus_AMessageIsMadeOnce(t *testing.T) {
	makes := map[string]bool{
		"newWatchMessage":         true,
		"restoredMessage":         true,
		"pendingSubmit.message()": true, // Claude's record, until it points too
	}
	mints := map[string]bool{"newWatchMessage": true, "restoredMessage": true}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			where := fn.Name.Name
			if name == "withheld_submit.go" && where == "message" {
				where = "pendingSubmit.message()"
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.CompositeLit:
					if id, ok := v.Type.(*ast.Ident); ok && id.Name == "QueuedMessage" && len(v.Elts) > 0 {
						since := false
						for _, e := range v.Elts {
							if kv, ok := e.(*ast.KeyValueExpr); ok {
								key, _ := kv.Key.(*ast.Ident)
								since = since || key != nil && key.Name == "Since"
							}
						}
						if !since {
							t.Errorf("%s: %s puts a message in a queue without saying since when it waits", name, where)
						}
					}
					if id, ok := v.Type.(*ast.Ident); ok && id.Name == "Message" {
						seen[where] = true
						if !makes[where] {
							t.Errorf("%s: %s makes a second object for a message; point at the one there is", name, where)
						}
					}
				case *ast.CallExpr:
					if id, ok := v.Fun.(*ast.Ident); ok && id.Name == "newAgentReceipt" && !mints[where] {
						t.Errorf("%s: %s gives a message another receipt", name, where)
					}
				case *ast.AssignStmt:
					for _, l := range v.Lhs {
						if s, ok := l.(*ast.SelectorExpr); ok && messageOwner(s.X) && ownField[s.Sel.Name] {
							t.Errorf("%s: %s changes %s of a message that is made", name, where, s.Sel.Name)
						}
					}
				}
				return true
			})
		}
	}
	for where := range makes {
		if !seen[where] {
			t.Errorf("%s makes no message any more; take it off the list", where)
		}
	}
}

var ownField = map[string]bool{"Text": true, "From": true, "Receipt": true, "Enter": true, "Arrived": true, "WatchIDs": true}

// messageOwner reports whether x is named as this package names a message or a
// queue entry: m, msg, b.msg, msgs[i].
func messageOwner(x ast.Expr) bool {
	switch v := x.(type) {
	case *ast.Ident:
		return v.Name == "m" || v.Name == "msg"
	case *ast.SelectorExpr:
		return v.Sel.Name == "msg" || v.Sel.Name == "Message"
	case *ast.IndexExpr:
		return messageOwner(v.X) || func() bool { id, ok := v.X.(*ast.Ident); return ok && id.Name == "msgs" }()
	}
	return false
}

// Mail waited forty minutes for a parked Claude agent. It wakes at a dialog,
// and the mail is held again, now for the dialog: it has its full wait there,
// whatever the message's age.
func TestHold_OldMailAtADialogWaitsAnew(t *testing.T) {
	p := newEmuPane("eng2", 80, 24)
	p.alive = true
	r, w := memPipe(t)
	defer r.Close()
	p.ptmx = w
	defer p.emu.Close()
	p.receipts = newReceiptBook()
	lvxwPaint(p, []string{"", "Do you want to proceed?", "❯ 1. Yes", "  2. No", "", "Enter to confirm · Esc to cancel"})
	now := time.Now()
	old := now.Add(-40 * time.Minute)
	m := made(Message{Text: "do the task", From: "super", Enter: true, Arrived: old})
	if v := (&TUI{}).injectText(p, waitingFrom(m, old)); v.Outcome != DeliveryDeferred && v.Outcome != DeliveryHeld {
		t.Fatalf("answer %+v", v)
	}
	if n := p.resolveHeldMail(now.Add(heldMessageDeadline - time.Minute)); n != 0 || p.QueuedMessageCount() != 1 {
		t.Fatalf("given up %d before its ten minutes at the dialog, %d waiting", n, p.QueuedMessageCount())
	}
	if q := p.messageQueue[0]; q.Message != m {
		t.Error("held again, it is another message")
	}
	if n := p.resolveHeldMail(now.Add(heldMessageDeadline + time.Minute)); n != 1 {
		t.Fatalf("given up %d after its ten minutes, want 1", n)
	}
}

// A person's paste from another window is typed inside a running send. The
// send still knows whose message it types.
func TestSending_APasteInsideASendKeepsItsMessage(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		m := newMessage(boxNote, "eng1", true)
		s.p.sendMu.Lock()
		defer s.p.sendMu.Unlock()
		restore := s.p.setSending(m)
		s.p.deliverCleanLocked("pasted", false, false, sendOrigin{From: operatorSender})
		if got := s.p.beingSent(boxNote, true); got != m {
			t.Fatalf("after the paste the send types a message of %q", got.From)
		}
		restore()
		if s.p.sending != nil {
			t.Fatal("after the send a message is still named")
		}
	})
}

// The five minutes at a box that never reads empty, and the time in the held
// file, are those of this hold too.
func TestHold_TheBoxLimitAndTheFileCountThisHold(t *testing.T) {
	sendBubble(t, func(t *testing.T) {
		s := newBoxSeat(t, "codex")
		now := time.Now()
		m := made(Message{Text: boxNote, From: "eng1", Enter: true, Arrived: now.Add(-40 * time.Minute)})
		q := waitingFrom(m, now)
		q.HeldForAgent = true
		s.p.mu.Lock()
		s.p.messageQueue = []QueuedMessage{q}
		s.p.boxWaitSince = now.Add(-time.Hour)
		s.p.mu.Unlock()
		if e := s.p.heldSnapshot(); len(e) != 1 || !e[0].Time.Equal(now) {
			t.Fatalf("the held file says %+v, want since %v", e, now)
		}
		if n := s.p.endEmptyBoxHolds(now.Add(emptyBoxHoldBound - time.Second)); n != 0 {
			t.Fatal("given up before its five minutes")
		}
		if n := s.p.endEmptyBoxHolds(now.Add(emptyBoxHoldBound)); n != 1 {
			t.Fatal("not given up after its five minutes")
		}
	})
}
