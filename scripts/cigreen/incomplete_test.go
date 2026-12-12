package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecide_IncompleteTipsExplainNotYet(t *testing.T) {
	tip := func(id int64, conclusion string, jobs []Job) Run {
		t.Helper()
		var r Run
		data := fmt.Sprintf(`{"id":%d,"event":"workflow_dispatch","display_title":"Tip run","head_branch":"main","conclusion":"%s"}`, id, conclusion)
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			t.Fatal(err)
		}
		r.Contains, r.Expected, r.Jobs = true, set, jobs
		return r
	}
	stopped := tip(2, "cancelled", nil)
	blocked := tip(1, "failure", nil)
	if err := json.Unmarshal([]byte(`[{"name":"gate","conclusion":"failure","steps":[{"name":"Wait for the shared Mac host (load gate)","conclusion":"failure"}]},{"name":"full-suite-1","conclusion":"skipped"}]`), &blocked.Jobs); err != nil {
		t.Fatal(err)
	}
	unknown := tip(8, "failure", []Job{{Name: "gate", Conclusion: "failure"}})
	manual := fullRun(3, "workflow_dispatch", "cancelled")
	manual.Jobs = nil
	other := stopped
	other.Contains = false
	missing := tip(6, "success", []Job{{Name: "gate", Conclusion: "success"}})
	setup := tip(7, "failure", nil)
	if err := json.Unmarshal([]byte(`[{"name":"gate","conclusion":"failure","steps":[{"name":"Set up Go","conclusion":"failure"},{"name":"Wait for the shared Mac host (load gate)","conclusion":"skipped"}]}]`), &setup.Jobs); err != nil {
		t.Fatal(err)
	}
	branch, push := stopped, stopped
	// A tip title outside main or outside a dispatch is not a main tip.
	if err := json.Unmarshal([]byte(`{"head_branch":"topic"}`), &branch); err != nil {
		t.Fatal(err)
	}
	push.Event = "push"
	for _, tc := range []struct {
		runs []Run
		last string
	}{
		{[]Run{tip(5, "cancelled", nil), manual, other, stopped}, "not yet: 2 tip runs did not finish (cancelled)"},
		{[]Run{blocked}, "not yet: 1 tip run did not finish (load gate)"},
		{[]Run{blocked, stopped}, "not yet: 2 tip runs did not finish (load gate, cancelled)"},
		{[]Run{unknown}, "not yet: 1 tip run did not finish (gate)"},
		{[]Run{setup}, "not yet: 1 tip run did not finish (gate setup)"},
		{[]Run{missing}, "not yet: 1 tip run did not finish (incomplete jobs)"},
		{[]Run{manual, other, branch, push}, "not yet: no full run contains it"},
	} {
		v, lines := decide(tc.runs)
		if v != NotYet || lines[len(lines)-1] != tc.last {
			t.Errorf("got %v %v, want %q", v, lines, tc.last)
		}
	}
	for _, conclusion := range []string{"failure", "success"} {
		v, _ := decide([]Run{stopped, blocked, fullRun(4, "workflow_dispatch", conclusion)})
		if v == NotYet {
			t.Errorf("incomplete tips hid a full %s", conclusion)
		}
	}
}

type missingCommit struct{}

func (missingCommit) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"workflow_runs":[{"event":"workflow_dispatch","head_sha":"0000000000000000000000000000000000000000"}]}`))}, nil
}

func TestRun_MissingCommitWarningPrecedesVerdict(t *testing.T) {
	t.Setenv("GH_TOKEN", "fixture")
	transport, flags, args, out := http.DefaultTransport, flag.CommandLine, os.Args, os.Stdout
	t.Cleanup(func() { http.DefaultTransport, flag.CommandLine, os.Args, os.Stdout = transport, flags, args, out })
	http.DefaultTransport = missingCommit{}
	flag.CommandLine = flag.NewFlagSet("cigreen", flag.ContinueOnError)
	os.Args = []string{"cigreen", "HEAD"}
	path := filepath.Join(t.TempDir(), "output")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = f
	v, err := run()
	os.Stdout = out
	if e := f.Close(); e != nil {
		t.Fatal(e)
	}
	if err != nil || v != NotYet {
		t.Fatalf("run returned %v, %v", v, err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "1 run(s) at commits this clone lacks") || !strings.HasSuffix(string(data), "  not yet: no full run contains it\n") {
		t.Fatalf("want missing-commit warning then verdict, got %q (%v)", data, err)
	}
}
