package tui

import (
	"strings"
	"testing"
	"time"
)

// Codex's row of terminals left running is read whole, cut and wrapped; a
// row that only looks near it is not.
func TestCodexBackgroundTerminals_TheRow(t *testing.T) {
	for line, want := range map[string]int{
		"  1 background terminal running · /ps to view · /stop to close": 1,
		"  12 background terminals running · /ps to view":                12,
		"  1 background terminal running":                                1,
		"  1 background terminal runn…":                                  1,
		"  3 background terminals…":                                      3,
		"  2 backgr…":                                                    2,
		"  1 background terminal":                                        1, // wrapped by a narrow pane
		"  1 background terminal running · /ps to view   ":               1,
		"  0 background terminals running":                               0,
		"  1 backgr":                                                     0,
		"  1 …":                                                          0,
		"  1 background job running":                                     0,
		"1 background terminal running":                                  0,
		"  1. background terminal running":                               0,
		"• 1 background terminal running":                                0,
		"":                                                               0,
	} {
		if got := codexBackgroundTerminals(line); got != want {
			t.Errorf("%q: %d, want %d", line, got, want)
		}
	}
}

// Every Codex capture: only the one at rest with a terminal behind it has a
// count, and it still reads idle.
func TestCodexBackgroundTerminals_TheCaptures(t *testing.T) {
	f := codexReader.read(strings.Split(agentCapture(t, "local-codex-0170-bgterm-idle"), "\n"))
	if f.background != 1 || !f.free() {
		t.Errorf("bgterm-idle: background %d, free %v; want 1, true", f.background, f.free())
	}
	for _, name := range []string{"local-codex-idle", "local-codex-0170-idle", "local-codex-0170-w26-idle", "north-codex1-0946", "local-codex-0170-working-in-transcript"} {
		if f := codexReader.read(strings.Split(agentCapture(t, name), "\n")); f.background != 0 {
			t.Errorf("%s: background %d, want 0", name, f.background)
		}
	}
	// A row this reader does not know between the terminal and the box.
	rows := strings.Split(strings.Replace(agentCapture(t, "local-codex-0170-bgterm-idle"),
		"› Ask Codex", "! something new Codex says here\n\n› Ask Codex", 1), "\n")
	if f := codexReader.read(rows); f.background != 1 {
		t.Errorf("under an unknown notice: background %d, want 1", f.background)
	}
}

// initech suspend refuses a Codex agent with a terminal behind it: it would
// end with the process. At rest without one it is parked.
func TestSuspend_RefusesCodexWithABackgroundTerminal(t *testing.T) {
	for capture, refused := range map[string]bool{"local-codex-0170-bgterm-idle": true, "local-codex-0170-idle": false} {
		inRestRig(t, func(r *restRig) {
			r.codex(capture)
			r.rest(20 * time.Second)
			err := r.ui.suspendAgent("eng4")
			if refused != (err != nil) || refused == r.p.IsSuspended() {
				t.Errorf("%s: err %v, suspended %v", capture, err, r.p.IsSuspended())
			}
			if refused && err != nil && !strings.Contains(err.Error(), "running a background job") {
				t.Errorf("refusal %q does not say why", err)
			}
		})
	}
}
