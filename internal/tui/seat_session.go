package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// seat_session.go ties a conversation file to the seat's own process. The
// journal follows the newest file in the seat's folder, and a claude the seat
// starts there (claude -p in its shell) writes one too, so the file alone
// does not say whose it is. Claude Code keeps sessions/<pid>.json beside its
// projects folder for each live process, naming the session it runs now.
//
// The file is undocumented. Only its pid, procStart and sessionId are read,
// and only from the seat's own process's file. Every doubt is no answer.

// seatProcs reads the process table. A variable so tests give their own.
var seatProcs = struct {
	parent func(int) (int, error)
	name   func(int) (string, error)
	start  func(int) (time.Time, error)
}{connParentPID, connProcessName, connProcessStart}

// sessionProcStart is how the session file writes a process's start, in UTC.
const sessionProcStart = "Mon Jan _2 15:04:05 2006"

// ownSession is the session the seat's own claude runs now, or "" and why.
func (p *Pane) ownSession() (id, why string) {
	if p.jsonlDir == "" || p.pid <= 0 {
		return "", modelNoSessionFile
	}
	dir := filepath.Join(filepath.Dir(filepath.Dir(p.jsonlDir)), "sessions")
	p.mu.Lock()
	claude := p.modelWatch.claude
	p.mu.Unlock()
	if claude != 0 {
		if id := readSessionFile(dir, claude); id != "" {
			return id, ""
		}
	}
	// A seat's sh wrapper can start a second claude when --continue finds
	// nothing, so a process that no longer answers is looked for again.
	claude = outermostClaude(p.pid, sessionPIDs(dir))
	id = readSessionFile(dir, claude)
	if id == "" {
		return "", modelNoSessionFile
	}
	p.mu.Lock()
	p.modelWatch.claude = claude
	p.mu.Unlock()
	return id, ""
}

// sessionPIDs is the processes that have a session file, from the file names.
func sessionPIDs(dir string) map[int]bool {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	pids := make(map[int]bool)
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		if pid, err := strconv.Atoi(name); ok && err == nil && pid > 0 {
			pids[pid] = true
		}
	}
	return pids
}

// outermostClaude is the seat's own claude: the pane's process when that is
// claude, else the one under it with no claude in between. A claude the seat
// starts itself always has the seat's above it. 0 for none, two or a failed
// read.
func outermostClaude(root int, sessions map[int]bool) int {
	isClaude := func(pid int) bool {
		name, err := seatProcs.name(pid)
		return sessions[pid] || err != nil || name == "claude"
	}
	if isClaude(root) {
		return root
	}
	found := 0
	for pid := range sessions {
		cur := pid
		for range 32 {
			parent, err := seatProcs.parent(cur)
			if err != nil || parent <= 1 {
				break
			}
			if parent == root {
				if found != 0 {
					return 0
				}
				found = pid
				break
			}
			if isClaude(parent) {
				break
			}
			cur = parent
		}
	}
	return found
}

// readSessionFile is the session pid's file names, "" unless the file is
// about the process alive now: a pid is used again, so its start must match.
func readSessionFile(dir string, pid int) string {
	if pid <= 0 {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(pid)+".json"))
	var s struct {
		PID       int    `json:"pid"`
		ProcStart string `json:"procStart"`
		SessionID string `json:"sessionId"`
	}
	if err != nil || json.Unmarshal(b, &s) != nil || s.PID != pid {
		return ""
	}
	wrote, err := time.Parse(sessionProcStart, s.ProcStart)
	if err != nil {
		return ""
	}
	started, err := seatProcs.start(pid)
	if err != nil || started.Sub(wrote).Abs() > time.Second {
		return ""
	}
	return s.SessionID
}
