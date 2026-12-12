package tui

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/schedule"
)

// CronAddRequest is the job initech cron add asks window 1 to keep (ini-6ib).
// It travels as JSON in the request's text; the owner is the request's From.
type CronAddRequest struct {
	To      string `json:"to"`
	At      string `json:"at,omitempty"`
	Every   string `json:"every,omitempty"`
	Message string `json:"message,omitempty"`
	Command string `json:"command,omitempty"`
	Quiet   bool   `json:"quiet,omitempty"` // A quiet command job (ini-7k3n).
	// RunLate is a job that still runs once when late past the bound (ini-fzz5).
	RunLate bool `json:"run_late,omitempty"`
}

// CronListing is one row of initech cron list: the job and its next run.
type CronListing struct {
	schedule.Job
	Next time.Time `json:"next"`
}

// cronCaller is the agent behind conn: worked out from the connection, the way
// initech watch and strip are, never from what the request says about itself.
func (t *TUI) cronCaller(conn net.Conn, key string) (string, error) {
	if t.sched.identify != nil {
		return t.sched.identify(conn)
	}
	id, err := t.identifyConnection(conn, key)
	if err != nil {
		return "", err
	}
	return id.agent, nil
}

// handleIPCCron answers cron_list, cron_add and cron_remove. The schedule lives
// in window 1, so any other host answers that it keeps none. A job's owner, and
// who may remove it, is the agent whose pane made the request.
func (t *TUI) handleIPCCron(conn net.Conn, req IPCRequest) {
	if t.sched == nil {
		writeIPCResponse(conn, IPCResponse{Error: "this window keeps no schedule: window 1 of a rig does"})
		return
	}
	switch req.Action {
	case "cron_list":
		data, _ := json.Marshal(t.sched.snapshot())
		writeIPCResponse(conn, IPCResponse{OK: true, Data: string(data)})
	case "cron_add":
		var add CronAddRequest
		if err := json.Unmarshal([]byte(req.Text), &add); err != nil {
			writeIPCResponse(conn, IPCResponse{Error: "unreadable job: " + err.Error()})
			return
		}
		owner, err := t.cronCaller(conn, req.PaneKey)
		if err != nil {
			writeIPCResponse(conn, IPCResponse{Error: "a job is owned by the agent that adds it: " + err.Error()})
			return
		}
		if t.sched.isAgent != nil && !t.sched.isAgent(owner) {
			writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("%q is not an agent of this rig, so it cannot own a job", owner)})
			return
		}
		job := schedule.Job{Owner: owner, To: add.To, At: add.At, Every: add.Every,
			Message: add.Message, Command: add.Command, Quiet: add.Quiet, RunLate: add.RunLate, Created: t.sched.now()}
		var id string
		err = t.sched.change(job.OneShot(), func(f *schedule.File) error {
			var e error
			id, e = f.Add(job)
			return e
		})
		if err != nil {
			writeIPCResponse(conn, IPCResponse{Error: err.Error()})
			return
		}
		reply := fmt.Sprintf("added %s, owned by %s", id, owner)
		if job.Quiet {
			// Named only when stored quiet: initech cron add reads it to tell
			// an initech that dropped --quiet (ini-7k3n).
			reply += ", quiet"
		}
		if job.RunLate {
			// Named only when stored run-late, for the same check (ini-fzz5).
			reply += ", run late"
		}
		writeIPCResponse(conn, IPCResponse{OK: true, Data: reply})
	case "cron_remove":
		by, err := t.cronCaller(conn, req.PaneKey)
		if err != nil {
			writeIPCResponse(conn, IPCResponse{Error: "removing a job needs to know which agent asks: " + err.Error()})
			return
		}
		var gone schedule.Job
		err = t.sched.change(strings.HasPrefix(req.Target, "o"), func(f *schedule.File) error {
			var e error
			gone, e = f.Remove(req.Target, by)
			return e
		})
		if err != nil {
			writeIPCResponse(conn, IPCResponse{Error: err.Error()})
			return
		}
		writeIPCResponse(conn, IPCResponse{OK: true, Data: fmt.Sprintf("removed %s (owner %s, to %s)", gone.ID, gone.Owner, gone.To)})
	}
}
