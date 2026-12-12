// Package cirun defines the full-suite job set for tip scheduling and CI verdicts.
package cirun

import (
	"fmt"
	"sort"

	"gopkg.in/yaml.v3"
)

// TipTitle is the run-name of a tip dispatch in ci.yml.
const TipTitle = "Tip run"

// Job is one job of a run.
type Job struct {
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
	Steps      []struct {
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
	} `json:"steps"`
}

// ExpectedJobs is ci.yml's job keys, sorted.
func ExpectedJobs(ciYAML []byte) ([]string, error) {
	var wf struct {
		Jobs map[string]yaml.Node `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(ciYAML, &wf); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(wf.Jobs))
	for k := range wf.Jobs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}

// Full reports whether the run covered the whole suite: its jobs are exactly expected
// and each one ran to success or failure. The reason says why not.
func Full(expected []string, jobs []Job) (bool, string) {
	if len(expected) == 0 {
		return false, "no job list for its commit"
	}
	want := map[string]bool{}
	for _, e := range expected {
		want[e] = true
	}
	seen := map[string]bool{}
	for _, j := range jobs {
		if !want[j.Name] {
			return false, "unexpected job " + j.Name
		}
		if seen[j.Name] {
			return false, "job " + j.Name + " twice"
		}
		seen[j.Name] = true
		if j.Conclusion != "success" && j.Conclusion != "failure" {
			return false, fmt.Sprintf("job %s %s", j.Name, conclusionWord(j.Conclusion))
		}
	}
	for _, e := range expected {
		if !seen[e] {
			return false, "missing job " + e
		}
	}
	return true, ""
}

func conclusionWord(c string) string {
	if c == "" {
		return "did not finish"
	}
	return c
}
