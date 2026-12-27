package cmd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestStatus_SleepByIdleness(t *testing.T) {
	at := time.Date(2026, 12, 27, 14, 2, 0, 0, time.Local)
	for name, c := range map[string]struct {
		pi   paneInfo
		want string
	}{
		"asleep by idleness":     {paneInfo{Activity: "suspended", AsleepByIdlenessSince: at.Format(time.RFC3339)}, ", asleep by idleness since 14:02"},
		"another sleep":          {paneInfo{Activity: "suspended"}, ""},
		"left awake":             {paneInfo{Activity: "idle", Alive: true, StaysAwake: "in focus"}, "[stays awake: in focus]"},
		"idle, before its time":  {paneInfo{Activity: "idle", Alive: true}, ""},
		"a time nobody can read": {paneInfo{Activity: "suspended", AsleepByIdlenessSince: "soon"}, ""},
	} {
		got := idlenessWords(c.pi)
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// Both keys are always there, null when they do not apply.
func TestStatusJSON_SleepByIdlenessIsNullOrSaid(t *testing.T) {
	for name, c := range map[string]struct {
		pi   paneInfo
		want []string
	}{
		"neither": {paneInfo{Name: "eng4", Activity: "idle", Alive: true}, []string{`"asleep_by_idleness_since":null`, `"stays_awake":null`}},
		"both": {paneInfo{Name: "eng4", AsleepByIdlenessSince: "2026-12-27T14:02:00Z", StaysAwake: "in focus"},
			[]string{`"asleep_by_idleness_since":"2026-12-27T14:02:00Z"`, `"stays_awake":"in focus"`}},
	} {
		b, err := json.Marshal(statusAgents(&statusRead{panes: []paneInfo{c.pi}}))
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range c.want {
			if !strings.Contains(string(b), w) {
				t.Errorf("%s: no %s in %s", name, w, b)
			}
		}
	}
}
