package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// First and later slots share a single report. A slow seat in slot zero
// must neither delay the next slot nor let the report go out early.
func TestCodexStartup(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range []string{"mixed", "empty", "parked super", "no codex"} {
		t.Run(mode, func(t *testing.T) {
			sendBubble(t, func(t *testing.T) {
				lines := recordInitechLines(t)
				var configs []PaneConfig
				var seats []*Pane
				for i := 0; i < 20; i++ {
					cfg := PaneConfig{Name: fmt.Sprintf("seat%02d", i), Dir: dir, AgentType: "codex", Command: []string{"codex", "--model", "example"}}
					if mode == "no codex" {
						cfg.AgentType = "generic"
						cfg.Command = []string{"agy"}
					}
					configs = append(configs, cfg)
					seats = append(seats, NewParkedPane(cfg, 24, 80))
				}
				parked := PaneConfig{Name: "parked", AgentType: "codex", Command: []string{"codex"}}
				if mode != "no codex" {
					configs = append(configs, parked)
					seats = append(seats, NewParkedPane(parked, 24, 80))
				}
				super := testPane("super")
				super.cfg.Name = "super"
				if mode == "parked super" {
					super = NewParkedPane(super.cfg, 24, 80)
					seats = append(seats, super)
					configs = append(configs, super.cfg)
				}
				app := wakeTUI(t, seats...)
				if mode != "parked super" {
					app.appendPane(super)
				}
				watchMainLoop(t, app)
				plan := startupSpawnPlan(configs, map[string]bool{"parked": true, "super": true}, startupLiveBatch)
				var mu sync.Mutex
				started := map[string]time.Duration{}
				seen := map[string]int{}
				start := time.Now()
				app.codexLookup = func(_ context.Context, c PaneConfig, _ string) (string, error) {
					mu.Lock()
					defer mu.Unlock()
					seen[c.Name]++
					started[c.Name] = time.Since(start)
					if mode == "empty" {
						return "", nil
					}
					switch c.Name {
					case "seat01", "seat05", "seat18":
						return "", errors.New("unsupported")
					}
					return wakeFirst, nil
				}
				app.paneSpawner = func(c PaneConfig, r, w int) (*Pane, error) {
					child := NewParkedPane(c, r, w)
					reader, writer := io.Pipe()
					child.ptmx, child.alive, child.suspended = &spawnPty{r: reader, w: writer}, true, false
					if mode == "empty" && containsArg(c.Command, "resume") {
						t.Errorf("empty history ran %q", c.Command)
					}
					if mode == "no codex" && !slices.Equal(c.Command, []string{"agy"}) {
						t.Errorf("changed command %q", c.Command)
					}
					if c.Name != "seat00" || mode == "empty" {
						go func() { _, _ = writer.Write([]byte("\r\n› Ask Codex to do anything\r\n\r\n")) }()
					}
					return child, nil
				}
				app.startPlannedPanes(seats, plan)
				if mode == "mixed" {
					// A real message can win a later slot. The slot must
					// observe the winner and not send a second report.
					if err := app.resumePane(seats[18], "incoming message"); err != nil {
						t.Fatal(err)
					}
				}
				// All delays are virtual. Only the slow seat remains at 29s.
				<-time.After(29 * time.Second)
				synctest.Wait()
				if got := lines.all(); len(got) > 0 {
					t.Errorf("early lines: %q", got)
				}
				<-time.After(time.Second)
				synctest.Wait()
				var want []string
				if mode == "mixed" {
					want = []string{"super|initech|[from initech] Codex started new sessions for seat01, seat05, seat18. Re-dispatch their work. Could not confirm continuation for seat00. Check with initech peek."}
				}
				if got := lines.all(); !slices.Equal(got, want) {
					t.Errorf("lines %q want %q", got, want)
				}
				if mode == "no codex" {
					for i, slot := range plan {
						if (i < 4 && slot != spawnLive) || (i >= 4 && slot != spawnStaggered) {
							t.Errorf("non-Codex slot %d, got %d", i, slot)
						}
					}
					if len(seen) != 0 {
						t.Fatalf("non-Codex queries %v", seen)
					}
					return
				}
				if len(seen) != 20 {
					t.Fatalf("queried %v", seen)
				}
				for i, c := range configs[:20] {
					wantAt := time.Duration(i/4) * 2 * time.Second
					if mode == "mixed" && i == 18 {
						wantAt = 0
					}
					if seen[c.Name] != 1 || started[c.Name] != wantAt {
						t.Errorf("lookup %s %d times at %s, want once at %s", c.Name, seen[c.Name], started[c.Name], wantAt)
					}
					child, _ := app.findLocalPane(c.Name)
					if !child.IsAlive() || child.IsSuspended() {
						t.Errorf("did not install %s", c.Name)
					}
				}
			})
		})
	}
}
