package machine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestGate_HighLoadOnIdleMac(t *testing.T) {
	r := Reading{Awake: 39, AwakeOK: true, FreeGB: 16, FreeOK: true, Load: 45, LoadOK: true, CPU: 19, CPUOK: true}
	var g Gate
	now := time.Unix(1000, 0)
	g.Step(r, DefaultCeiling, now)
	if ok, words := g.Admit(); !ok || words != "" {
		t.Fatalf("idle CPU with 16 GB free: wake refused: %q", words)
	}
	if ok, words := g.Admit(); ok || !strings.Contains(words, "40 awake sessions at or over 40") || strings.Contains(words, "load 45 at") {
		t.Fatalf("second wake at the session ceiling: %v %q", ok, words)
	}
	r.FreeGB = 8
	g.Step(r, DefaultCeiling, now.Add(time.Minute))
	if ok, words := g.Admit(); ok || !strings.Contains(words, "8.0 GB free at or under 8 GB") || strings.Contains(words, "load 45 at") {
		t.Fatalf("wake at the memory floor: %v %q", ok, words)
	}
}

func TestGate_CPUBusy(t *testing.T) {
	for _, busy := range []float64{90, 98.5, 100} {
		var g Gate
		r := Reading{CPU: busy, CPUOK: true, Load: 24.36, LoadOK: true, FreeGB: 16, FreeOK: true}
		g.Step(r, DefaultCeiling, time.Unix(1000, 0))
		want := fmt.Sprintf("CPU %g%% over 2 s at or over 90%%", busy)
		if ok, words := g.Admit(); ok || !strings.Contains(words, want) {
			t.Errorf("busy CPU at low load: %v %q, want %q", ok, words, want)
		}
		if used, over := g.AdmitExempt(); !used || over != fmt.Sprintf("CPU %g%%/90%%", busy) {
			t.Errorf("exemption at %g%%: %v %q", busy, used, over)
		}
	}
	r := Reading{CPU: 90, CPUOK: true}
	if !Over(r, DefaultCeiling) {
		t.Error("busy CPU needs no load reading")
	}
}

func TestGate_CPUUnreadable(t *testing.T) {
	c := DefaultCeiling
	c.Load = 12.5
	r := Reading{CPU: 100, Load: 12.49, LoadOK: true}
	if Over(r, c) || Over(Reading{}, c) || Over(Reading{Load: 50}, c) {
		t.Fatal("a missing reading or a load below the fallback limit held a wake")
	}
	r.Load = c.Load
	var g Gate
	g.Step(r, c, time.Unix(1000, 0))
	if ok, words := g.Admit(); ok || !strings.Contains(words, "load 12.5 at or over 12.5") || !strings.Contains(words, "CPU unreadable") {
		t.Fatalf("at configured fallback: %v %q", ok, words)
	}
}

func TestGate_CPUClearing(t *testing.T) {
	var g Gate
	now := time.Unix(1000, 0)
	r := Reading{CPU: 95, CPUOK: true, Load: 45, LoadOK: true}
	g.Step(r, DefaultCeiling, now)
	r.CPU = 89.5
	now = now.Add(time.Minute)
	g.Step(r, DefaultCeiling, now)
	if ok, words := g.Admit(); ok || !strings.Contains(words, "clearing") || !strings.Contains(words, "CPU 89.5% over 2 s, limit 90%") || strings.Contains(words, "load 45/30") {
		t.Fatalf("first reading under: %v %q", ok, words)
	}
	if used, over := g.AdmitExempt(); !used || over != "clearing" {
		t.Fatalf("exemption while clearing: %v %q", used, over)
	}
	if held, cleared := g.Step(r, DefaultCeiling, now.Add(59*time.Second)); !held || cleared {
		t.Fatal("released before a full minute")
	}
	if held, cleared := g.Step(r, DefaultCeiling, now.Add(time.Minute)); held || !cleared {
		t.Fatal("still held after a minute under")
	}
	if ok, words := g.Admit(); !ok {
		t.Fatalf("wake after clearing: %q", words)
	}
}

const cpuHeader = "      cpu\n us sy id\n 13 12 75\n"

func TestCPUWindow_Spike(t *testing.T) {
	for _, tc := range []struct {
		rows string
		want float64
	}{
		{" 59 41  0\n 10  9 81\n", 59.5},
		{" 10  9 81\n 59 41  0\n", 59.5},
		{" 61 39  0\n 56 41  3\n", 98.5},
		{"  0  0 100\n  0  0 100\n", 0},
	} {
		got, err := parseCPUWindow(cpuHeader+tc.rows, 2)
		if err != nil || got != tc.want {
			t.Errorf("intervals %q: got %g, %v, want %g", tc.rows, got, err, tc.want)
		}
	}
}

func TestCPUWindow_Invalid(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":          "",
		"uptime only":    cpuHeader,
		"one interval":   cpuHeader + "10 9 81",
		"extra interval": cpuHeader + "10 9 81\n10 9 81\n10 9 81",
		"wrong section":  "disk\nus sy id\n13 12 75\n10 9 81\n10 9 81",
		"wrong columns":  "cpu\nus id sy\n13 12 75\n10 9 81\n10 9 81",
		"partial":        cpuHeader + "10 9 81\n10 9",
		"not a number":   cpuHeader + "10 9 81\n10 9 xx",
		"negative":       cpuHeader + "10 9 -1\n10 9 81",
		"above 100":      cpuHeader + "10 9 81\n10 9 101",
	} {
		if got, err := parseCPUWindow(raw, 2); err == nil {
			t.Errorf("%s: accepted %g%%", name, got)
		}
	}
}

// Even a complete-looking window is unusable if the reader failed.
func TestCPURead_CommandFailure(t *testing.T) {
	if runtime.GOOS != "darwin" {
		if _, err := CPU(); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("CPU outside macOS: %v", err)
		}
		return
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	script := "#!/bin/sh\nprintf 'cpu\\nus sy id\\n13 12 75\\n61 39 0\\n56 41 3\\n'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "iostat"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if busy, err := CPU(); err == nil {
		t.Fatalf("failed command reported %g%% CPU", busy)
	}
}

func TestCPUWindow_FullMinute(t *testing.T) {
	// iostat repeats the header after 20 rows, counting the uptime row.
	var out strings.Builder
	out.WriteString(cpuHeader)
	for second := 1; second <= 60; second++ {
		if second%20 == 0 {
			out.WriteString("      cpu\n us sy id\n")
		}
		if second == 1 || second == 60 {
			out.WriteString("50 50 0\n")
		} else {
			out.WriteString("30 30 40\n")
		}
	}
	got, err := parseCPUWindow(out.String(), 60)
	if err != nil || got != 3680.0/60 {
		t.Fatalf("mean with both endpoint seconds: %g, %v", got, err)
	}
	for _, s := range []string{
		"", cpuHeader + "10 9 81\n10 9 81",
		strings.TrimSuffix(out.String(), "50 50 0\n"),
		out.String() + "30 30 40\n",
		strings.Replace(out.String(), "40\n      cpu\n us sy id", "40\n      cpu\n us id sy", 1),
		out.String() + "cpu\nus sy id\n",
	} {
		if busy, err := parseCPUWindow(s, 60); err == nil {
			t.Errorf("invalid minute accepted as %g%%", busy)
		}
	}
}
