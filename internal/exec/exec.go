// Package exec wraps os/exec with consistent error handling for external
// command execution. Every initech package that shells out to git, bd,
// or other tools uses the Runner interface from this package instead of calling
// os/exec directly.
//
// This indirection is the primary testing seam for the entire project. Tests
// swap in a fake Runner to verify command invocations without requiring real
// git or bd installations. The DefaultRunner implementation shells out
// to real binaries via os/exec.
//
// All methods return combined stdout+stderr output as a trimmed string.
// Errors wrap the underlying exec error with the command name and captured
// stderr for diagnostics.
package exec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Runner executes external commands. Implementations must be safe for
// concurrent use if callers invoke methods from multiple goroutines.
type Runner interface {
	// Run executes a command in the caller's working directory.
	// Returns combined stdout as a trimmed string, or an error with
	// command name and stderr context.
	Run(name string, args ...string) (string, error)

	// RunInDir executes a command in the specified directory.
	// The directory must exist; no creation or validation is performed.
	RunInDir(dir, name string, args ...string) (string, error)
}

// DefaultRunner shells out to real binaries via os/exec.
// Safe for concurrent use (each call creates an independent exec.Cmd).
type DefaultRunner struct{}

// RunContext executes a command with cancellation, bounding the wait for output
// pipes too (a descendant can inherit them after the command itself exits).
// Runner remains unchanged; callers opt into this method when they need a bound.
func (r *DefaultRunner) RunContext(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))
	if err != nil {
		return output, fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, output)
	}
	return output, nil
}

// Run executes a command in the caller's working directory.
func (r *DefaultRunner) Run(name string, args ...string) (string, error) {
	return r.RunInDir("", name, args...)
}

// RunInDir executes a command in the specified directory.
// If dir is empty, the caller's working directory is used.
func (r *DefaultRunner) RunInDir(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}

	out, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(out))

	if err != nil {
		return output, fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, output)
	}

	return output, nil
}

// ErrTooMuchOutput is OutputInDir's error for a command that printed more
// than its cap.
var ErrTooMuchOutput = errors.New("printed more than its output cap")

// maxNamed is how much of its command an OutputInDir error quotes: an argument
// can be a statement of many thousand bytes, and the error a log line.
const maxNamed = 120

// OutputInDir runs a command in dir and returns its stdout alone, untrimmed,
// ended when ctx ends or when it has printed more than maxBytes: for a large
// answer a parser reads, where a warning on stderr must not be mixed in. Like
// RunContext it is outside Runner; a caller that needs it asks for it.
func (r *DefaultRunner) OutputInDir(ctx context.Context, dir string, maxBytes int, name string, args ...string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = 100 * time.Millisecond
	out := &cappedBuffer{max: maxBytes, full: cancel}
	var stderr bytes.Buffer
	cmd.Stdout = out
	cmd.Stderr = &cappedBuffer{max: 4096, buf: &stderr}
	err := cmd.Run()
	what := name + " " + strings.Join(args, " ")
	if len(what) > maxNamed {
		what = what[:maxNamed] + "..."
	}
	if out.over {
		return "", fmt.Errorf("%s: %w (%d bytes)", what, ErrTooMuchOutput, maxBytes)
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w\n%s", what, err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

// cappedBuffer keeps the first max bytes written to it and drops the rest,
// calling full (when set) once at the first byte over. It never fails a
// write, so the writer is ended by full, not by a broken pipe.
type cappedBuffer struct {
	max  int
	full func()
	buf  *bytes.Buffer // where the bytes go; made on the first write when nil
	over bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.buf == nil {
		b.buf = &bytes.Buffer{}
	}
	keep := min(len(p), b.max-b.buf.Len())
	b.buf.Write(p[:keep])
	if keep < len(p) && !b.over {
		b.over = true
		if b.full != nil {
			b.full()
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	if b.buf == nil {
		return ""
	}
	return b.buf.String()
}
