package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The start sits between the saved conversation and the current run.
// Records are deliberately kept in file order: compact writes its command
// after its boundary, even when the command has an earlier timestamp.
func TestClaudeTurn_RestingAndOpenConversations(t *testing.T) {
	const (
		user    = `"type":"user","message":{"content":"work"}`
		end     = `"type":"assistant","message":{"stop_reason":"end_turn"}`
		tool    = `"type":"assistant","message":{"stop_reason":"tool_use"}`
		clear   = `"type":"user","message":{"content":"<command-name>/clear</command-name>"}`
		caveat  = `"type":"user","isMeta":true,"message":{"content":"<local-command-caveat>Local only</local-command-caveat>"}`
		output  = `"type":"user","message":{"content":"<local-command-stdout>done</local-command-stdout>"}`
		manual  = `"type":"system","subtype":"compact_boundary","compactMetadata":{"trigger":"manual"}`
		auto    = `"type":"system","subtype":"compact_boundary","compactMetadata":{"trigger":"auto"}`
		summary = `"type":"user","isCompactSummary":true,"message":{"content":"summary"}`
		compact = `"type":"user","message":{"content":"<command-name>/compact</command-name>"}`
	)
	for _, tc := range []struct {
		name  string
		old   int
		lines []string
		want  ActivityState
	}{
		{"fresh", 0, nil, StateIdle},
		{"continue", 2, []string{user, end}, StateIdle},
		{"restart", 1, []string{user}, StateIdle},
		{"wake", 2, []string{user, tool}, StateIdle},
		{"clear", 0, []string{caveat, clear, `"type":"system","subtype":"local_command"`}, StateIdle},
		{"local after reply", 0, []string{user, end, caveat, output}, StateIdle},
		{"local during tool", 0, []string{user, tool, caveat, output}, StateRunning},
		{"manual compact", 0, []string{user, manual, caveat, compact, summary}, StateIdle},
		{"auto after reply", 0, []string{user, end, auto, summary}, StateIdle},
		{"auto during work", 0, []string{user, tool, auto, summary}, StateRunning},
		{"esc", 0, []string{user, `"type":"user","message":{"content":"[Request interrupted by user]"}`}, StateIdle},
		{"deny", 0, []string{user, tool, `"type":"user","message":{"content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]}`}, StateIdle},
		{"API error", 0, []string{user, `"type":"assistant","message":{"stop_reason":"stop_sequence"}`}, StateIdle},
		{"limit", 0, []string{user, `"type":"assistant","message":{"stop_reason":"max_tokens"}`}, StateIdle},
		{"refusal", 0, []string{user, `"type":"assistant","message":{"stop_reason":"refusal"}`}, StateIdle},
		{"new tool", 2, []string{user, end, user, tool}, StateRunning},
		{"skill", 0, []string{user, end, `"type":"user","message":{"content":"<command-name>/review</command-name>"}`}, StateRunning},
		{"hook feedback", 0, []string{user, end, `"type":"user","isMeta":true,"message":{"content":"Stop hook feedback: continue"}`}, StateRunning},
		{"interrupted then working", 0, []string{user, `"type":"user","message":{"content":"[Request interrupted by user]"}`, user}, StateRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := turnPane(t, "seat")
				p.startedAt = time.Now()
				<-time.After(10 * time.Second)
				var lines []string
				for i, row := range tc.lines {
					d := time.Duration(i-tc.old+1) * time.Second
					if i < tc.old {
						d -= time.Second
					}
					if row == compact {
						d = time.Second
					}
					lines = append(lines, fmt.Sprintf(`{"timestamp":%q,"sessionId":"local",%s}`, p.startedAt.Add(d).Format(time.RFC3339Nano), row))
				}
				if len(lines) > 0 {
					s484Transcript(t, p.jsonlDir, "local.jsonl", lines...)
				}
				p.journalTick(&journalTail{})
				turnRows(t, p, "", "")
				p.updateActivity()
				<-time.After(3 * time.Second)
				p.updateActivity()
				if got := p.Activity(); got != tc.want {
					t.Fatalf("resting box after %s: got %v, want %v", tc.name, got, tc.want)
				}
			})
		})
	}
}

func TestClaudeTurn_SpinnerAboveEffortWinsAfterEndTurn(t *testing.T) {
	for _, path := range []string{"haiku_busy_question_list.txt", "footer_corpus/haiku312_rm_guard_autodenied_w32.txt", "footer_corpus/haiku312_rm_guard_autodenied_w80.txt"} {
		t.Run(path, func(t *testing.T) {
			p := turnPane(t, "seat")
			p.startedAt = time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
			turnLog(t, p, `{"timestamp":"2026-10-15T12:00:02Z","type":"assistant","message":{"stop_reason":"end_turn"}}`)
			b, err := os.ReadFile(filepath.Join("testdata", path))
			if err != nil {
				t.Fatal(err)
			}
			rows := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
			width := 0
			for _, r := range rows {
				if strings.Trim(r, "─") == "" {
					width = max(width, len([]rune(r)))
				}
			}
			p.ResizeExact(len(rows)+2, width)
			paintRows(t, p, rows)
			p.markFrameChanged()
			p.updateActivity()
			if p.Activity() != StateRunning {
				t.Fatalf("ended transcript hid active spinner at width %d", width)
			}
			turnRows(t, p, "✻ Worked for 1s · done 8:30 PM", "")
			p.updateActivity()
			if p.Activity() != StateIdle {
				t.Fatal("resting twin should go idle")
			}
		})
	}
}

func TestClaudeTurn_OnlyAnEstablishedEmptyRestCanStandInForHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := turnPane(t, "seat")
		p.startedAt = time.Now()
		var tail journalTail
		p.journalTick(&tail)
		rule := strings.Repeat("─", 80)
		for _, rows := range [][]string{{rule, "❯"}, {rule, "❯ text", rule}, {rule, "❯", "  draft", rule}, {"✢ Working…", "", rule, "❯", rule}} {
			paintRows(t, p, rows)
			p.markFrameChanged()
			<-time.After(4 * time.Second)
			p.updateActivity()
			if p.Activity() != StateRunning {
				t.Fatalf("unproven rest: %q", rows)
			}
		}
		turnRows(t, p, "", "")
		p.updateActivity()
		if p.Activity() != StateRunning {
			t.Fatal("one frame is not steady")
		}
		<-time.After(3 * time.Second)
		p.updateActivity()
		if p.Activity() != StateIdle {
			t.Fatal("steady initial prompt never settled")
		}
		turnRows(t, p, "", "")
		p.updateActivity()
		if p.Activity() != StateIdle {
			t.Fatal("redraw woke a fresh pane")
		}
		s484Transcript(t, p.jsonlDir, "local.jsonl", fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":"go"}}`, time.Now().Format(time.RFC3339Nano)))
		p.journalTick(&tail)
		p.updateActivity()
		if p.Activity() != StateRunning {
			t.Fatal("new work lost to a steady box")
		}
	})
}
