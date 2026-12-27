package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

// resource.idle_suspend is read; absent, alone or beside auto_suspend, it is
// off, and 10m is the least that loads.
func TestIdleSuspend_IsReadAndOffWhenAbsent(t *testing.T) {
	for _, c := range []struct {
		yaml string
		want time.Duration
		auto bool
	}{
		{"", 0, false},
		{"resource:\n  auto_suspend: true\n", 0, true},
		{"resource:\n  idle_suspend: 10m\n", 10 * time.Minute, false},
		{"resource:\n  auto_suspend: true\n  idle_suspend: 1h\n", time.Hour, true},
	} {
		p, err := loadStuckYAML(t, c.yaml)
		if err != nil {
			t.Errorf("%q: %v", c.yaml, err)
			continue
		}
		if got := p.Resource.IdleSuspend.Value(); got != c.want || p.Resource.AutoSuspend != c.auto {
			t.Errorf("%q: idle_suspend %v, auto_suspend %v; want %v, %v", c.yaml, got, p.Resource.AutoSuspend, c.want, c.auto)
		}
	}
}

// A value that cannot be used fails the load with the key, the line and why.
func TestIdleSuspend_AWrongValueFailsTheLoad(t *testing.T) {
	for bad, why := range map[string]string{
		"5m":     `"5m" is less than 10m`,
		"9m59s":  `"9m59s" is less than 10m`,
		"0s":     `"0s" is less than 10m`,
		"-30m":   `"-30m" is less than 10m`,
		"soon":   `"soon" is not a duration such as 30m or 1h`,
		"30":     `"30" is not a duration such as 30m or 1h`,
		`""`:     `"" is not a duration such as 30m or 1h`,
		"[30m]":  "is not a duration such as 30m or 1h",
		"{a: b}": "is not a duration such as 30m or 1h",
	} {
		_, err := loadStuckYAML(t, "resource:\n  idle_suspend: "+bad+"\n")
		if err == nil {
			t.Errorf("idle_suspend: %s loaded", bad)
			continue
		}
		if !strings.Contains(err.Error(), "line 5: resource.idle_suspend: ") || !strings.Contains(err.Error(), why) {
			t.Errorf("idle_suspend: %s: error %q, want line 5, the key and %s", bad, err, why)
		}
	}
}

// Writing the config keeps the value as it was written, and never adds it.
func TestIdleSuspend_AWriteKeepsItAsWritten(t *testing.T) {
	for _, c := range []struct{ yaml, want string }{
		{"resource:\n  idle_suspend: 1800s\n", "idle_suspend: 1800s"},
		{"resource:\n  auto_suspend: true\n", ""},
	} {
		p, err := loadStuckYAML(t, c.yaml)
		if err != nil {
			t.Fatal(err)
		}
		path := t.TempDir() + "/initech.yaml"
		if err := Write(path, p); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(path)
		if c.want == "" && strings.Contains(string(b), "idle_suspend: ") && !strings.Contains(string(b), "#   idle_suspend: ") {
			t.Errorf("a write added the key:\n%s", b)
		}
		if !strings.Contains(string(b), c.want) {
			t.Errorf("a write lost %q:\n%s", c.want, b)
		}
	}
}

// The init example names it below auto_suspend, commented out.
func TestIdleSuspend_IsInTheInitExample(t *testing.T) {
	for _, e := range configExamples {
		if e.key != "resource" {
			continue
		}
		auto, idle := strings.Index(e.text, "#   auto_suspend: true"), strings.Index(e.text, "#   idle_suspend: 30m")
		if auto < 0 || idle < auto {
			t.Fatalf("idle_suspend is not below auto_suspend:\n%s", e.text)
		}
		return
	}
	t.Fatal("no resource example")
}
