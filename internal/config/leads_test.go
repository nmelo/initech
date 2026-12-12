package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLeadsValidation(t *testing.T) {
	for _, tc := range []struct{ name, agent, lead string }{
		{"agent", "absent", "super"},
		{"lead", "eng1", "absent"},
		{"remoteAgent", "host:eng1", "super"},
		{"remoteLead", "eng1", "host:super"},
		{"self", "eng1", "eng1"},
		{"empty", "eng1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadText(t, "leads:\n  "+tc.agent+": "+tc.lead+"\n")
			if err == nil || !strings.Contains(err.Error(), "leads") || !strings.Contains(err.Error(), tc.agent) ||
				!strings.Contains(err.Error(), tc.lead) || strings.Contains(err.Error(), "\n") {
				t.Fatalf("got %v, want one error naming the entry %q → %q", err, tc.agent, tc.lead)
			}
		})
	}
}

// An old file gains no leads key, and a new file keeps the setting when
// written back. A reader without that field still sees the same roles.
func TestLeadsLegacy(t *testing.T) {
	for _, settings := range []string{"", "leads: {eng1: super}\n"} {
		p, err := loadText(t, settings)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "copy.yaml")
		if err := Write(path, p); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "leads:") != (settings != "") {
			t.Fatalf("leads presence changed for %q", settings)
		}
		var old struct{ Roles []string }
		if err := yaml.Unmarshal(data, &old); err != nil || strings.Join(old.Roles, ",") != "super,eng1" {
			t.Fatalf("older reader got %v, %v", old.Roles, err)
		}
	}
}
