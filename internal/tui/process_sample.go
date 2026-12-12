package tui

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A window shares one immutable process tree between the memory monitor,
// top and the machine ceiling. Only workers (or the initial boot check)
// take mu. Rendering can always read the last good sample without waiting.
type processSampler struct {
	read   func() (*procTree, error) // defaults to readResourceTree
	mu     sync.Mutex
	latest atomic.Pointer[procTree]
}

// sampleProcesses serializes reads and rechecks freshness after any other reader.
// A zero cutoff requests a new list for the monitor round.
func (t *TUI) sampleProcesses(since time.Time, read func() (*procTree, error)) (*procTree, error) {
	s := &t.processes
	s.mu.Lock()
	defer s.mu.Unlock()
	if tree := s.latest.Load(); tree != nil && !since.IsZero() && tree.taken.After(since) {
		return tree, nil
	}
	if read == nil {
		read = readResourceTree
	}
	tree, err := read()
	// Only a successful read ends an outage. Serving a cached tree above
	// must not rearm the warning between two failed polls.
	t.ceiling.noteUnreadable("process table", err)
	if err != nil {
		return nil, err
	}
	s.latest.Store(tree)
	return tree, nil
}

// readResourceTree reads only numeric columns and the executable name.
// Keep comm last: it can be a path containing spaces.
func readResourceTree() (*procTree, error) {
	taken := time.Now()
	out, err := exec.Command("ps", "-eo", "pid=,ppid=,rss=,comm=").Output()
	if err != nil {
		return nil, err
	}
	tree := &procTree{taken: taken, byPID: map[int]procEntry{}, children: map[int][]int{}}
	for line := range strings.SplitSeq(string(out), "\n") {
		var cols [3]string
		for i := range cols {
			line = strings.TrimLeft(line, " \t")
			end := strings.IndexAny(line, " \t")
			if end < 0 {
				break
			}
			cols[i], line = line[:end], line[end:]
		}
		pid, e1 := strconv.Atoi(cols[0])
		parent, e2 := strconv.Atoi(cols[1])
		rss, e3 := strconv.ParseInt(cols[2], 10, 64)
		comm := strings.TrimSpace(line)
		if e1 != nil || e2 != nil || e3 != nil || pid <= 0 || parent < 0 || rss < 0 || comm == "" {
			continue
		}
		_, claude := classifyComm(comm)
		tree.byPID[pid] = procEntry{pid: pid, ppid: parent, claude: claude, rssKB: rss, comm: strings.Clone(filepath.Base(comm))}
		tree.children[parent] = append(tree.children[parent], pid)
	}
	if len(tree.byPID) == 0 {
		return nil, errors.New("empty process list")
	}
	return tree, nil
}

// maxRSS includes the shell wrapper and all its descendants. Summing
// would count shared pages repeatedly. A missing pane contributes zero.
func (tree *procTree) maxRSS(pid int) int64 {
	if pid <= 0 || tree == nil {
		return 0
	}
	var largest int64
	stack := []int{pid}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		largest = max(largest, tree.byPID[cur].rssKB)
		stack = append(stack, tree.children[cur]...)
	}
	return largest
}
