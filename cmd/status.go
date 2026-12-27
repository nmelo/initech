package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/agylog"
	"github.com/nmelo/initech/internal/codexlog"
	"github.com/nmelo/initech/internal/color"
	"github.com/nmelo/initech/internal/config"
	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/groklog"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show agent status, bead assignments, and memory usage",
	Long: `Shows agent status, bead assignments, and memory usage.

With resource.idle_suspend in initech.yaml, an agent put to sleep by it reads
"suspended, asleep by idleness since 14:02", and an idle one past its time that
was left awake reads "idle [stays awake: <reason>]".`,
	RunE: runStatus,
}

// statusJSON is --json: one JSON object per agent instead of the table.
var statusJSON bool

func init() {
	statusCmd.Flags().BoolVar(&statusJSON, "json", false, "print one JSON object per agent (state, beads, context, background work, dialog, account, draft); a value not read is null")
	rootCmd.AddCommand(statusCmd)
}

// beadInfo holds bead data matched to an agent from bd list --json.
type beadInfo struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Assignee string `json:"assignee"`
}

// paneInfo matches the JSON returned by the IPC "list" action.
type paneInfo struct {
	Name     string `json:"name"`
	Host     string `json:"host,omitempty"`
	Activity string `json:"activity"`
	Alive    bool   `json:"alive"`
	Visible  bool   `json:"visible"`
	// AgentType is the pane's agent type; "" from a TUI too old to send it
	// (ini-sf5.1).
	AgentType string `json:"agent_type,omitempty"`
	// Engine is the engine the seat runs, "" when the TUI did not say.
	Engine string `json:"engine,omitempty"`

	ModalLatched bool `json:"modal_latched,omitempty"`
	ModalAgeSec  int  `json:"modal_age_sec,omitempty"`
	QueuedCount  int  `json:"queued_count,omitempty"`

	// Do-not-disturb (ini-x432): nil when the TUI did not say (an older
	// one, or a pane it does not run); the age only while on.
	DND       *bool `json:"dnd"`
	DNDAgeSec *int  `json:"dnd_age_sec"`
	// DNDUntil is how the hold ends, from the list reply (ini-pt3j): "off",
	// an RFC3339 time, or "" (turn end, or a TUI too old to say). Never
	// copied into status --json.
	DNDUntil string `json:"dnd_until"`
	// Ceiling is the machine ceiling's refusal for an agent it left
	// unstarted (ini-49q), or "".
	Ceiling string `json:"ceiling,omitempty"`

	// IdleSec is how long the pane has been idle (ini-9dv); nil when the TUI
	// did not say (busy, another machine, or an older TUI), never zero.
	IdleSec *int `json:"idle_sec,omitempty"`
	// Sleep by idleness: since when it sleeps so, or why it stays awake.
	AsleepByIdlenessSince string `json:"asleep_by_idleness_since,omitempty"`
	StaysAwake            string `json:"stays_awake,omitempty"`

	// Beads is the pane's ribbon; nil when the TUI sent no beads field (an
	// older TUI), which turns the ribbon-versus-bd check off for the pane.
	Beads *[]string `json:"beads"`

	// Strip is the agent's list strip as the window holds it, [] for none;
	// nil when the reply has no strip key (an older window, or an agent no
	// window answered for).
	Strip *[]string `json:"strip"`

	// NoBead is the no-bead marker's words for an agent dispatched work with
	// no bead (initech assign -m with no bead id); empty otherwise.
	NoBead string `json:"no_bead,omitempty"`

	// BeadStale: the pane's bead is the last one bd gave the TUI, which bd
	// has not confirmed since (ini-wra.1).
	BeadStale bool `json:"bead_stale,omitempty"`

	// Unattributed: the pane has worked fifteen minutes with no bead
	// (ini-wra.3).
	Unattributed bool `json:"unattributed,omitempty"`

	// Read from the screen for --json only; nil or empty when not read
	// (ini-l6om).
	ContextPercent *int                `json:"context_percent"`
	Background     *tui.PaneBackground `json:"background"`
	Banner         string              `json:"banner"`
	Account        *tui.PaneAccount    `json:"account"`
	Draft          *string             `json:"draft"`

	// Busy is the background work the TUI's tick last saw (ini-b4l0).
	Busy *tui.PaneBusy `json:"busy"`

	// ContextSoon is the context figure while the pane is at or above
	// tui.ContextFlagAt (ini-sf5.2); nil otherwise or from an older TUI.
	ContextSoon *int `json:"context_soon"`

	// SessionFile is the pane's newest transcript (detail only), which
	// initech app-serve reads; status does not print it.
	SessionFile string `json:"session_file"`
	// SessionNone is a Codex, Grok or agy seat known to have said nothing yet.
	SessionNone bool `json:"session_none"`

	ActivityWarning string `json:"activity_warning,omitempty"`

	// ModelCheck is the seat's model and effort beside what initech.yaml
	// gave it; nil from an older initech or for another process's pane.
	ModelCheck *tui.ModelCheck `json:"model_check"`
}

// modelCheckOf is pi's check, not known when none was sent.
func modelCheckOf(pi paneInfo) tui.ModelCheck {
	if pi.ModelCheck == nil {
		return tui.ModelCheckUnknown("")
	}
	return *pi.ModelCheck
}

// busyText is background work as status and patrol print it after the state
// word: "background, 1 shell 4m", "running, 2 shells, 1 monitor 30s"
// (ini-pi8p). Empty for none.
func busyText(b *tui.PaneBusy) string {
	if b == nil {
		return ""
	}
	var kinds []string
	for _, k := range []struct {
		n          int
		one, other string
	}{
		{b.Shells, "shell", "shells"},
		{b.Monitors, "monitor", "monitors"},
		{b.Tasks, "background agent", "background agents"},
	} {
		switch {
		case k.n == 1:
			kinds = append(kinds, "1 "+k.one)
		case k.n > 1:
			kinds = append(kinds, fmt.Sprintf("%d %s", k.n, k.other))
		}
	}
	if len(kinds) == 0 {
		return ""
	}
	// An age the process tree did not give is how long the footer has shown
	// the work (ini-d2sx), and says so.
	if b.SeenFor {
		return strings.Join(kinds, ", ") + ", seen for " + shortDur(b.SinceSec)
	}
	return strings.Join(kinds, ", ") + " " + shortDur(b.SinceSec)
}

// agentJSON is one agent in initech status --json. Its field names are a
// public contract: the standard keys are always printed. A value initech did not
// read is null. The optional activity warning is absent when clear.
type agentJSON struct {
	Role           string         `json:"role"`
	Host           string         `json:"host"`
	Engine         *string        `json:"engine"`
	State          *string        `json:"state"`
	Alive          bool           `json:"alive"`
	Visible        bool           `json:"visible"`
	Beads          *[]string      `json:"beads"`
	BeadNote       string         `json:"bead_note"`
	ContextPercent *int           `json:"context_percent"`
	Background     backgroundJSON `json:"background"`
	Banner         *string        `json:"banner"`
	BannerAgeSec   *int           `json:"banner_age_sec"`
	// BackgroundAgeSec is how long the background work has been seen, when
	// the state is background; null otherwise (ini-pi8p).
	BackgroundAgeSec *int        `json:"background_age_sec"`
	QueuedCount      int         `json:"queued_count"`
	Account          accountJSON `json:"account"`
	// DND is whether the agent is in do-not-disturb, null when the TUI did
	// not say; DNDAgeSec how long, null unless on (ini-x432).
	DND       *bool `json:"dnd"`
	DNDAgeSec *int  `json:"dnd_age_sec"`
	// Strip is the agent's list strip, its items exactly as the agent set
	// them and in its order: [] when it has none, null when initech did not
	// read it (an older window, or an agent no window answered for). Drawing
	// it (marks, wrapping, "+N more") is the reader's.
	Strip *[]string `json:"strip"`
	// Draft is the displayed input, "" for an empty box, nil if unread.
	Draft *string `json:"draft"`

	// AsleepByIdlenessSince is when idleness put the agent to sleep (RFC
	// 3339), StaysAwake why an idle one was left awake past its time; null
	// when they do not apply.
	AsleepByIdlenessSince *string `json:"asleep_by_idleness_since"`
	StaysAwake            *string `json:"stays_awake"`

	ActivityWarning string `json:"activity_warning,omitempty"`

	// ModelCheck is what the seat runs beside what initech.yaml gave it.
	ModelCheck tui.ModelCheck `json:"model_check"`
}

type backgroundJSON struct {
	Shells   *int `json:"shells"`
	Monitors *int `json:"monitors"`
	Tasks    *int `json:"tasks"`
}

type accountJSON struct {
	User  *string `json:"user"`
	Model *string `json:"model"`
}

// tuiReadsNoScreens reports a TUI too old to read its panes' screens: it
// listed at least one live pane and none carries banner. Since v2.35.0 a TUI
// asked for detail sets banner on every live pane it reads, a generic agent
// included ("none"); an older one never sends it. The project block is no
// signal: it has been sent since v2.31.3. No live pane, nothing to judge.
func tuiReadsNoScreens(panes []paneInfo) bool {
	live := false
	for _, pi := range panes {
		if !pi.Alive {
			continue
		}
		if pi.Banner != "" {
			return false
		}
		live = true
	}
	return live
}

// agentState is the activity label as status --json reports it: an agent
// whose process has exited is stopped, a suspended one suspended, and a label
// outside running, idle and waiting is null.
func agentState(pi paneInfo) *string {
	s := pi.Activity
	switch {
	case !pi.Alive && s == "suspended":
	case !pi.Alive:
		s = "stopped"
	case s == "running" || s == "idle" || s == "waiting" || s == "background" || s == "pending":
	default:
		return nil
	}
	return &s
}

// notEmpty is s for a field that is null when it does not apply.
func notEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// idlenessWords follows the state word: since when an agent sleeps by
// idleness, or why an idle one past its time stays awake.
func idlenessWords(pi paneInfo) string {
	if at, err := time.Parse(time.RFC3339, pi.AsleepByIdlenessSince); err == nil && !pi.Alive && pi.Activity == "suspended" {
		return ", asleep by idleness since " + at.Local().Format("15:04")
	}
	if pi.StaysAwake != "" && pi.Alive {
		return " " + color.Dim("[stays awake: "+pi.StaysAwake+"]")
	}
	return ""
}

// engineOf is the engine pi's seat runs, "" when not known. A TUI too old to
// name it says the agent type, which is enough for all but the generic ones.
func engineOf(pi paneInfo) string {
	if pi.Engine != "" {
		return pi.Engine
	}
	switch pi.AgentType {
	case config.AgentTypeClaudeCode:
		return tui.EngineClaude
	case config.AgentTypeCodex:
		return tui.EngineCodex
	case config.AgentTypeOpenCode:
		return tui.EngineOpenCode
	}
	return ""
}

// transcriptOf is the conversation file of pi, a pane of the rig at root on
// this machine, "" for none. A TUI too old to name one gets the newest Claude
// Code transcript of the agent's folder. A Codex, Grok or agy seat has the
// conversation the TUI names, when it is one of its engine's. A seat known to
// run another engine has no Claude transcript, whatever its folder holds or an
// older TUI names.
func transcriptOf(pi paneInfo, root string) string {
	switch {
	case engineOf(pi) == tui.EngineCodex && codexlog.ID(pi.SessionFile) != "",
		engineOf(pi) == tui.EngineGrok && groklog.ID(pi.SessionFile) != "",
		engineOf(pi) == tui.EngineAgy && agylog.ID(pi.SessionFile) != "":
		return pi.SessionFile
	case !tui.KeepsClaudeTranscript(engineOf(pi)):
		return ""
	case pi.SessionFile == "" && pi.Host == "" && root != "":
		return tui.NewestTranscript(filepath.Join(root, pi.Name))
	}
	return pi.SessionFile
}

// beadNoteOf is status --json's bead_note for pi: the no-bead marker's words,
// else the stale-bead note while the TUI's bd poll is failing, else "".
func beadNoteOf(pi paneInfo) string {
	if pi.NoBead != "" {
		return pi.NoBead
	}
	if pi.BeadStale {
		return tui.BeadStaleNote
	}
	return ""
}

// toAgentJSON is pi as status --json prints it. fromBD is bd's answer for
// every agent, or nil when there is none and the ribbon stands in.
func toAgentJSON(pi paneInfo, fromBD map[string][]beadInfo) agentJSON {
	a := agentJSON{
		Role:           pi.Name,
		Host:           pi.Host,
		State:          agentState(pi),
		Alive:          pi.Alive,
		Visible:        pi.Visible,
		Beads:          pi.Beads,
		BeadNote:       beadNoteOf(pi),
		ContextPercent: pi.ContextPercent,
		QueuedCount:    pi.QueuedCount,
		DND:            pi.DND,
		DNDAgeSec:      pi.DNDAgeSec, // the TUI sends it only while on
		Strip:          pi.Strip,
		Draft:          pi.Draft,

		AsleepByIdlenessSince: notEmpty(pi.AsleepByIdlenessSince),
		StaysAwake:            notEmpty(pi.StaysAwake),

		ActivityWarning: pi.ActivityWarning,
		ModelCheck:      modelCheckOf(pi),
	}
	if fromBD != nil {
		ids := []string{}
		for _, b := range heldInRibbonOrder(pi, fromBD[pi.Name]) {
			ids = append(ids, b.ID)
		}
		a.Beads = &ids
	}
	if e := engineOf(pi); e != "" {
		a.Engine = &e
	}
	if b := pi.Background; b != nil {
		a.Background = backgroundJSON{Shells: b.Shells, Monitors: b.Monitors, Tasks: b.Tasks}
	}
	if pi.Banner != "" {
		banner := pi.Banner
		a.Banner = &banner
	}
	if a.State != nil && *a.State == "background" && pi.Busy != nil {
		age := pi.Busy.SinceSec
		a.BackgroundAgeSec = &age
	}
	if pi.ModalLatched {
		age := pi.ModalAgeSec
		a.BannerAgeSec = &age
	}
	if acct := pi.Account; acct != nil {
		a.Account = accountJSON{User: acct.User, Model: acct.Model}
	}
	return a
}

// statusRead is everything one initech status reads before it prints: the
// TUI's reply, the panes with remote peers merged in, and bd's bead answer.
type statusRead struct {
	resp       *tui.IPCResponse
	projName   string
	panes      []paneInfo
	tuiTooOld  bool // judged on the TUI's own panes, before peers merge
	beadMap    map[string][]beadInfo
	bdAnswered bool
	beadNote   string // why bd was not read for another project's socket
}

// collectStatus asks the TUI at sockPath for its panes (with screen detail
// when detail is set) and bd for the beads. p is the project found from cwd
// (nil when none); bd runs in beadDir, "" meaning cwd, unless the socket is
// another project's, whose own root is read then. initech app-serve calls it
// with each rig's root, so its status is initech status --json's.
func collectStatus(runner iexec.Runner, sockPath string, p *config.Project, beadDir string, detail bool) (*statusRead, error) {
	// p is nil when INITECH_SOCKET is set but no initech.yaml is
	// discoverable from cwd (e.g. an isolated test fixture) — resolveSocket
	// deliberately decouples socket resolution from project metadata
	// (ini-raup), so display and bead-lookup gracefully degrade instead of
	// requiring a project.
	st := &statusRead{projName: "(unknown project)"}
	beadsEnabled := false
	if p != nil {
		st.projName = p.Name
		beadsEnabled = p.Beads.IsEnabled()
	}

	// Query pane list from TUI.
	resp, err := ipcCallSocket(sockPath, tui.IPCRequest{Action: "list", Detail: detail})
	if err != nil {
		return nil, fmt.Errorf("query TUI: %w", err)
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	st.resp = resp
	// A socket named by INITECH_SOCKET may be another project's: label the
	// roster with the project behind it, which the reply names (ini-l8s5),
	// and read the Bead column from that project's bd, in the root the reply
	// names (ini-lg62). An older TUI names none: the folder's name stands,
	// and the column says it cannot tell rather than show this folder's beads.
	if socketIsAnotherProject(sockPath, p) {
		if resp.Project != nil && resp.Project.Name != "" {
			st.projName = resp.Project.Name
			beadsEnabled = resp.Project.BeadsEnabled
		}
		if resp.Project == nil || beadsEnabled {
			beadDir, st.beadNote = socketBeadRoot(resp.Project)
		}
	}

	if err := json.Unmarshal([]byte(resp.Data), &st.panes); err != nil {
		return nil, fmt.Errorf("parse pane list: %w", err)
	}

	st.tuiTooOld = detail && tuiReadsNoScreens(st.panes)

	// Merge remote peer agents not already in the pane list.
	st.panes = mergeRemotePeers(sockPath, st.panes)

	// Try to get bead assignments (skip when disabled).
	if beadsEnabled && st.beadNote == "" {
		st.beadMap, st.bdAnswered = beadAssignments(runner, beadDir)
	} else {
		st.beadMap = make(map[string][]beadInfo)
	}
	return st, nil
}

// statusAgents is the agents as initech status --json prints them: beads
// from bd's answer, the ribbon only when bd is off or gave no answer
// (ini-67k7), so the JSON and the table never differ.
func statusAgents(st *statusRead) []agentJSON {
	var fromBD map[string][]beadInfo
	if st.bdAnswered {
		fromBD = st.beadMap
	}
	agents := make([]agentJSON, 0, len(st.panes))
	for _, pi := range st.panes {
		agents = append(agents, toAgentJSON(pi, fromBD))
	}
	return agents
}

func runStatus(cmd *cobra.Command, args []string) error {
	out := cmd.OutOrStdout()

	sockPath, p, err := resolveSocket()
	if err != nil {
		return err
	}
	st, err := collectStatus(&iexec.DefaultRunner{}, sockPath, p, "", statusJSON)
	if err != nil {
		return err
	}
	resp, projName, panes, beadMap, beadNote := st.resp, st.projName, st.panes, st.beadMap, st.beadNote

	// --numbers: the rig's numbers alone, as one object with --json. The
	// agent array --json prints is never reshaped (ini-3sl).
	if statusNumbers {
		rig := statusRigNumbers(st, p, time.Now())
		if statusJSON {
			return printRigJSON(out, rig)
		}
		printRigLine(out, rig)
		return nil
	}

	if statusJSON {
		// A page of nulls must not pass for agents with nothing to say
		// (ini-r1u2): stderr only, so the JSON and the exit code stand.
		if st.tuiTooOld {
			fmt.Fprintln(cmd.ErrOrStderr(), "older initech running; restart it for status detail")
		}
		data, err := json.MarshalIndent(statusAgents(st), "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(data))
		return err
	}

	// Build table. The header counts the rows, and names the agents that are
	// not alive the way their rows do (ini-e6al): a suspended agent is
	// parked, not stopped, and calling it stopped invites a restart.
	suspended, stopped := 0, 0
	for _, pi := range panes {
		switch {
		case pi.Alive:
		case pi.Activity == "suspended":
			suspended++
		default:
			stopped++
		}
	}

	// Check if any pane is remote (has a non-empty host).
	hasRemotes := false
	for _, pi := range panes {
		if pi.Host != "" {
			hasRemotes = true
			break
		}
	}

	header := fmt.Sprintf("Session: %s (%d agents", projName, len(panes))
	if suspended > 0 {
		header += fmt.Sprintf(", %d suspended", suspended)
	}
	if stopped > 0 {
		header += fmt.Sprintf(", %d stopped", stopped)
	}
	header += ")"
	fmt.Fprintf(out, "\n%s\n\n", color.Bold(header))

	if resp.WindowPort != nil {
		fmt.Fprintln(out, resp.WindowPort.Summary(time.Now()))
		fmt.Fprintln(out)
	} else if p != nil && p.WindowListen != "" {
		fmt.Fprintln(out, "Window port: state unavailable (server does not report it)")
		fmt.Fprintln(out)
	}

	// Header row: cyan, padded before coloring so alignment holds.
	// Include HOST column only when remotes are present.
	if hasRemotes {
		fmt.Fprintf(out, "  %s %s %s %s %s\n",
			color.Pad(color.Cyan("Role"), 18),
			color.Pad(color.Cyan("Host"), 12),
			color.Pad(color.Cyan("Alive"), 8),
			color.Pad(color.Cyan("Bead"), 38),
			color.Cyan("Status"),
		)
	} else {
		fmt.Fprintf(out, "  %s %s %s %s\n",
			color.Pad(color.Cyan("Role"), 10),
			color.Pad(color.Cyan("Alive"), 8),
			color.Pad(color.Cyan("Bead"), 38),
			color.Cyan("Status"),
		)
	}

	for _, pi := range panes {
		alive := color.Green("yes")
		if !pi.Alive {
			alive = color.Red("no")
		}
		bead := "-"
		// Background work follows the state word, which it does not change
		// (ini-b4l0): an idle agent landing a commit in a background shell
		// is idle, and busy.
		work := ""
		if t := busyText(pi.Busy); t != "" && pi.Alive {
			work = ", " + color.Yellow(t)
		}
		status := statusColor(stateWord(pi.Activity)) + work
		status += idlenessWords(pi)
		if pi.ActivityWarning != "" {
			status += " " + color.Yellow("["+pi.ActivityWarning+"]")
		}
		// A suspended agent is not alive either, but it is parked, not
		// stopped: calling it stopped invites a second suspend or a restart.
		if !pi.Alive && pi.Activity != "suspended" {
			status = statusColor("stopped")
		}
		model := ""
		if check := modelCheckOf(pi); pi.Alive && pi.ModelCheck != nil && pi.AgentType == config.AgentTypeClaudeCode {
			model = " " + color.Dim(check.Text())
			if check.Differs() {
				model = " " + color.Yellow("["+check.Text()+"]")
			}
		}
		// Do-not-disturb sits beside the state word, which it does not
		// change (ini-x432).
		if pi.DNDAgeSec != nil { // sent only while on
			status += " " + color.Yellow(dndText(*pi.DNDAgeSec, pi.DNDUntil))
		}
		// Compact soon (ini-sf5.2): the context figure at or above the
		// threshold, as the tick read it.
		if flag := tui.ContextFlagText(pi.ContextSoon); flag != "" && pi.Alive {
			status += " " + color.Yellow(flag)
		}
		if !pi.Visible {
			status += " " + color.Dim("[hidden]")
		}
		// The latch is why mail stops moving, so it shows up where someone
		// looks when mail stops moving (ini-gbqc). Age and depth, because
		// "modal" alone cannot separate a dialog opened a second ago from one
		// that has held four messages for hours -- which is the case the live
		// report was, and it took a human peeking at the pane to see it.
		// The machine ceiling left this agent unstarted (ini-49q): the
		// words the pane shows.
		if pi.Ceiling != "" {
			status += " " + color.Red("["+pi.Ceiling+"]")
		}
		if pi.ModalLatched {
			status += " " + color.Yellow(fmt.Sprintf("[modal %s, %d queued]",
				shortDur(pi.ModalAgeSec), pi.QueuedCount))
		}

		// For remote panes, use host:name as display name.
		displayName := pi.Name
		if pi.Host != "" {
			displayName = pi.Host + ":" + pi.Name
		}

		// The bead the ribbon shows leads (the pane's derived bead, or the
		// override), so status and the ribbon name the same one first.
		held := heldInRibbonOrder(pi, beadMap[pi.Name])
		if len(held) > 0 && pi.NoBead == "" {
			b := held[0]
			title := b.Title
			if len(title) > 30 {
				title = title[:27] + "..."
			}
			bead = fmt.Sprintf("%s %s", color.Blue(b.ID), color.Dim("("+title+")"))
			if pi.Alive {
				status = statusColor(b.Status) + work + idlenessWords(pi)
			}
		}
		// Work with no bead shows in the bead's place. It wins over a bd
		// assignment (that bead's id and status are not shown): it is the
		// newer dispatch, and it is what the ribbon shows.
		if pi.NoBead != "" {
			words := pi.NoBead
			if r := []rune(words); len(r) > 30 {
				words = string(r[:27]) + "..."
			}
			bead = fmt.Sprintf("%s %s", color.Yellow("no bead"), color.Dim("("+words+")"))
		}
		// bd is the truth for who holds a bead and the ribbon is a display
		// of it: a ribbon that says something else is named next to bd's
		// answer, so the stale pointer is visible instead of silently
		// different (ini-jvrs).
		if beadNote != "" && pi.NoBead == "" {
			bead = color.Dim(beadNote)
		}
		// Fifteen minutes of work with no bead anywhere (ini-wra.3): bd holds
		// none for the role and the pane shows none.
		if pi.Unattributed && len(held) == 0 && pi.NoBead == "" {
			bead = color.Yellow("no bead")
		}
		if pi.BeadStale && pi.NoBead == "" {
			bead += " " + color.Yellow(tui.BeadStaleNote)
		}
		// Only bd's own answer can disagree with the ribbon: with no answer, or
		// a stale poll, the stale mark says so and held is not a judgement.
		if pi.Beads != nil && pi.NoBead == "" && beadNote == "" && st.bdAnswered && !pi.BeadStale &&
			ribbonDisagrees(*pi.Beads, held) {
			shown := "-"
			if len(*pi.Beads) > 0 {
				shown = strings.Join(*pi.Beads, ",")
			}
			bead += " " + color.Yellow("ribbon: "+shown)
		}

		status += model

		if hasRemotes {
			host := color.Dim("local")
			if pi.Host != "" {
				host = color.Cyan(pi.Host)
			}
			fmt.Fprintf(out, "  %s %s %s %s %s\n",
				color.Pad(color.Blue(displayName), 18),
				color.Pad(host, 12),
				color.Pad(alive, 8),
				color.Pad(bead, 38),
				status,
			)
		} else {
			fmt.Fprintf(out, "  %s %s %s %s\n",
				color.Pad(color.Blue(displayName), 10),
				color.Pad(alive, 8),
				color.Pad(bead, 38),
				status,
			)
		}
	}
	fmt.Fprintln(out)
	rig := statusRigNumbers(st, p, time.Now())
	printFleetLine(out, rig.Numbers.Fleet)
	printRigLine(out, rig)

	return nil
}

// stateWord is an agent state as status and patrol print it: the TUI's
// "pending" (text left unsent in the input box, ini-b5w) reads "pending
// input"; every other state reads as sent. status --json keeps "pending".
func stateWord(s string) string {
	if s == "pending" {
		return "pending input"
	}
	return s
}

// statusColor applies a color to a bead/agent status string based on its value.
func statusColor(s string) string {
	switch {
	case s == "pending input":
		return color.Yellow(s)
	case s == "running" || s == "in_progress" || s == "qa_passed":
		return color.Green(s)
	case s == "idle" || s == "stopped" || s == "suspended" || s == "background":
		return color.Dim(s)
	case strings.HasPrefix(s, "stalled"):
		return color.Yellow(s)
	case s == "dead":
		return color.Red(s)
	case s == "stuck":
		return color.RedBold(s)
	default:
		return s
	}
}

// mergeRemotePeers queries peers_query and appends any remote agents not
// already present in the pane list. Best-effort: errors are silently ignored.
func mergeRemotePeers(sockPath string, panes []paneInfo) []paneInfo {
	resp, err := ipcCallSocket(sockPath, tui.IPCRequest{Action: "peers_query"})
	if err != nil || !resp.OK {
		return panes
	}

	var peers []tui.PeerInfo
	if err := json.Unmarshal([]byte(resp.Data), &peers); err != nil {
		return panes
	}

	// Build set of existing pane names (host:name for remote, name for local).
	existing := make(map[string]bool, len(panes))
	for _, pi := range panes {
		existing[pi.Name] = true
	}

	// Skip the first peer (local). Merge agents from remote peers.
	for i, peer := range peers {
		if i == 0 {
			continue
		}
		for _, agent := range peer.Agents {
			if existing[agent] {
				continue
			}
			panes = append(panes, paneInfo{
				Name:     agent,
				Host:     peer.Name,
				Activity: "connected",
				Alive:    true,
				Visible:  true,
			})
			existing[agent] = true
		}
	}
	return panes
}

// ribbonDisagrees reports whether a ribbon really differs from bd: it shows a
// bead bd does not give the agent, or nothing while bd gives it one. The ribbon
// shows one bead, so one of several held beads is agreement, not a mismatch.
func ribbonDisagrees(ribbon []string, held []beadInfo) bool {
	if len(ribbon) == 0 {
		return len(held) > 0
	}
	for _, id := range ribbon {
		found := false
		for _, b := range held {
			if b.ID == id {
				found = true
				break
			}
		}
		if !found {
			return true
		}
	}
	return false
}

// getBeadAssignments maps each agent to the beads bd says it holds: an
// assignee set and a shown status (in_progress, ready_for_qa, in_qa), in bd's
// order. qa_passed is left out: nobody is working the bead.
func getBeadAssignments(runner iexec.Runner, dir string) map[string][]beadInfo {
	result, _ := beadAssignments(runner, dir)
	return result
}

// beadAssignments is getBeadAssignments that also reports whether bd
// answered: false when bd is missing, fails, or prints nothing it can read.
func beadAssignments(runner iexec.Runner, dir string) (map[string][]beadInfo, bool) {
	result := make(map[string][]beadInfo)

	if _, err := runner.Run("which", "bd"); err != nil {
		return result, false
	}

	// Read-only: bd list, in dir when given (another project's root), else
	// in the folder status runs in.
	list := func(args ...string) (string, error) {
		if dir != "" {
			return runner.RunInDir(dir, "bd", args...)
		}
		return runner.Run("bd", args...)
	}
	out, err := list("list", "--status", strings.Join(shownStatuses, ","), "--json")
	if err != nil {
		out, err = list("list", "--json")
		if err != nil {
			return result, false
		}
	}

	var beads []beadInfo
	answered := true
	if err := json.Unmarshal([]byte(out), &beads); err != nil {
		answered = false
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var b beadInfo
			if err := json.Unmarshal([]byte(line), &b); err == nil {
				beads = append(beads, b)
				answered = true
			}
		}
	}

	for _, b := range beads {
		if b.Assignee != "" && isShownStatus(b.Status) {
			result[b.Assignee] = append(result[b.Assignee], b)
		}
	}

	return result, answered
}

// shortDur renders a latch age compactly: 47m, 2h, 8s.
// beadNoteUnknown fills the Bead column when the socket's project cannot be
// read: its initech did not say where it lives, or that folder is not here.
const beadNoteUnknown = "(bd: unknown project)"

// socketIsAnotherProject reports whether INITECH_SOCKET points away from the
// project of the folder status runs in. Every agent's own INITECH_SOCKET
// names its own fleet's socket, and that is no override.
func socketIsAnotherProject(sockPath string, p *config.Project) bool {
	if os.Getenv("INITECH_SOCKET") == "" {
		return false
	}
	if p != nil && filepath.Clean(tui.SocketPath(p.Root, p.Name)) == filepath.Clean(sockPath) {
		return false
	}
	return true
}

// socketBeadRoot is where to read the socket project's bd, or the note when
// that is unknown: no project in the reply, no root, or a root not on this
// machine.
func socketBeadRoot(proj *tui.IPCProject) (dir, note string) {
	if proj == nil || proj.Root == "" {
		return "", beadNoteUnknown
	}
	if st, err := os.Stat(proj.Root); err != nil || !st.IsDir() {
		return "", beadNoteUnknown
	}
	return proj.Root, ""
}

// dndText is do-not-disturb as status and patrol print it: "dnd 12m", with
// how it ends when the TUI says (ini-pt3j): "dnd 12m until off" or
// "dnd 12m until 15:30". A value it cannot read prints today's line.
func dndText(ageSec int, until string) string {
	s := "dnd " + shortDur(ageSec)
	if until == "off" {
		return s + " until off"
	}
	if t, err := time.Parse(time.RFC3339, until); err == nil {
		return s + " until " + t.Local().Format("15:04")
	}
	return s
}

func shortDur(sec int) string {
	switch {
	case sec >= 3600:
		return fmt.Sprintf("%dh", sec/3600)
	case sec >= 60:
		return fmt.Sprintf("%dm", sec/60)
	default:
		return fmt.Sprintf("%ds", sec)
	}
}

// heldInRibbonOrder is held, bd's beads for pi's agent, with the bead pi's
// ribbon shows first: the same set, otherwise in bd's order. held is not
// changed.
func heldInRibbonOrder(pi paneInfo, held []beadInfo) []beadInfo {
	if pi.Beads == nil || len(*pi.Beads) == 0 {
		return held
	}
	lead := (*pi.Beads)[0]
	for i, b := range held {
		if b.ID != lead {
			continue
		}
		out := make([]beadInfo, 0, len(held))
		out = append(out, b)
		out = append(out, held[:i]...)
		return append(out, held[i+1:]...)
	}
	return held
}
