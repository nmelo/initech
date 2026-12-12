package cmd

// suspend_resume.go is the command surface for ini-zffi: parking an agent on
// purpose and waking one on purpose, both preserving queued messages.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/progress"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

// exitNoOp is returned when the command was understood and refused because the
// agent was already in the requested state. Distinct from success so a script
// can branch on "nothing to do" without parsing prose, and distinct from a
// hard failure so it does not read as breakage (spec AC 2).
const exitNoOp = 2

// noOpError carries a truthful refusal plus the exit code that marks it a
// no-op rather than a failure.
type noOpError struct{ msg string }

func (e *noOpError) Error() string { return e.msg }
func (e *noOpError) ExitCode() int { return exitNoOp }

var resumeCmd = &cobra.Command{
	Use:   "resume [host:]<agent>",
	Short: "Wake a suspended agent, delivering any queued messages",
	Long: `Wakes an agent that was suspended, either automatically under memory
pressure or by 'initech suspend'.

Any messages that arrived while it was suspended are delivered in order, so
nothing sent to a parked agent is lost. A plain Codex seat resumes its latest
interactive CLI conversation in its folder. If lookup or continuation fails,
the seat starts fresh and resume exits 1 with a re-dispatch notice.
If a live seat has not confirmed its conversation after 30 seconds, resume
leaves it running and exits 2. Check it with initech peek.

Other ways to wake a suspended agent:
  - send it a message ('initech send <agent> "..."') — wakes and delivers
  - press any key in its pane in the TUI — the keystroke wakes it and is not
    passed through to the agent

'initech restart' also resumes a local Codex seat. Stop then start it for a new session.

Requires a running initech TUI (connects via INITECH_SOCKET).`,
	Args: cobra.ExactArgs(1),
	RunE: runResume,
}

var suspendCmd = &cobra.Command{
	Use:   "suspend [host:]<agent>",
	Short: "Park an idle agent, freeing its memory until it is woken",
	Long: `Suspends an idle agent: its process is closed and its memory freed,
while messages sent to it are queued rather than lost.

Before parking, prints the agent's waiting watch count, its in-progress
beads and any beads waiting on it. This does not require confirmation.

This is the same state auto-suspend produces under memory pressure, and it is
woken the same three ways: a message, a keystroke in its pane, or
'initech resume <agent>'.

An agent that is working, or that is waiting on an answer from you, is NOT
suspended — suspending would throw away the work or make the question vanish.
The command refuses and tells you the state it found.

Requires a running initech TUI (connects via INITECH_SOCKET).`,
	Args: cobra.ExactArgs(1),
	RunE: runSuspend,
}

func init() {
	rootCmd.AddCommand(resumeCmd)
	rootCmd.AddCommand(suspendCmd)
}

// splitHostAgent parses the [host:]agent form the other agent-targeted
// commands accept, so these two do not invent a second addressing syntax.
func splitHostAgent(target string) (host, agent string) {
	if idx := strings.Index(target, ":"); idx >= 0 {
		return target[:idx], target[idx+1:]
	}
	return "", target
}

func runResume(cmd *cobra.Command, args []string) error {
	// Execute prints the outcome once, including a degraded Codex wake.
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	host, agent := splitHostAgent(args[0])

	resp, err := ipcCall(tui.IPCRequest{Action: "resume", Target: agent, Host: host})
	if err != nil {
		return err
	}
	if !resp.OK {
		// In both cases the seat is awake and retrying would be wrong.
		if strings.Contains(resp.Error, "is not suspended") || resp.Error == tui.ResumeUnconfirmed(agent) {
			return &noOpError{msg: resp.Error}
		}
		return errors.New(resp.Error)
	}
	fmt.Fprintln(cmd.ErrOrStderr(), resp.Data)
	return nil
}

func runSuspend(cmd *cobra.Command, args []string) error {
	host, agent := splitHostAgent(args[0])

	sock, project, err := resolveSocket()
	if err != nil {
		return err
	}
	if host == "" || project != nil && host == project.PeerName {
		printSuspendWork(cmd.ErrOrStderr(), sock, agent)
	}
	resp, err := ipcCallSocket(sock, tui.IPCRequest{Action: "suspend", Target: agent, Host: host})
	if err != nil {
		return err
	}
	if !resp.OK {
		if strings.Contains(resp.Error, "already suspended") {
			return &noOpError{msg: resp.Error}
		}
		return errors.New(resp.Error)
	}
	fmt.Fprintln(cmd.ErrOrStderr(), resp.Data)
	return nil
}

// Read from the socket's project, which may differ from the caller's.
// The suspend request still decides eligibility and the exit code.
func printSuspendWork(out io.Writer, sock, agent string) {
	list, err := ipcCallSocket(sock, tui.IPCRequest{Action: "list"})
	var panes []paneInfo
	if err != nil || !list.OK || json.Unmarshal([]byte(list.Data), &panes) != nil {
		fmt.Fprintln(out, "before suspend: could not check the agent's work")
		return
	}
	for _, p := range panes {
		if p.Host != "" || p.Name != agent || !p.Alive || p.Activity != "idle" {
			continue
		}
		var work []string
		count, err := ipcCallSocket(sock, tui.IPCRequest{Action: "watch_count", Target: agent})
		n := -1
		if err == nil && count.OK {
			if v, err := strconv.Atoi(strings.TrimSpace(count.Data)); err == nil {
				n = v
			}
		}
		switch {
		case n < 0:
			work = append(work, "watch count unavailable")
		case n == 1:
			work = append(work, "1 watch")
		case n > 1:
			work = append(work, fmt.Sprintf("%d watches", n))
		}
		if list.Project == nil || list.Project.BeadsEnabled {
			work = append(work, suspendBeads(list.Project, agent)...)
		}
		if len(work) > 0 {
			fmt.Fprintf(out, "before suspend: %s — %s\n", agent, strings.Join(work, ", "))
		}
		return
	}
}

// One bound covers the list and all WAIT comments. A missing read must
// not erase known work or hold up the park indefinitely.
func suspendBeads(project *tui.IPCProject, agent string) []string {
	dir, note := socketBeadRoot(project)
	if note != "" {
		return []string{note}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	run := statusRigRun(dir)
	data, err := run(ctx, "bd", "list", "--all", "--limit", "0", "--json")
	var beads []progress.Bead
	if err != nil || json.Unmarshal(data, &beads) != nil {
		return []string{"bd unavailable"}
	}
	var work []string
	incomplete := false
	for i := range beads {
		b := &beads[i]
		if b.Status != "waiting" {
			continue
		}
		if !tui.IsBeadID(b.ID) || ctx.Err() != nil {
			incomplete = true
			continue
		}
		raw, err := run(ctx, "bd", "comments", b.ID, "--json")
		if err != nil || json.Unmarshal(raw, &b.WaitComments) != nil {
			incomplete = true
			b.WaitComments = nil
		}
	}
	for _, b := range progress.JudgeAll(beads, time.Now(), nil) {
		switch {
		case b.Status == "in_progress" && b.Assignee == agent:
			work = append(work, "▶ "+progress.Clean(b.ID))
		case b.Wait.Agent == agent:
			icon := "☾"
			if b.Status == "in_progress" {
				icon = "▶"
			}
			work = append(work, icon+" "+progress.Clean(b.ID)+" waits on "+agent)
		}
	}
	if incomplete {
		work = append(work, "bd could not read all waits")
	}
	return work
}
