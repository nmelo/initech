// The process walk identifies a local pane when possible. Commands that
// can name an owner use commandCaller. Keystrokes have their own policy.
package tui

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// These diagnostics belong to the strict process check. Commands with an
// explicit owner resolve the caller without returning them.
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

// NeedAgent is the single missing-owner diagnostic for the CLI and IPC.
const NeedAgent = "say which agent this is for: --for <agent>"

const (
	fromTerminal = "terminal"
	fromOtherRig = "another rig"
)

// commandCaller keeps the local agent separate from a name supplied by an
// outside caller. Only the latter needs to choose an owner.
type commandCaller struct {
	agent   string
	source  string
	stamped bool
}

// commandProbe stands in for reading the caller's process tree in tests.
type commandProbe func(net.Conn) (connIdentity, walkEnd)

func (t *TUI) identifyConnection(conn net.Conn, req IPCRequest) (commandCaller, error) {
	var panes []*Pane
	if !t.runOnMain(func() { panes = localPanes(t.panes) }) {
		return commandCaller{}, fmt.Errorf("initech is shutting down, nothing was changed")
	}
	return identifyCommand(conn, req, panes, t.probeCommand), nil
}

func identifyCommand(conn net.Conn, req IPCRequest, panes []*Pane, probe commandProbe) commandCaller {
	var processes []connPaneProcess
	var names []string
	for _, p := range panes {
		p.mu.Lock()
		names = append(names, p.name)
		if p.alive && !p.suspended && p.pid > 0 {
			processes = append(processes, connPaneProcess{pid: p.pid, identity: connIdentity{agent: p.name}})
		}
		p.mu.Unlock()
	}
	var id connIdentity
	end := walkLost
	if probe != nil {
		id, end = probe(conn)
	} else if pid, err := connPeerPID(conn); err == nil {
		id, end = walkAncestry(pid, processes, connParentPID, procIsInitech)
	}
	switch end {
	case walkPane:
		return commandCaller{agent: id.agent}
	case walkOtherInitech:
		// Even a matching name or a copied key cannot make this a local pane.
		return commandCaller{source: fromOtherRig}
	}
	// A detached child or an unreadable process can still carry a pane
	// key. A foreign pane can have the same name as a local one.
	if req.PaneKey != "" {
		if agent := paneKeyAgent(req.PaneKey, names, currentPaneKey()); agent != "" {
			return commandCaller{agent: agent}
		}
		return commandCaller{source: fromOtherRig}
	}
	if validCommandName(req.From) {
		return commandCaller{agent: req.From, stamped: true}
	}
	return commandCaller{source: fromTerminal}
}

func paneKeyAgent(key string, names []string, rig *rigPaneKey) string {
	if key != "" && rig != nil {
		for _, n := range names {
			if rig.matches(key, n) {
				return n
			}
		}
	}
	return ""
}

func validCommandName(name string) bool {
	return len(name) <= maxAgentNameLen && agentNameRe.MatchString(name)
}

func (c commandCaller) owner(name string) (string, error) {
	if name != "" && !validCommandName(name) {
		return "", fmt.Errorf("--for needs a local agent name")
	}
	if c.agent != "" {
		if name != "" && name != c.agent {
			return "", fmt.Errorf("in %s's pane --for can name only %s", c.agent, c.agent)
		}
		return c.agent, nil
	}
	if name == "" {
		return "", fmt.Errorf("%s", NeedAgent)
	}
	return name, nil
}

// SetFromNote describes the source of a watch or job in a list or log.
func SetFromNote(source string) string {
	switch source {
	case fromTerminal:
		return "set from a terminal"
	case fromOtherRig:
		return "set from another rig"
	}
	return ""
}

func (c commandCaller) logSet(kind, id, owner string) {
	if c.source != "" {
		LogInfo("ipc", kind+" "+SetFromNote(c.source), "id", id, "owner", owner)
	}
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
		if n := paneKeyAgent(key, names, rig); n != "" {
			return connIdentity{agent: n}, nil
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
