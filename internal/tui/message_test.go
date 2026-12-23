package tui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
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

var ownField = map[string]bool{"Text": true, "From": true, "Receipt": true, "Enter": true, "Time": true, "WatchIDs": true}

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
