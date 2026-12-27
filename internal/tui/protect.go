package tui

import (
	"fmt"
	"net"
	"slices"
	"strings"
)

// The socket actions of initech protect. A name of their own each, so that an
// initech without them answers "unknown action" and changes nothing.
const (
	ActionProtect     = "protect"
	ActionProtectList = "protect_list"
	protectOff        = "off"
)

// handleIPCProtect serves initech protect: the mark P sets in the Agents
// panel, by name and from a script.
func (t *TUI) handleIPCProtect(conn net.Conn, req IPCRequest) {
	resp := IPCResponse{Error: "the window is closing"}
	t.runOnMain(func() {
		data, err := t.protectAnswer(req)
		if err != nil {
			resp = IPCResponse{Error: err.Error()}
			return
		}
		resp = IPCResponse{OK: true, Data: data}
	})
	writeIPCResponse(conn, resp)
}

// protectAnswer changes or lists the marks. Main loop only.
func (t *TUI) protectAnswer(req IPCRequest) (string, error) {
	if req.Action == ActionProtectList {
		var names []string
		for key, on := range t.fleetState().ProtectedMap() {
			if on {
				names = append(names, key)
			}
		}
		if len(names) == 0 {
			return "nobody is protected", nil
		}
		slices.Sort(names)
		return "protected: " + strings.Join(names, ", "), nil
	}
	if req.Host != "" && (t.project == nil || req.Host != t.project.PeerName) {
		return "", fmt.Errorf("%s:%s runs on another machine; protect it there", req.Host, req.Target)
	}
	p, ok := t.findLocalPane(req.Target)
	if !ok {
		return "", fmt.Errorf("no agent named %q in this session", req.Target)
	}
	on := req.Text != protectOff
	key := agentKey(p)
	was := t.fleetState().IsProtected(key)
	if was != on {
		if err := t.setProtected(key, on); err != nil {
			return "", fmt.Errorf("%s not changed: %w", p.name, err)
		}
	}
	p.SetProtected(on) // the pane's copy, which an agent added later lacks
	by := req.From
	if by == "" {
		by = "a terminal"
	}
	if was != on {
		LogInfo("protect", "changed", "agent", p.name, "protected", on, "by", by)
		change := p.name + " protected by " + by
		if !on {
			change = p.name + " no longer protected, by " + by
		}
		t.logEvent(AgentEvent{Type: EventAgentStaysAwake, Pane: p.name, Detail: change, Time: paneClock()})
	}
	switch {
	case on:
		return p.name + " is protected: it never goes to sleep by itself", nil
	case p.name == superPaneName:
		return "super is no longer protected; idleness still never puts it to sleep", nil
	}
	return p.name + " is no longer protected", nil
}
