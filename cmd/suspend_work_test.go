package cmd

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/rignumbers"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

// Record only text already printed before the fake server sees suspend.
type suspendOutput struct {
	rig         *q3xRig
	before, all bytes.Buffer
}

func (o *suspendOutput) Write(p []byte) (int, error) {
	if len(o.rig.of("suspend", "")) == 0 {
		o.before.Write(p)
	}
	return o.all.Write(p)
}

func TestSuspendWork_WarnsBeforeParkingAndStillParks(t *testing.T) {
	for _, tc := range []struct {
		name, count, beads string
		want               []string
	}{
		{"watches", "1", "[]", []string{"1 watch"}},
		{"owned", "0", `[{"id":"fx-a","assignee":"eng1","status":"in_progress"}]`, []string{"▶ fx-a"}},
		{"waits", "0", `[{"id":"fx-b","status":"waiting"}]`, []string{"☾ fx-b"}},
		{"all", "2", `[{"id":"fx-a","assignee":"eng1","status":"in_progress"},
			{"id":"fx-b","status":"waiting"},{"id":"fx-c","assignee":"eng2","status":"in_progress","metadata":{"wait_on":"agent:eng1"}},
			{"id":"fx-d","status":"in_progress","assignee":"eng1"},{"id":"fx-e","status":"waiting"},
			{"id":"fx-f","status":"in_qa","assignee":"eng1"}]`, []string{"2 watches", "▶ fx-a", "☾ fx-b", "▶ fx-c", "▶ fx-d"}},
		{"empty", "0", "[]", nil},
		{"no bd answer", "2", "", []string{"2 watches", "bd"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			rig := q3xSetup(t, nil, "")
			t.Setenv("INITECH_AGENT", "")
			rig.answer("list", tui.IPCResponse{OK: true, Project: &tui.IPCProject{Root: dir, BeadsEnabled: true},
				Data: q3xList(t, tui.PaneInfo{Name: "eng1", Activity: "idle", Alive: true})})
			rig.answer("watch_count", tui.IPCResponse{OK: true, Data: tc.count})
			rig.answer("suspend", tui.IPCResponse{OK: true, Data: "suspended eng1"})
			old := statusRigRun
			t.Cleanup(func() { statusRigRun = old })
			statusRigRun = func(root string) rignumbers.Runner {
				return func(ctx context.Context, name string, args ...string) ([]byte, error) {
					if _, ok := ctx.Deadline(); !ok || name != "bd" || root != dir {
						t.Errorf("need a bounded bd read in the socket project, got %s in %s", name, root)
					}
					switch args[0] {
					case "list":
						if tc.beads == "" {
							return nil, errors.New("offline")
						}
						return []byte(tc.beads), nil
					case "comments":
						if args[1] == "fx-b" {
							return []byte(`[{"text":"WAIT: review by agent:eng1"}]`), nil
						}
						return []byte(`[{"text":"WAIT: next run, owner eng1"}]`), nil
					default:
						t.Fatalf("unexpected bd %v", args)
						return nil, nil
					}
				}
			}
			out := &suspendOutput{rig: rig}
			c := &cobra.Command{}
			c.SetErr(out)
			if err := runSuspend(c, []string{"eng1"}); err != nil {
				t.Fatal(err)
			}
			if len(rig.of("suspend", "eng1")) != 1 || !strings.HasSuffix(out.all.String(), "suspended eng1\n") {
				t.Fatalf("suspend did not proceed: %q", out.all.String())
			}
			before := out.before.String()
			if tc.want == nil && before != "" || strings.Contains(before, "fx-e") || strings.Contains(before, "fx-f") {
				t.Errorf("unexpected notice %q", before)
			}
			for _, want := range tc.want {
				if !strings.Contains(before, want) || !strings.Contains(before, "eng1") {
					t.Errorf("before suspend: %q, want eng1 and %q", before, want)
				}
			}
		})
	}
}

func TestSuspendWork_RefusalKeepsExitCode(t *testing.T) {
	rig := q3xSetup(t, nil, q3xList(t, tui.PaneInfo{Name: "eng1", Activity: "suspended"}))
	t.Setenv("INITECH_AGENT", "")
	rig.answer("suspend", tui.IPCResponse{Error: "eng1 cannot be suspended (already suspended)"})
	rig.answer("watch_count", tui.IPCResponse{OK: true, Data: "1"})
	c := &cobra.Command{}
	var stderr bytes.Buffer
	c.SetErr(&stderr)
	err := runSuspend(c, []string{"eng1"})
	var noop *noOpError
	if !errors.As(err, &noop) || noop.ExitCode() != 2 || stderr.Len() != 0 {
		t.Errorf("refusal = %v, stderr %q", err, stderr.String())
	}
}

func TestProgress_HandedOffBeadUsesReviewerIdleTime(t *testing.T) {
	rig := q3xSetup(t, nil, q3xList(t, tui.PaneInfo{Name: "eng1", Activity: "idle", IdleSec: intp(7200)},
		tui.PaneInfo{Name: "qa1", Activity: "suspended", IdleSec: intp(1260)}))
	t.Setenv("INITECH_AGENT", "")
	fake := &progressFake{list: `[{"id":"fx-a","status":"in_progress","assignee":"eng1","metadata":{"wait_on":"agent:qa1"}}]`,
		comments: map[string]string{"fx-a": "[]"}}
	rep, err := progressReport(fake, &config.Project{Name: "example"}, "fx-", 6, time.Hour, progressFixtureNow)
	if err != nil || len(rep.IdleOwner) != 1 || rep.IdleOwner[0].Owner != "qa1" || rep.IdleOwner[0].IdleMin != 21 {
		t.Errorf("want qa1 at 21m instead of eng1: %+v, %v", rep.IdleOwner, err)
	}
	rig.answer("list", tui.IPCResponse{OK: true, Data: q3xList(t, tui.PaneInfo{Name: "eng1", Activity: "idle", IdleSec: intp(7200)}, tui.PaneInfo{Name: "qa1", Activity: "running"})})
	rep, err = progressReport(fake, &config.Project{Name: "example"}, "fx-", 6, time.Hour, progressFixtureNow)
	if err != nil || len(rep.IdleOwner) != 0 {
		t.Errorf("busy reviewer should silence idle assignee: %+v, %v", rep.IdleOwner, err)
	}
}
