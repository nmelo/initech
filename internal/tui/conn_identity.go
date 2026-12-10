// conn_identity.go attributes a command (cron, watch, strip, a serve send) to
// the agent whose pane it runs in.
//
// What it protects: an agent, or a script it runs, acting for another pane by
// mistake (a copied command, a stale environment, a shell snapshot carrying
// another rig's INITECH_AGENT and INITECH_SOCKET). It is not a wall against
// same-UID processes, which can write the rig's files and talk to its socket
// anyway.
//
// The proof is the caller's process tree: a walk up from the calling process
// to one of this window's panes. Only where that walk ends at PID 1 without
// passing any initech process (a session moved under Claude Code's background
// host, a double-forked child) does a pane key from the request count
// (pane_key.go). A walk that passes another initech process is refused, key or
// no key: that is a pane of another rig or window. INITECH_AGENT and the
// request's names are never evidence.
package tui

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// connIdentityRule and the platform refusals name no command: the check is
// shared, and each command answers in these words or its own.
const connIdentityRule = "this command acts for the agent whose pane runs it; run it from inside that agent's pane"
const connWindowsRefusal = "this command is not available on Windows in this release: initech cannot tell which agent's pane a call comes from over this transport"

type connIdentity struct {
	agent string
}

type connPaneProcess struct {
	pid      int
	identity connIdentity
}

func connPlatformError(platform string) error {
	switch platform {
	case "darwin", "linux":
		return nil
	case "windows":
		return fmt.Errorf("%s", connWindowsRefusal)
	default:
		return fmt.Errorf("this command is not available on %s: initech cannot tell which agent pane a call comes from there", platform)
	}
}

// identifyConnection is the agent whose pane conn's caller runs in: by the
// process walk, or, for a chain that ends at PID 1 with no initech process
// in it, by the pane key the request carries (key; "" when none was sent).
func (t *TUI) identifyConnection(conn net.Conn, key string) (connIdentity, error) {
	if err := connPlatformError(runtime.GOOS); err != nil {
		return connIdentity{}, err
	}
	pid, err := connPeerPID(conn)
	if err != nil {
		return connIdentity{}, fmt.Errorf("%s; could not identify your pane: %w", connIdentityRule, err)
	}
	var processes []connPaneProcess
	var names []string
	if !t.runOnMain(func() {
		for _, pv := range t.panes {
			if p, ok := pv.(*Pane); ok {
				p.mu.Lock()
				names = append(names, p.name)
				if p.alive && !p.suspended && p.pid > 0 {
					processes = append(processes, connPaneProcess{pid: p.pid, identity: connIdentity{
						agent: p.name,
					}})
				}
				p.mu.Unlock()
			}
		}
	}) {
		return connIdentity{}, fmt.Errorf("could not identify your pane: TUI shutting down")
	}
	id, end := walkAncestry(pid, processes, connParentPID, procIsInitech)
	return identityFrom(id, end, key, names, currentPaneKey())
}

// identityFrom turns a walk's end into an identity or one refusal line. The
// key is consulted only on an orphaned chain (walkOrphan), and only for an
// agent of this process (names). No line names the key.
func identityFrom(id connIdentity, end walkEnd, key string, names []string, rig *rigPaneKey) (connIdentity, error) {
	switch end {
	case walkPane:
		return id, nil
	case walkOtherInitech:
		return connIdentity{}, fmt.Errorf("%s; could not identify your pane: the call comes from a pane of another initech window or rig", connIdentityRule)
	case walkOrphan:
		if key == "" {
			return connIdentity{}, fmt.Errorf("%s; could not identify your pane: it runs outside the pane's processes and sent no pane key", connIdentityRule)
		}
		if rig != nil {
			for _, n := range names {
				if rig.matches(key, n) {
					return connIdentity{agent: n}, nil
				}
			}
		}
		return connIdentity{}, fmt.Errorf("%s; could not identify your pane: its pane key is not one of this rig's agents'", connIdentityRule)
	}
	return connIdentity{}, fmt.Errorf("%s; could not identify your pane", connIdentityRule)
}

// walkEnd is where a walk up a caller's process tree stopped.
type walkEnd int

const (
	walkLost         walkEnd = iota // a read failed, a cycle, too deep or too slow: no proof
	walkPane                        // reached one of the panes
	walkOrphan                      // reached PID 1 without passing any initech process
	walkOtherInitech                // passed an initech process above the caller
)

// walkAncestry walks up from pid (the caller) to a pane, to PID 1, or to an
// initech process above the caller (isInitech; the caller itself may be the
// initech CLI). parent and isInitech read the process table.
func walkAncestry(pid int, panes []connPaneProcess, parent func(int) (int, error), isInitech func(int) (bool, error)) (connIdentity, walkEnd) {
	visited := make(map[int]bool)
	deadline := time.Now().Add(time.Second)
	for depth := 0; depth < 128 && time.Now().Before(deadline); depth++ {
		if pid == 1 {
			return connIdentity{}, walkOrphan
		}
		if pid < 1 || visited[pid] {
			return connIdentity{}, walkLost
		}
		visited[pid] = true
		for _, p := range panes {
			if p.pid == pid {
				return p.identity, walkPane
			}
		}
		if depth > 0 {
			is, err := isInitech(pid)
			if err != nil {
				return connIdentity{}, walkLost
			}
			if is {
				return connIdentity{}, walkOtherInitech
			}
		}
		var err error
		pid, err = parent(pid)
		if err != nil {
			return connIdentity{}, walkLost
		}
	}
	return connIdentity{}, walkLost
}

// identifyAncestor is the walk alone: the pane pid's tree reaches, or a
// refusal. The serve daemon's callers and the tests use it directly.
func identifyAncestor(pid int, panes []connPaneProcess, parent func(int) (int, error)) (connIdentity, error) {
	id, end := walkAncestry(pid, panes, parent, func(int) (bool, error) { return false, nil })
	if end == walkPane {
		return id, nil
	}
	return connIdentity{}, fmt.Errorf("%s; could not identify your pane", connIdentityRule)
}

// initechNames are the process names an initech process runs under: the
// released binary's and this binary's own (a dev build), cut to the 15
// characters the process table keeps.
var initechNames = func() map[string]bool {
	names := map[string]bool{"initech": true}
	if exe, err := os.Executable(); err == nil {
		names[commName(filepath.Base(exe))] = true
	}
	return names
}()

// commName is name as the process table keeps it (15 characters).
func commName(name string) string {
	if len(name) > 15 {
		return name[:15]
	}
	return name
}

// procIsInitech reports whether pid runs an initech binary.
func procIsInitech(pid int) (bool, error) {
	name, err := connProcessName(pid)
	if err != nil {
		return false, err
	}
	return initechNames[commName(name)], nil
}
