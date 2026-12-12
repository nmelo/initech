package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nmelo/initech/internal/config"
)

func TestReloadAgentsInvalidLead(t *testing.T) {
	root := t.TempDir()
	d := &Daemon{
		project: &config.Project{Root: root},
		panes:   []*Pane{testPane("eng1")},
		buildAgent: func(string, *config.Project) (PaneConfig, error) {
			t.Fatal("unexpected spawn")
			return PaneConfig{}, nil
		},
	}
	const base = "project: demo\nroot: .\nroles: [eng1]\n"
	reload := func(settings string) ControlResp {
		if err := os.WriteFile(filepath.Join(root, "initech.yaml"), []byte(base+settings), 0o600); err != nil {
			t.Fatal(err)
		}
		return d.handleReloadAgents("1", "viewer", false)
	}
	got := reload("leads: {eng1: absent}\n")
	if got.OK || strings.Contains(got.Error, "\n") || !strings.Contains(got.Error, "leads") ||
		!strings.Contains(got.Error, "eng1") || !strings.Contains(got.Error, "absent") || !strings.Contains(got.Error, "remove the entry") {
		t.Fatalf("reload should name the stale lead entry and fix in one line, got %+v", got)
	}
	if fixed := reload(""); !fixed.OK {
		t.Fatalf("reload after removing the entry: %s", fixed.Error)
	}
}

// Exercise the loaded project through the main loop's pace refresh. Record
// the actual recipient and sender, including any extra sends in the same spell.
func TestIdleOwnerLead(t *testing.T) {
	const crew = "leads:\n  eng1: lead1\n  lead1: lead2\n"
	for _, tc := range []struct {
		name, settings, to, reason string
	}{
		{"live", crew, "lead1", ""},
		{"noConfig", "", "super", ""},
		{"noProject", "", "super", ""},
		{"unmapped", "leads: {eng2: lead1}\n", "super", ""},
		{"missing", crew, "super", " (lead1 is missing)"},
		{"ambiguous", crew, "super", " (lead1 is ambiguous)"},
		{"suspended", crew, "super", " (lead1 is suspended)"},
		{"stopped", crew, "super", " (lead1 is stopped)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "initech.yaml")
			const base = "project: demo\nroot: .\nroles: [super, eng1, eng2, lead1, lead2]\n"
			if err := os.WriteFile(path, []byte(base+tc.settings), 0o600); err != nil {
				t.Fatal(err)
			}
			project, err := config.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			sendBubble(t, func(t *testing.T) {
				rec := recordInitechLines(t)
				owner, lead := testPane("eng1"), testPane("lead1")
				ui := newTestTUI(testPane("super"), owner, testPane("lead2"))
				if tc.name != "noProject" {
					ui.project = project
				}
				if tc.name == "missing" {
					// A namesake on a different machine cannot take the line.
					ui.panes = append(ui.panes, &mockPaneView{name: "lead1", host: "other", alive: true})
				} else {
					lead.suspended = tc.name == "suspended"
					lead.alive = !lead.suspended && tc.name != "stopped"
					ui.panes = append(ui.panes, lead)
					if tc.name == "ambiguous" {
						ui.panes = append(ui.panes, testPane("lead1"))
					}
				}
				now := time.Now()
				goIdle(owner, now.Add(-21*time.Minute))
				ui.notePaceAnswer([]bdBead{{ID: "demo-1", Status: "in_progress", Assignee: "eng1", UpdatedAt: now}}, true)
				ui.refreshPaceLines(now)
				ui.refreshPaceLines(now.Add(time.Minute))
				synctest.Wait()
				want := tc.to + "|initech|[from initech] eng1 idle 21m on ▶ demo-1; check on it" + tc.reason
				if got := rec.all(); len(got) != 1 || got[0] != want {
					t.Fatalf("got %q, want exactly %q", got, want)
				}
			})
		})
	}
}
