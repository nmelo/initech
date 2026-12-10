package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ini-x8qm: the pane key. The rig key file, the rule that consults a key only
// on an orphaned chain, the pane environment, and the key never printed.

// keyChain is a process table for walkAncestry: each pid's parent, and the
// pids that run initech.
type keyChain struct {
	parent  map[int]int
	initech map[int]bool
}

func (c keyChain) parentOf(pid int) (int, error) { return c.parent[pid], nil }
func (c keyChain) isInitech(pid int) (bool, error) {
	return c.initech[pid], nil
}

// A rig key is made once, mode 0600, and read back the same; a damaged file
// is set aside with one log line that holds no key, and a new key is made.
func TestPaneKey_TheRigKeyIsMadeOnceKeptAndReplacedWhenDamaged(t *testing.T) {
	logs := captureLogs(t)
	root := tempProjectRoot(t)
	path := filepath.Join(layoutDir(root), paneKeyFileWindowOne)
	first, err := loadOrCreatePaneKey(path, asideT0)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file %v %v, want mode 0600", info, err)
	}
	again, err := loadOrCreatePaneKey(path, asideT0)
	if err != nil || again.paneKeyFor("eng1") != first.paneKeyFor("eng1") {
		t.Fatalf("the key changed across a reload: %v", err)
	}
	if err := os.WriteFile(path, []byte("not a key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh, err := loadOrCreatePaneKey(path, asideT0)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.paneKeyFor("eng1") == first.paneKeyFor("eng1") {
		t.Error("a damaged file kept the old key")
	}
	if _, err := os.Stat(path + ".bad-" + asideT0.UTC().Format("20060102T150405Z")); err != nil {
		t.Errorf("the damaged file was not set aside: %v", err)
	}
	out := logs.String()
	if !strings.Contains(out, "set aside") {
		t.Errorf("no set-aside line in the log:\n%s", out)
	}
	for _, k := range []*rigPaneKey{first, fresh} {
		if strings.Contains(out, k.paneKeyFor("eng1")) || strings.Contains(out, string(k.secret)) {
			t.Error("the log prints a key") // AC10
		}
	}
}

// Keys differ between agents and between rigs, and match only their own.
func TestPaneKey_AKeyMatchesOnlyItsAgentInItsRig(t *testing.T) {
	a, b := &rigPaneKey{secret: []byte("rig-a")}, &rigPaneKey{secret: []byte("rig-b")}
	if !a.matches(a.paneKeyFor("eng1"), "eng1") {
		t.Fatal("a key does not match its own agent")
	}
	for name, ok := range map[string]bool{
		"another agent":      a.matches(a.paneKeyFor("eng2"), "eng1"),
		"another rig":        b.matches(a.paneKeyFor("eng1"), "eng1"),
		"an empty key":       a.matches("", "eng1"),
		"a key cut in half":  a.matches(a.paneKeyFor("eng1")[:32], "eng1"),
		"another agent here": a.matches(a.paneKeyFor("eng1"), "eng2"),
	} {
		if ok {
			t.Errorf("%s matched", name)
		}
	}
}

// pm's condition 1: the key counts only when the walk ends at PID 1 with no
// initech process in it. Under another initech (another rig's or window's
// pane) a valid key is refused; an orphaned chain with it is accepted.
func TestPaneKey_TheKeyCountsOnlyOnAnOrphanedChain(t *testing.T) {
	k := &rigPaneKey{secret: []byte("rig-a")}
	key, names := k.paneKeyFor("eng1"), []string{"eng1"}
	underInitech := keyChain{parent: map[int]int{100: 200, 200: 300, 300: 1}, initech: map[int]bool{300: true}}
	id, end := walkAncestry(100, nil, underInitech.parentOf, underInitech.isInitech)
	if end != walkOtherInitech {
		t.Fatalf("end %v, want walkOtherInitech", end)
	}
	if _, err := identityFrom(id, end, key, names, k); err == nil || strings.Contains(err.Error(), key) {
		t.Errorf("a valid key under another initech: %v, want refused without the key", err)
	}
	orphan := keyChain{parent: map[int]int{100: 200, 200: 1}, initech: map[int]bool{100: true}} // the caller itself may be the initech CLI
	id, end = walkAncestry(100, nil, orphan.parentOf, orphan.isInitech)
	if end != walkOrphan {
		t.Fatalf("end %v, want walkOrphan", end)
	}
	if got, err := identityFrom(id, end, key, names, k); err != nil || got.agent != "eng1" {
		t.Errorf("an orphaned chain with eng1's key: %v %v, want eng1", got, err)
	}
}

// Feed-it-nothing: an in-tree call is decided by the walk and never asks for
// a key (no rig key at all here); a chain that cannot be read proves nothing.
func TestPaneKey_AnInTreeCallNeedsNoKey(t *testing.T) {
	inTree := keyChain{parent: map[int]int{100: 50, 50: 40, 40: 1}, initech: map[int]bool{40: true}}
	panes := []connPaneProcess{{pid: 50, identity: connIdentity{agent: "eng1"}}}
	id, end := walkAncestry(100, panes, inTree.parentOf, inTree.isInitech)
	if got, err := identityFrom(id, end, "", []string{"eng1"}, nil); end != walkPane || err != nil || got.agent != "eng1" {
		t.Errorf("in-tree: %v %v %v, want eng1 by the walk", end, got, err)
	}
	lost := keyChain{parent: map[int]int{100: 100}}
	if _, end := walkAncestry(100, nil, lost.parentOf, lost.isInitech); end != walkLost {
		t.Errorf("a cycle ended %v, want walkLost", end)
	}
}

// Every pane gets its key in its environment; a serve replaces a pushed one.
func TestPaneKey_EveryPaneGetsItsKeyAndAServeReplacesAPushedOne(t *testing.T) {
	k := &rigPaneKey{secret: []byte("rig-a")}
	prev := currentPaneKey()
	setProcessPaneKey(k)
	t.Cleanup(func() { setProcessPaneKey(prev) })
	want := paneKeyEnv + "=" + k.paneKeyFor("eng1")
	env := agentIdentityEnv("eng1", "/tmp/s")
	if !containsString(env, want) {
		t.Errorf("pane env %v lacks the pane key", env)
	}
	pushed := withServeIdentity([]string{paneKeyEnv + "=pushed", "X=1"}, "eng1", "/tmp/s")
	if containsString(pushed, paneKeyEnv+"=pushed") || !containsString(pushed, want) {
		t.Errorf("serve env %v: the pushed key is kept or the serve's missing", pushed)
	}
}

// pm's Codex ruling: Codex gets the key only from its environment; its
// argv never carries it (argv is readable by every process).
func TestPaneKey_CodexArgvNeverCarriesTheKey(t *testing.T) {
	k := &rigPaneKey{secret: []byte("rig-a")}
	key := k.paneKeyFor("eng1")
	env := append(agentIdentityEnvFor("eng1", "/tmp/s"), paneKeyEnv+"="+key)
	argv, err := codexGuardArgv([]string{"codex", "--model", "x"}, env)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(argv, " "), key) || strings.Contains(strings.Join(argv, " "), paneKeyEnv) {
		t.Errorf("codex argv carries the key: %q", argv)
	}
}

// agentIdentityEnvFor is the identity env with no process key, for the Codex
// test's base.
func agentIdentityEnvFor(name, sock string) []string {
	prev := currentPaneKey()
	setProcessPaneKey(nil)
	defer setProcessPaneKey(prev)
	return agentIdentityEnv(name, sock)
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// AC11, new CLI against an older window: the window's decode ignores a field
// it does not know, so pane_key is dropped and the walk alone decides, as
// today. An older window decodes into IPCRequest with plain json.Unmarshal,
// as this one does (ipc.go handleIPCConn).
func TestPaneKey_AnOlderWindowIgnoresTheField(t *testing.T) {
	type olderRequest struct {
		Action string   `json:"action"`
		Target string   `json:"target"`
		Items  []string `json:"items,omitempty"`
	}
	raw, _ := json.Marshal(IPCRequest{Action: "strip", Target: "eng1", Items: []string{"a"}, PaneKey: "k"})
	var old olderRequest
	if err := json.Unmarshal(raw, &old); err != nil || old.Action != "strip" || old.Target != "eng1" {
		t.Errorf("an older window's decode: %+v %v", old, err)
	}
}

// AC11, older CLI against a new window: no key is sent, so an orphaned
// caller is refused as today, by the walk alone, and the line says why.
func TestPaneKey_AnOlderCLIGetsTheWalkAlone(t *testing.T) {
	k := &rigPaneKey{secret: []byte("rig-a")}
	if _, err := identityFrom(connIdentity{}, walkOrphan, "", []string{"eng1"}, k); err == nil ||
		!strings.Contains(err.Error(), connIdentityRule) || !strings.Contains(err.Error(), "sent no pane key") {
		t.Errorf("no key on an orphaned chain: %v, want today's refusal with why", err)
	}
}

// The refusal lines never print a key (AC10).
func TestPaneKey_NoRefusalPrintsAKey(t *testing.T) {
	k := &rigPaneKey{secret: []byte("rig-a")}
	other := (&rigPaneKey{secret: []byte("rig-b")}).paneKeyFor("eng1")
	for _, end := range []walkEnd{walkLost, walkOrphan, walkOtherInitech} {
		if _, err := identityFrom(connIdentity{}, end, other, []string{"eng1"}, k); err == nil || strings.Contains(err.Error(), other) {
			t.Errorf("end %v: %v", end, err)
		}
	}
}
