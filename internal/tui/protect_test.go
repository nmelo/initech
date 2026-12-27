package tui

import (
	"strings"
	"testing"
)

func protectRig(t *testing.T) (*TUI, *Pane) {
	t.Helper()
	p := testPane("eng1")
	ui := newTestTUI(p, testPane(superPaneName))
	ui.projectRoot = t.TempDir()
	return ui, p
}

func protectAs(ui *TUI, target, text string) (string, error) {
	return ui.protectAnswer(IPCRequest{Action: ActionProtect, Target: target, Text: text, From: "super"})
}

func TestProtect_ByNameAndBack(t *testing.T) {
	ui, p := protectRig(t)
	list := func(want string) {
		t.Helper()
		if got, err := ui.protectAnswer(IPCRequest{Action: ActionProtectList}); err != nil || got != want {
			t.Errorf("list: %q, %v; want %q", got, err, want)
		}
	}
	before := ui.fleetState().IsProtected("eng1")
	if before {
		t.Fatal("eng1 is protected from the start")
	}
	for range 2 { // the same again gives the same answer
		if got, err := protectAs(ui, "eng1", ""); err != nil || got != "eng1 is protected: it never goes to sleep by itself" {
			t.Fatalf("%q, %v", got, err)
		}
		if !ui.fleetState().IsProtected("eng1") || !p.IsProtected() {
			t.Fatal("store and pane do not both have the mark")
		}
	}
	for range 2 {
		if got, err := protectAs(ui, "eng1", protectOff); err != nil || got != "eng1 is no longer protected" {
			t.Fatalf("%q, %v", got, err)
		}
		if ui.fleetState().IsProtected("eng1") || p.IsProtected() {
			t.Fatal("the mark is still there")
		}
	}
	if got, _ := protectAs(ui, superPaneName, protectOff); got != "super is no longer protected; idleness still never puts it to sleep" {
		t.Errorf("super: %q", got)
	}
	list("nobody is protected")
	for _, name := range []string{superPaneName, "eng1"} {
		if _, err := protectAs(ui, name, ""); err != nil {
			t.Fatal(err)
		}
	}
	list("protected: eng1, super")
}

// A sleeping agent can be protected too, and an agent added while the window
// runs gets the mark on its pane even when the store has it already.
func TestProtect_ASleepingAgentAndALateOne(t *testing.T) {
	ui, p := protectRig(t)
	p.suspended, p.alive = true, false
	if _, err := protectAs(ui, "eng1", ""); err != nil || !p.IsProtected() || !p.IsSuspended() {
		t.Errorf("asleep: %v, protected %v, asleep %v", err, p.IsProtected(), p.IsSuspended())
	}
	p.SetProtected(false)
	if _, err := protectAs(ui, "eng1", ""); err != nil || !p.IsProtected() {
		t.Error("the pane still lacks the mark the store has")
	}
}

func TestProtect_Refuses(t *testing.T) {
	ui, p := protectRig(t)
	for want, req := range map[string]IPCRequest{
		`no agent named "eng99" in this session`:                   {Action: ActionProtect, Target: "eng99"},
		"workbench:eng1 runs on another machine; protect it there": {Action: ActionProtect, Target: "eng1", Host: "workbench"},
	} {
		if got, err := ui.protectAnswer(req); err == nil || err.Error() != want {
			t.Errorf("%q, %v; want %q", got, err, want)
		}
	}
	if p.IsProtected() || ui.fleetState().IsProtected("eng1") {
		t.Error("a refusal changed something")
	}
}

// A change is in the event log with who asked; the same again is not.
func TestProtect_AChangeIsLoggedOnce(t *testing.T) {
	ui, _ := protectRig(t)
	for range 2 {
		if _, err := protectAs(ui, "eng1", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ui.protectAnswer(IPCRequest{Action: ActionProtect, Target: "eng1", Text: protectOff}); err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, ev := range ui.eventLog {
		said = append(said, ev.Detail)
	}
	if got := strings.Join(said, "|"); got != "eng1 protected by super|eng1 no longer protected, by a terminal" {
		t.Errorf("the log says %q", got)
	}
}
