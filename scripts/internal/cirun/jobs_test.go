package cirun

import (
	"slices"
	"testing"
)

func TestCoverage_RequiresEveryWorkflowJobExactlyOnce(t *testing.T) {
	expected, err := ExpectedJobs([]byte("jobs:\n  gate: {}\n  full-suite-1: {}\n"))
	if err != nil || !slices.Equal(expected, []string{"full-suite-1", "gate"}) {
		t.Fatalf("job keys %v, error %v", expected, err)
	}
	gate := Job{Name: "gate", Conclusion: "success"}
	shard := Job{Name: "full-suite-1", Conclusion: "failure"}
	if ok, why := Full(expected, []Job{gate, shard}); !ok {
		t.Fatalf("red shard ran: %s", why)
	}
	for _, jobs := range [][]Job{nil, {gate}, {gate, shard, shard}, {gate, shard, {Name: "extra", Conclusion: "success"}}, {gate, {Name: "full-suite-1", Conclusion: "skipped"}}} {
		if ok, why := Full(expected, jobs); ok || why == "" {
			t.Errorf("accepted incomplete set %v or missing reason %q", jobs, why)
		}
	}
	if ok, _ := Full(nil, nil); ok {
		t.Error("empty workflow and no jobs counted as full")
	}
}
