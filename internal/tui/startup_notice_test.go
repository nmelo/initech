package tui

import (
	"slices"
	"testing"
	"testing/synctest"

	"github.com/nmelo/initech/internal/config"
)

func TestStartupBackgroundSessionNotice(t *testing.T) {
	const line = "super|initech|[from initech] note: a Claude pane whose session was moved to the background starts empty; its work stays in that background session"
	super := PaneConfig{Name: "super", Command: []string{"claude"}}
	one := PaneConfig{Name: "one", AgentType: config.AgentTypeClaudeCode, Command: []string{"claude", "--continue"}}
	two := PaneConfig{Name: "two", Command: []string{"claude", "--continue"}}
	other := PaneConfig{Name: "other", AgentType: config.AgentTypeGeneric, Command: []string{"tool", "--continue"}}
	similar := PaneConfig{Name: "similar", Command: []string{"claude", "--continue-other"}}
	for _, tc := range []struct {
		name   string
		agents []PaneConfig
		plan   []spawnMode
		want   []string
	}{
		{"live", []PaneConfig{super, one}, []spawnMode{spawnLive, spawnLive}, []string{line}},
		{"staggered", []PaneConfig{super, two}, []spawnMode{spawnLive, spawnStaggered}, []string{line}},
		{"once for several", []PaneConfig{one, super, two}, []spawnMode{spawnLive, spawnLive, spawnLive}, []string{line}},
		{"parked", []PaneConfig{super, one}, []spawnMode{spawnLive, spawnParked}, nil},
		{"other agent", []PaneConfig{super, other}, []spawnMode{spawnLive, spawnLive}, nil},
		{"different flag", []PaneConfig{super, similar}, []spawnMode{spawnLive, spawnLive}, nil},
		{"no flag", []PaneConfig{super}, []spawnMode{spawnLive}, nil},
		{"no super", []PaneConfig{one}, []spawnMode{spawnLive}, nil},
		{"no agents", nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				lines := recordInitechLines(t)
				var panes []*Pane
				for _, a := range tc.agents {
					panes = append(panes, testPane(a.Name))
				}
				rig := newTestTUI(panes...)
				rig.sendStartupNotice(tc.agents, tc.plan)
				synctest.Wait()
				if got := lines.all(); !slices.Equal(got, tc.want) {
					t.Fatalf("startup sends = %q, want %q", got, tc.want)
				}
			})
		})
	}
}
