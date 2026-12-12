package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
)

type packageResult struct {
	ran, failed []string
	err         error
}

// testPackage keeps the events already reported even when go test exits
// unsuccessfully. Open the optional profile before starting the process so
// every started command has a waiter.
func testPackage(args []string, prefix string, log io.Writer) (result packageResult) {
	cmd := exec.Command("go", args...)
	if env := shardCommandEnv(prefix); env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.Stderr = os.Stderr
	var file *os.File
	if prefix != "" {
		var err error
		file, err = os.Create(prefix + ".events.json")
		if err != nil {
			return packageResult{err: err}
		}
		defer func() { result.err = errors.Join(result.err, file.Close()) }()
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return packageResult{err: err}
	}
	if err := cmd.Start(); err != nil {
		return packageResult{err: err}
	}
	var events io.Reader = stdout
	if file != nil {
		events = io.TeeReader(stdout, file)
	}
	result.ran, result.failed = relay(events, log)
	result.err = cmd.Wait()
	return result
}

// runPackages returns one result per package in order, including failures.
// In each ordinary shard TUI takes longer than all its neighbours combined.
// Stream it live and collect the smaller packages' logs separately so two
// tests never write into the middle of one another's output.
func runPackages(order []string, serial bool, out io.Writer, run func(string, io.Writer) packageResult) ([]packageResult, error) {
	results := make([]packageResult, len(order))
	tui := -1
	if !serial && len(order) > 1 {
		tui = slices.Index(order, "github.com/nmelo/initech/internal/tui")
	}
	var wg sync.WaitGroup
	var other bytes.Buffer
	log := out
	if tui >= 0 {
		wg.Go(func() { results[tui] = run(order[tui], out) })
		log = &other
	}
	for i, pkg := range order {
		if i != tui {
			results[i] = run(pkg, log)
		}
	}
	wg.Wait()
	_, err := other.WriteTo(out)
	return results, err
}
