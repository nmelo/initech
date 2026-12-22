package cmd

import (
	"strings"
	"testing"
)

// status shows what a Claude seat runs beside what initech.yaml gave it, for
// text and --json; what is not known says so and why, never a difference.
func TestStatus_ShowsEachSeatsModelAndEffort(t *testing.T) {
	t.Setenv("INITECH_AGENT", "")
	r := paneReply(windowOneNumbers())
	value := func(given, running, state, reason string) string {
		return `{"given":` + given + `,"running":` + running + `,"state":"` + state + `","reason":"` + reason + `"}`
	}
	seat := func(name, typ, check string) string {
		s := `{"name":"` + name + `","alive":true,"visible":true,"activity":"idle","agent_type":"` + typ + `"`
		if check != "" {
			s += `,"model_check":` + check
		}
		return s + `}`
	}
	r.Data = `[` + strings.Join([]string{
		seat("same", "claude-code", `{"model":`+value(`"claude-opus-5-6"`, `"claude-opus-5-6"`, "same", "")+`,"effort":`+value(`"high"`, `"high"`, "same", "")+`,"reports":0}`),
		seat("moved", "claude-code", `{"model":`+value(`"claude-opus-5-6"`, `"claude-opus-4-8"`, "differs", "")+`,"effort":`+value(`"high"`, `"high"`, "same", "")+`,"reports":1}`),
		seat("alias", "claude-code", `{"model":`+value(`"opus"`, `"claude-opus-5-6"`, "not known", "initech.yaml names an alias")+`,"effort":`+value(`null`, `"high"`, "not known", "initech.yaml names no effort")+`,"reports":0}`),
		seat("blind", "claude-code", `{"model":`+value(`"claude-opus-5-6"`, `null`, "not known", "no usable session file for its process")+`,"effort":`+value(`null`, `null`, "not known", "x")+`,"reports":0}`),
		seat("codex", "codex", `{"model":`+value(`null`, `null`, "not known", "not a Claude seat")+`,"effort":`+value(`null`, `null`, "not known", "not a Claude seat")+`,"reports":0}`),
		seat("older", "claude-code", ""),
	}, ",") + `]`
	t.Run("text", func(t *testing.T) {
		out := runStatusWith(t, r, false, false)
		rows := map[string]string{}
		for _, l := range strings.Split(out, "\n") {
			if f := strings.Fields(l); len(f) > 0 {
				rows[f[0]] = l
			}
		}
		for name, want := range map[string]string{
			"same":  " claude-opus-5-6 high",
			"moved": "[runs claude-opus-4-8 high, initech.yaml gives claude-opus-5-6 high]",
			"alias": "claude-opus-5-6 high (initech.yaml: opus)",
			"blind": "model not known: no usable session file for its process",
		} {
			if !strings.HasSuffix(strings.TrimRight(rows[name], " "), want) {
				t.Errorf("%s row %q, want %q at its end", name, rows[name], want)
			}
		}
		for _, name := range []string{"codex", "older"} {
			if strings.Contains(rows[name], "model") || strings.Contains(rows[name], "opus") {
				t.Errorf("%s row %q names a model", name, rows[name])
			}
		}
		if strings.Count(out, "[runs ") != 1 {
			t.Errorf("a seat that does not differ is marked: %s", out)
		}
	})
	t.Run("json", func(t *testing.T) {
		rows := l6omObjects(t, runStatusWith(t, r, true, false))
		states := map[string]string{"same": "same", "moved": "differs", "alias": "not known", "blind": "not known", "codex": "not known", "older": "not known"}
		if len(rows) != len(states) {
			t.Fatalf("%d rows", len(rows))
		}
		for _, row := range rows {
			name := row["role"].(string)
			model := row["model_check"].(map[string]any)["model"].(map[string]any)
			if model["state"] != states[name] {
				t.Errorf("%s: %v, want %s", name, model, states[name])
			}
			if (model["state"] == "not known") != (model["reason"] != nil) {
				t.Errorf("%s: %v without its reason", name, model)
			}
			if name == "older" && model["reason"] != "not reported by this initech" {
				t.Errorf("older initech: %v", model)
			}
		}
	})
}
