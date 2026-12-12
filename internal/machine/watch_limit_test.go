package machine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Also run against the last single-document reader. Three nondefault values
// distinguish a successful read from falling back to the defaults.
func TestMachineWatchLimitPreservesCeiling(t *testing.T) {
	dir := t.TempDir()
	const first = "ceiling:\n  sessions: 17\n  free_memory_gb: 3.5\n  load: 14.5\n"
	const second = "watches:\n  max_waiting_per_owner: 40\n"
	want := Ceiling{Sessions: 17, FreeMemoryGB: 3.5, Load: 14.5, FreeSource: SourceFile}
	for _, body := range []string{first, first + "---\n" + second} {
		writeMachineYAML(t, dir, body)
		got, err := LoadCeiling(dir, 48)
		if err != nil || got != want {
			t.Fatalf("load %q = %+v, %v, want %+v", body, got, err, want)
		}
		if data, err := os.ReadFile(filepath.Join(dir, FileName)); err != nil || string(data) != body {
			t.Fatalf("file changed on load: %q, %v", data, err)
		}
		t.Logf("loaded %+v with unchanged input", got)
	}
	writeMachineYAML(t, dir, first+second)
	if _, err := LoadCeiling(dir, 48); err == nil || !strings.Contains(err.Error(), "watches") {
		t.Fatalf("watches in the first document: %v, want a refusal naming watches", err)
	}
}

func TestMachineWatchLimitEmptyDocumentsKeepCeiling(t *testing.T) {
	const first = "ceiling: {sessions: 17, free_memory_gb: 3.5, load: 500}\n"
	const watches = "---\nwatches:\n  max_waiting_per_owner: 40\n"
	ceiling := Ceiling{Sessions: 17, FreeMemoryGB: 3.5, Load: 500, FreeSource: SourceFile}
	for _, tc := range []struct {
		name, tail string
		limit      int
	}{
		{"trailing_separator", "---\n", 0},
		{"commented_out", "---\n# watches:\n#   max_waiting_per_owner: 40\n", 0},
		{"after_limit", watches + "---\n", 40},
		{"multiple_trailers", watches + "---\n# notes\n---", 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeMachineYAML(t, dir, first+tc.tail)
			got, err := LoadSettings(dir, 48)
			want := Settings{Ceiling: ceiling, MaxWaitingPerOwner: tc.limit}
			if err != nil || got != want {
				t.Fatalf("settings = %+v, %v, want %+v", got, err, want)
			}
		})
	}
}

func TestMachineWatchLimitDefaults(t *testing.T) {
	dir := t.TempDir()
	check := func(want int) {
		t.Helper()
		got, err := LoadSettings(dir, 48)
		if err != nil || got.Ceiling != CeilingFor(48) || got.MaxWaitingPerOwner != want {
			t.Fatalf("settings = %+v, %v, want default ceiling and watch override %d", got, err, want)
		}
	}
	check(0) // no file
	for _, body := range []string{"", "ceiling: {}", "ceiling: {}\n---\nwatches: {}"} {
		writeMachineYAML(t, dir, body)
		check(0)
	}
	writeMachineYAML(t, dir, "ceiling: {}\n---\nwatches: {max_waiting_per_owner: 37}")
	check(37)
}

func TestMachineWatchLimitRejectsBadSettings(t *testing.T) {
	t.Run("first_document_scanner_error", func(t *testing.T) {
		dir := t.TempDir()
		writeMachineYAML(t, dir, "---\n@\n---\nwatches: {}\n")
		_, err := LoadSettings(dir, 48)
		if err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "watches.max_waiting_per_owner") {
			t.Fatalf("want a first-document error on line 2, got %v", err)
		}
	})

	const first = "ceiling: {sessions: 17}\n---\n"
	const key = "watches:\n  max_waiting_per_owner: "
	for _, tc := range []struct{ body, line string }{
		{key + "0", "4"},
		{key + "-1", "4"},
		{key + "2.5", "4"},
		{key + "2.0", "4"},
		{key + "'40'", "4"},
		{key + "true", "4"},
		{key, "4"},
		{key + "9223372036854775808", "4"},
		{key + "[1, 2]", "4"},
		{key + "[", "4"},
		{key + "*unknown", "4"},
		{key + "*unknown\n# max_waiting_per_owner: 40\n", "4"},
		{"watches: *unknown\n# max_waiting_per_owner: 40\n", "3"},
		{"- watches", "3"},
		{"]", "3"},
		{"@", "3"},
		{"null", "3"},
		{"''", "3"},
		{"&empty", "3"},
		{"watches:\n  # max_waiting_per_owner: 40\n", "3"},
		{"watch: {}", "3"},
		{"watches: 40", "3"},
		{"watches:\n  max_waiting: 4", "4"},
		{key + "4\n  max_waiting_per_owner: 5", "5"},
		{key + "4\nwatches: {}", "5"},
		{key + "4\n---\nwatches: {}", "6"},
		{"# empty\n---\nwatches: {}", "5"},
		{key + "4\n---\n---\nwatches: {}", "7"},
		{key + "4\n---\n---\n]", "7"},
	} {
		dir := t.TempDir()
		writeMachineYAML(t, dir, first+tc.body)
		_, err := LoadCeiling(dir, 48)
		if err == nil || !strings.Contains(err.Error(), FileName) ||
			!strings.Contains(err.Error(), "watches.max_waiting_per_owner") ||
			!strings.Contains(err.Error(), "line "+tc.line) || strings.ContainsAny(err.Error(), "\r\n") {
			t.Errorf("%q: got %v, want one line naming the file, watch limit and line %s", tc.body, err, tc.line)
		}
	}
}
