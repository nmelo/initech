package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Drive the waiter and the gate through their actual API and output paths.
// The HTTP client never leaves this process. All waiting is virtual.
type tipHistory struct {
	runs            []apiRun
	jobs            map[int64]string
	sent            []time.Time
	emptyMain       bool
	workflow        *string
	polls, handoffs []time.Time
	results         []string
	rejectHandoff   bool
	onPoll          func(*tipHistory)
}

func (h *tipHistory) RoundTrip(req *http.Request) (*http.Response, error) {
	const base = "/repos/o/r/"
	q := req.URL.Query()
	var body string
	switch req.URL.Path {
	case base + "actions/workflows/ci.yml/runs":
		if q.Get("event") != "workflow_dispatch" || q.Get("branch") != "main" {
			return nil, fmt.Errorf("wrong history: %s", req.URL)
		}
		h.polls = append(h.polls, time.Now())
		if h.onPoll != nil {
			h.onPoll(h)
		}
		data, _ := json.Marshal(h.runs)
		body = `{"workflow_runs":` + string(data) + `}`
	case base + "branches/main":
		body = `{"commit":{"sha":"aaaaaaa"}}`
		if h.emptyMain {
			body = "{}"
		}
	case base + "contents/.github/workflows/ci.yml":
		if q.Get("ref") != "aaaaaaa" {
			return nil, fmt.Errorf("read jobs at %s", req.URL)
		}
		data, _ := json.Marshal([]byte("jobs:\n  gate: {}\n  full-suite-1: {}\n  full-suite-census: {}\n"))
		if h.workflow != nil {
			data, _ = json.Marshal([]byte(*h.workflow))
		}
		body = `{"content":` + string(data) + `}`
	case base + "actions/workflows/ci.yml/dispatches":
		data, _ := io.ReadAll(req.Body)
		if req.Method != "POST" || string(data) != `{"ref":"main","inputs":{"tip":"true"}}` {
			return nil, fmt.Errorf("wrong dispatch: %s %s", req.Method, data)
		}
		job := greenJobs
		if len(h.results) > 0 {
			job, h.results = h.results[0], h.results[1:]
		}
		h.sent = append(h.sent, time.Now())
		if h.jobs == nil {
			h.jobs = map[int64]string{}
		}
		r := apiRun{ID: int64(100 + len(h.sent)), HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: "completed", CreatedAt: time.Now()}
		h.runs = append([]apiRun{r}, h.runs...)
		h.jobs[r.ID] = job
		body = "{}"
	case base + "actions/workflows/tip.yml/dispatches":
		data, _ := io.ReadAll(req.Body)
		if req.Method != "POST" || string(data) != `{"ref":"main"}` {
			return nil, fmt.Errorf("successor must use main and standard limit, got %s %s", req.Method, data)
		}
		h.handoffs = append(h.handoffs, time.Now())
		if h.rejectHandoff {
			return nil, fmt.Errorf("successor refused")
		}
		body = "{}"
	default:
		for id, jobs := range h.jobs {
			if req.URL.Path == fmt.Sprintf("%sactions/runs/%d/jobs", base, id) {
				body = `{"jobs":[` + jobs + `]}`
			}
		}
		if body == "" {
			return nil, fmt.Errorf("unavailable: %s", req.URL)
		}
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func (h *tipHistory) install(t *testing.T) {
	t.Helper()
	prev := http.DefaultTransport
	http.DefaultTransport = h
	t.Cleanup(func() { http.DefaultTransport = prev })
	t.Setenv("GH_TOKEN", "fixture")
	t.Setenv("SHORT_WAITER", "false")
	t.Setenv("GITHUB_STEP_SUMMARY", "")
}

const (
	gateFailed = `{"name":"gate","conclusion":"failure"},{"name":"full-suite-1","conclusion":"skipped"},{"name":"full-suite-census","conclusion":"failure"}`
	cancelled  = `{"name":"gate","conclusion":"cancelled"}`
	greenJobs  = `{"name":"gate","conclusion":"success"},{"name":"full-suite-1","conclusion":"success"},{"name":"full-suite-census","conclusion":"success"}`
)

func TestTipRecovery_WaiterAndGateRequireAFullRun(t *testing.T) {
	for _, tc := range []struct {
		name, status, jobs string
		run                bool
	}{
		{"failed load gate", "completed", gateFailed, true},
		{"cancelled", "completed", cancelled, true},
		{"no jobs", "completed", "", true},
		{"skipped shard", "completed", strings.Replace(greenJobs, `"full-suite-1","conclusion":"success"`, `"full-suite-1","conclusion":"skipped"`, 1), true},
		{"missing jobs", "completed", `{"name":"gate","conclusion":"success"}`, true},
		{"duplicate", "completed", greenJobs + `,{"name":"gate","conclusion":"success"}`, true},
		{"full red", "completed", strings.Replace(greenJobs, `"full-suite-1","conclusion":"success"`, `"full-suite-1","conclusion":"failure"`, 1), false},
		{"full green", "completed", greenJobs, false},
		{"running", "in_progress", "", false},
		{"queued", "queued", "", false},
		{"pending", "pending", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &tipHistory{runs: []apiRun{{ID: 8, HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: tc.status}}, jobs: map[int64]string{8: tc.jobs}}
			h.install(t)
			out := filepath.Join(t.TempDir(), "output")
			t.Setenv("GITHUB_OUTPUT", out)
			synctest.Test(t, func(t *testing.T) {
				h.runs[0].CreatedAt = time.Now().Add(-time.Minute)
				if err := runStartTip([]string{"-repo", "o/r"}); err != nil {
					t.Fatal(err)
				}
				if len(h.sent) > 1 || (len(h.sent) > 0) != tc.run {
					t.Errorf("dispatched %d, want run=%v", len(h.sent), tc.run)
				}
				// The gate checks the same original history plus itself.
				h.runs = h.runs[len(h.runs)-1:]
				h.runs = append([]apiRun{{ID: 9, HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: "in_progress"}}, h.runs...)
				if err := runTip([]string{"-repo", "o/r", "-tip=true", "-sha", "aaaaaaa", "-run-id", "9"}); err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(out); err != nil || string(got) != fmt.Sprintf("go=%v\n", tc.run) {
					t.Errorf("gate %q (%v), want go=%v", got, err, tc.run)
				}
			})
		})
	}
}

func TestTipRecovery_SpacingCountsCancelledAttemptsAndResetsOnMovement(t *testing.T) {
	for _, tc := range []struct {
		name               string
		n                  int
		moved, earlierFull bool
		want               time.Duration
	}{
		{"no history", 0, false, false, 0},
		{"one cancelled", 1, false, false, 10 * time.Minute},
		{"two cancelled", 2, false, false, 10 * time.Minute},
		{"three cancelled", 3, false, false, 30 * time.Minute},
		{"keeps trying", 4, false, false, 30 * time.Minute},
		{"new main", 3, true, false, 10 * time.Minute},
		{"older complete tip stops retries", 2, false, true, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &tipHistory{jobs: map[int64]string{}}
			h.install(t)
			synctest.Test(t, func(t *testing.T) {
				at := time.Now()
				for i := 0; i < tc.n; i++ {
					r := apiRun{ID: int64(8 - i), HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: "completed", CreatedAt: at.Add(-time.Duration(i) * 10 * time.Minute)}
					if tc.moved {
						r.HeadSHA = "bbbbbbb"
					}
					h.runs = append(h.runs, r)
					h.jobs[r.ID] = cancelled
				}
				if tc.earlierFull {
					h.jobs[7] = greenJobs
				}
				if err := runStartTip([]string{"-repo", "o/r"}); err != nil {
					t.Fatal(err)
				}
				if len(h.handoffs) == 1 && len(h.sent) == 0 {
					if err := runStartTip([]string{"-repo", "o/r"}); err != nil {
						t.Fatal(err)
					}
				}
				if tc.want < 0 {
					if len(h.sent) != 0 {
						t.Fatalf("full run already exists, dispatched at %v", h.sent)
					}
				} else if len(h.sent) != 1 || h.sent[0].Sub(at) != tc.want {
					t.Errorf("dispatches %v, want one at %v", h.sent, at.Add(tc.want))
				}
			})
		})
	}
}

func TestTipRecovery_UnreadableJobsFailWithoutDispatchOrGateOutput(t *testing.T) {
	h := &tipHistory{runs: []apiRun{{ID: 8, HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: "completed"}}}
	h.install(t)
	out := filepath.Join(t.TempDir(), "output")
	t.Setenv("GITHUB_OUTPUT", out)
	synctest.Test(t, func(t *testing.T) {
		if err := runStartTip([]string{"-repo", "o/r"}); err == nil || len(h.sent) > 0 || len(h.handoffs) > 0 || len(h.polls) < 2 {
			t.Errorf("waiter error %v, sent %v, polls %v, handoffs %v", err, h.sent, h.polls, h.handoffs)
		}
	})
	if err := runTip([]string{"-repo", "o/r", "-tip=true", "-sha", "aaaaaaa", "-run-id", "9"}); err == nil {
		t.Error("unreadable job list gave a gate answer")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Error("gate wrote output on error")
	}
}

func TestTipRecovery_RecheckBeforeDispatch(t *testing.T) {
	h := &tipHistory{runs: []apiRun{{ID: 8, HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: "completed"}}, jobs: map[int64]string{8: cancelled}}
	h.install(t)
	synctest.Test(t, func(t *testing.T) {
		h.runs[0].CreatedAt = time.Now()
		// A manual tip appears between polls. Change the response in the
		// reader itself: advancing virtual time does not synchronize writes.
		h.onPoll = func(h *tipHistory) {
			if len(h.polls) == 2 {
				h.runs = append([]apiRun{{ID: 9, HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: "queued", CreatedAt: time.Now()}}, h.runs...)
			}
		}
		if err := runStartTip([]string{"-repo", "o/r"}); err != nil || len(h.polls) < 2 || len(h.sent) != 0 {
			t.Fatalf("an attempt appeared during the wait: polls %v, sent %v, err %v", h.polls, h.sent, err)
		}
	})
}

func TestTipRecovery_RequiresMainAndItsWorkflow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		emptyMain bool
		ci        string
	}{
		{"empty branch", true, "jobs: {gate: {}}"},
		{"missing workflow", false, ""},
		{"invalid workflow", false, "jobs: ["},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &tipHistory{emptyMain: tc.emptyMain, workflow: &tc.ci, runs: []apiRun{{ID: 8, HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: "completed"}}, jobs: map[int64]string{8: cancelled}}
			h.install(t)
			synctest.Test(t, func(t *testing.T) {
				if err := runStartTip([]string{"-repo", "o/r"}); err == nil || len(h.sent) > 0 {
					t.Fatalf("invalid input dispatched %v, err %v", h.sent, err)
				}
			})
		})
	}
}

func TestTipWaiter_FollowsTwoIncompleteAttemptsWithoutAPush(t *testing.T) {
	h := &tipHistory{results: []string{gateFailed, cancelled, greenJobs}}
	h.install(t)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		if err := runStartTip([]string{"-repo", "o/r"}); err != nil {
			t.Fatal(err)
		}
		if len(h.sent) != 3 || len(h.handoffs) != 0 || len(h.polls) < 4 || !h.polls[len(h.polls)-1].After(h.sent[2]) {
			t.Fatalf("want one waiter through a full result, got attempts %v, handoffs %v, polls %v", h.sent, h.handoffs, h.polls)
		}
		for i, when := range h.sent {
			if when.Sub(start) != time.Duration(i)*10*time.Minute {
				t.Errorf("dispatch times %v", h.sent)
			}
		}
		for i := 1; i < len(h.polls); i++ {
			if h.polls[i].Sub(h.polls[i-1]) < 180*time.Second {
				t.Errorf("polls too close: %v", h.polls)
			}
		}
	})
}

func TestTipWaiter_OnlyAnUnfinishedTipNeedsOneSuccessor(t *testing.T) {
	for _, tc := range []struct {
		name               string
		rejected, finished bool
	}{
		{"active", false, false}, {"refused", true, false}, {"full on last poll", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &tipHistory{runs: []apiRun{{ID: 8, HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: "queued"}}, jobs: map[int64]string{8: greenJobs}, rejectHandoff: tc.rejected}
			h.install(t)
			t.Setenv("SHORT_WAITER", "true")
			if tc.finished {
				h.onPoll = func(h *tipHistory) {
					if len(h.polls) == 2 {
						h.runs[0].Status = "completed"
					}
				}
			}
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				err := runStartTip([]string{"-repo", "o/r"})
				if (err != nil) != tc.rejected || len(h.sent) != 0 || len(h.polls) != 2 || time.Since(start) != 3*time.Minute {
					t.Fatalf("short waiter got err %v, attempts %v, polls %v", err, h.sent, h.polls)
				}
				if tc.finished {
					if len(h.handoffs) != 0 {
						t.Fatalf("full tip handed off: %v", h.handoffs)
					}
					return
				}
				if len(h.handoffs) != 1 {
					t.Fatalf("want one handoff: %v", h.handoffs)
				}
			})
			if !tc.finished && !tc.rejected {
				t.Setenv("SHORT_WAITER", "false")
				synctest.Test(t, func(t *testing.T) {
					start := time.Now()
					if err := runStartTip([]string{"-repo", "o/r"}); err != nil || len(h.handoffs) != 2 || time.Since(start) != 30*time.Minute || len(h.sent) > 0 {
						t.Fatalf("normal successor duration %v, err %v, handoffs %v", time.Since(start), err, h.handoffs)
					}
				})
			}
		})
	}
}

func TestTipWaiter_ActiveBecomesIncompleteAndMainMovesDuringBackoff(t *testing.T) {
	h := &tipHistory{jobs: map[int64]string{6: cancelled, 7: gateFailed, 8: cancelled}}
	h.install(t)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		for id := int64(8); id >= 6; id-- {
			h.runs = append(h.runs, apiRun{ID: id, HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: "completed", CreatedAt: start.Add(time.Duration(id-8) * 10 * time.Minute)})
		}
		h.runs[0].Status = "in_progress"
		h.onPoll = func(h *tipHistory) {
			switch len(h.polls) {
			case 2:
				h.runs[0].Status = "completed"
			case 3:
				for i := range h.runs {
					h.runs[i].HeadSHA = "bbbbbbb"
				}
			}
		}
		if err := runStartTip([]string{"-repo", "o/r"}); err != nil || len(h.sent) != 1 || h.sent[0].Sub(start) != 10*time.Minute || len(h.handoffs) != 0 {
			t.Fatalf("new main should run after ten minutes, err %v attempts %v handoffs %v", err, h.sent, h.handoffs)
		}
	})
}

func TestTipWaiter_StaleHistoryCannotStartAnotherRun(t *testing.T) {
	h := &tipHistory{}
	h.onPoll = func(h *tipHistory) {
		if len(h.polls) == 2 {
			h.runs = nil
		}
		if len(h.polls) == 3 {
			h.runs = []apiRun{{ID: 101, HeadSHA: "aaaaaaa", DisplayTitle: tipTitle, Status: "completed"}}
		}
	}
	h.install(t)
	synctest.Test(t, func(t *testing.T) {
		if err := runStartTip([]string{"-repo", "o/r"}); err != nil || len(h.sent) != 1 || len(h.handoffs) > 0 || len(h.polls) != 3 {
			t.Fatalf("stale history: err %v, attempts %v, polls %v", err, h.sent, h.polls)
		}
	})
}
