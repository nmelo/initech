package cmd

import (
	"strings"
	"testing"
)

func TestStatus_ClaudeActivityWarningOnlyWhenReported(t *testing.T) {
	t.Setenv("INITECH_AGENT", "")
	r := paneReply(windowOneNumbers())
	r.Data = `[{"name":"one","alive":true,"visible":true,"activity":"running","activity_warning":"activity evidence missing for 1m"},{"name":"two","alive":true,"visible":true,"activity":"running"}]`
	t.Run("text", func(t *testing.T) {
		out := runStatusWith(t, r, false, false)
		if !strings.Contains(out, "running [activity evidence missing for 1m]") || strings.Count(out, "activity evidence") != 1 {
			t.Fatalf("status: %s", out)
		}
	})
	t.Run("json", func(t *testing.T) {
		rows := l6omObjects(t, runStatusWith(t, r, true, false))
		if len(rows) != 2 || rows[0]["state"] != "running" || rows[0]["activity_warning"] != "activity evidence missing for 1m" {
			t.Fatalf("status --json: %v", rows)
		}
		if _, ok := rows[1]["activity_warning"]; ok {
			t.Fatal("warning field without evidence gap")
		}
	})
}
