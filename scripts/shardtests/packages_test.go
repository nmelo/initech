package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

const (
	cmdPath    = "github.com/nmelo/initech/cmd"
	tuiPath    = "github.com/nmelo/initech/internal/tui"
	runnerPath = "github.com/nmelo/initech/scripts/shardtests"
)

// Hold both packages at their first write. Releasing cmd must let the runner
// tests finish while TUI is still blocked, even if cmd failed.
func TestShardPackages_OverlapAndKeepBothFailures(t *testing.T) {
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	args := []string{"-shards", "1", "-shard", "1", "-out", dir}
	all := []testID{{cmdPath, "TestFail"}, {tuiPath, "TestUI"}, {runnerPath, "TestPass"}, {runnerPath, "TestSkip"}}
	list := func([]string) ([]testID, error) { return all, nil }
	var log bytes.Buffer
	synctest.Test(t, func(t *testing.T) {
		started := make(chan string, 3)
		cmd, tui := make(chan struct{}), make(chan struct{})
		bad := errors.New("test failed")
		test := func(a []string, _ string, w io.Writer) packageResult {
			pkg := a[len(a)-3]
			fmt.Fprint(w, pkg)
			started <- pkg
			defer fmt.Fprintln(w, " done")
			switch pkg {
			case cmdPath:
				<-cmd
				return packageResult{ran: []string{"TestFail"}, failed: []string{"TestFail"}, err: bad}
			case tuiPath:
				<-tui
				return packageResult{ran: []string{"TestUI"}, err: bad} // failure outside a test
			default:
				return packageResult{ran: []string{"TestSkip", "TestPass"}}
			}
		}
		done := make(chan error, 1)
		go func() { done <- runShardWith(args, &log, list, test) }()
		synctest.Wait()
		var first []string
		for len(started) > 0 {
			first = append(first, <-started)
		}
		slices.Sort(first)
		if !slices.Equal(first, []string{cmdPath, tuiPath}) {
			t.Errorf("first packages = %v, want cmd and TUI together", first)
		}
		close(cmd)
		synctest.Wait()
		if len(started) != 1 || <-started != runnerPath || len(done) != 0 {
			t.Error("runner tests must run after cmd fails and before TUI finishes")
		}
		close(tui)
		if err := <-done; err == nil || !strings.Contains(err.Error(), cmdPath) || !strings.Contains(err.Error(), tuiPath) {
			t.Errorf("want both failed packages, got %v", err)
		}
	})
	for _, pkg := range []string{cmdPath, tuiPath, runnerPath} {
		if bytes.Count(log.Bytes(), []byte(pkg+" done\n")) != 1 {
			t.Errorf("lost, repeated or interleaved output for %s: %q", pkg, log.String())
		}
	}
	rec, err := readRecord(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rec.all, all) || len(rec.executed) != len(all) {
		t.Fatalf("incomplete shard record: %+v", rec)
	}
	if want := []testID{{cmdPath, "TestFail"}, {tuiPath, packageFailure}}; !slices.Equal(rec.failed, want) {
		t.Errorf("recorded %v, want failed test and failed package %v", rec.failed, want)
	}
	if problems := census([]record{rec}); len(problems) != 0 {
		t.Errorf("lost or duplicate results: %v", problems)
	}
}

type rejectCmdLog struct{}

func (rejectCmdLog) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(cmdPath)) {
		return 0, io.ErrShortWrite
	}
	return len(p), nil
}

func TestShardPackages_LogFailureKeepsTheRecordAndOneDiagnostic(t *testing.T) {
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	list := func([]string) ([]testID, error) {
		return []testID{{cmdPath, "TestBad"}, {tuiPath, "TestGood"}}, nil
	}
	test := func(a []string, _ string, _ io.Writer) packageResult {
		if a[len(a)-3] == cmdPath {
			return packageResult{ran: []string{"TestBad"}, failed: []string{"TestBad"}, err: errors.New("test failed")}
		}
		return packageResult{ran: []string{"TestGood"}}
	}
	err := runShardWith([]string{"-shards", "1", "-shard", "1", "-out", dir}, rejectCmdLog{}, list, test)
	if !errors.Is(err, io.ErrShortWrite) || !strings.Contains(err.Error(), cmdPath) || strings.Contains(err.Error(), "\n") {
		t.Errorf("want both errors on one line, got %q", err)
	}
	rec, err := readRecord(dir)
	if err != nil || !slices.Equal(rec.failed, []testID{{cmdPath, "TestBad"}}) || len(census([]record{rec})) != 0 {
		t.Errorf("lost results after log failure: %+v, %v", rec, err)
	}
}

// A blocked first package must hold back the next even when TUI is present
// under the race detector. Partial selections must not invent a TUI command.
func TestShardPackages_SerialAndPartialSelections(t *testing.T) {
	both := []string{cmdPath, tuiPath, runnerPath}
	for _, tc := range []struct {
		name    string
		flags   []string
		goflags string
		order   []string
	}{
		{"race", []string{"-race"}, "", both},
		{"profile", []string{"-profile"}, "", both},
		{"race in GOFLAGS", nil, "-race", both},
		{"no TUI", nil, "", []string{cmdPath, runnerPath}},
		{"only TUI", nil, "", []string{tuiPath}},
		{"empty", nil, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOFLAGS", tc.goflags)
			args := append([]string{"-shards", "1", "-shard", "1", "-out", t.TempDir()}, tc.flags...)
			var all []testID
			for _, pkg := range tc.order {
				all = append(all, testID{pkg, "TestOne"})
			}
			list := func([]string) ([]testID, error) { return all, nil }
			synctest.Test(t, func(t *testing.T) {
				started := make(chan string, len(tc.order))
				release := make(chan struct{})
				defer close(release)
				test := func(a []string, _ string, _ io.Writer) packageResult {
					started <- a[len(a)-3]
					<-release
					return packageResult{ran: []string{"TestOne"}}
				}
				done := make(chan error, 1)
				go func() { done <- runShardWith(args, io.Discard, list, test) }()
				for _, want := range tc.order {
					synctest.Wait()
					if len(started) != 1 || <-started != want {
						t.Fatalf("want only %s running", want)
					}
					release <- struct{}{}
				}
				err := <-done
				if len(tc.order) == 0 {
					if err == nil || !strings.Contains(err.Error(), "selected no tests") {
						t.Fatalf("empty shard: got %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}
