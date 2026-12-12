package machine

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFleet_ShutdownLeavesAReplacementWriterAlone(t *testing.T) {
	const rig = "sample"
	dir := t.TempDir()
	now := time.Unix(1000, 0)
	path := filepath.Join(dir, FleetDir, "sample.json")
	for _, replacement := range []FleetFile{
		{Rig: rig, PID: os.Getpid() + 1, Time: now, Awake: 5},
		{Rig: "." + rig, PID: os.Getpid(), Time: now, Awake: 5},
	} {
		if err := WriteFleet(dir, replacement); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := ClearFleet(dir, rig, now); err != nil {
			t.Fatal(err)
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
			t.Errorf("shutdown changed replacement %s to %s, err %v", before, after, err)
		}
	}
}

func TestFleet_FinalWriteFailureOnlyRemovesThisWriter(t *testing.T) {
	const rig = "sample"
	for _, tc := range []struct {
		name, writer string
		pid          int
		remove       bool
	}{
		{"own", rig, os.Getpid(), true},
		{"new writer", rig, os.Getpid() + 1, false},
		{"name collision", "." + rig, os.Getpid(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			f := FleetFile{Rig: tc.writer, PID: tc.pid, Time: time.Unix(1000, 0), Awake: 5}
			if err := WriteFleet(dir, f); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, FleetDir, "sample.json")
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
			// JSON cannot encode this year. The old file remains removable.
			badTime := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
			if err := ClearFleet(dir, rig, badTime); err == nil {
				t.Fatal("final write failure went unreported")
			}
			_, err := os.Stat(path)
			if (tc.remove && !errors.Is(err, os.ErrNotExist)) || (!tc.remove && err != nil) {
				t.Fatalf("remove=%v, stat error %v", tc.remove, err)
			}
		})
	}
}
