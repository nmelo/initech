package tui

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/nmelo/initech/internal/config"
)

func TestStartupBackgroundSessionNotice(t *testing.T) {
	const note = "note: a Claude pane whose session was moved to the background starts empty; its work stays in that background session"
	const line = "super|initech|[from initech] " + note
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
		{"staggered super", []PaneConfig{one, super}, []spawnMode{spawnLive, spawnStaggered}, []string{line}},
		{"parked peer", []PaneConfig{two, super, one}, []spawnMode{spawnParked, spawnLive, spawnLive}, []string{line}},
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

	// Keep the real send path here. A send to a suspended pane queues
	// the message and requests a wake even though there is no child.
	for _, tc := range []struct {
		name     string
		agents   []PaneConfig
		plan     []spawnMode
		wantLogs int
	}{
		{"parked super", []PaneConfig{super, one}, []spawnMode{spawnParked, spawnLive}, 1},
		{"parked super last", []PaneConfig{one, two, super}, []spawnMode{spawnLive, spawnStaggered, spawnParked}, 1},
		{"parked super without a launch", []PaneConfig{super, one}, []spawnMode{spawnParked, spawnParked}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs := captureLogs(t)
				p := NewParkedPane(super, 24, 80)
				wakes := 0
				p.SetOnSuspendedMessage(func(*Pane) { wakes++ })
				rig := newTestTUI(p)
				rig.sendStartupNotice(tc.agents, tc.plan)
				synctest.Wait()
				if queued := p.QueuedMessageCount(); queued != 0 || wakes != 0 {
					t.Errorf("startup queued %d messages and requested %d wakes, want neither", queued, wakes)
				}
				if got := strings.Count(logs.String(), note); got != tc.wantLogs {
					t.Errorf("logged the notice %d times, want %d: %s", got, tc.wantLogs, logs.String())
				}

				// The same pane must still wake for an ordinary message.
				rig.sendInitechLine("ordinary message")
				synctest.Wait()
				if queued := p.QueuedMessageCount(); queued != 1 || wakes != 1 {
					t.Errorf("after ordinary send: queued %d, wakes %d, want one each", queued, wakes)
				}
			})
		})
	}
}
