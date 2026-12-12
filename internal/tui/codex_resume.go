package tui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nmelo/initech/internal/config"
)

// Only extend a direct interactive invocation. A wrapper, subcommand,
// initial prompt or different working directory has its own launch policy.
func plainCodex(cfg PaneConfig) bool {
	if config.NormalizeAgentType(cfg.AgentType) != config.AgentTypeCodex || len(cfg.Command) == 0 {
		return false
	}
	if exe := filepath.Base(cfg.Command[0]); exe != "codex" && exe != "codex.exe" {
		return false
	}
	for i := 1; i < len(cfg.Command); i++ {
		flag, _, inline := strings.Cut(cfg.Command[i], "=")
		switch flag {
		case "-c", "--config", "-m", "--model", "-p", "--profile", "-s", "--sandbox", "-a", "--ask-for-approval",
			"--enable", "--disable", "--add-dir", "--local-provider", "--permission-profile":
			if !inline {
				i++
				if i == len(cfg.Command) {
					return false
				}
			}
		case "--no-daemon", "--no-alt-screen", "--oss", "--search", "--approve-for-me", "--strict-config",
			"--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust", "--full-auto":
		default:
			return false
		}
	}
	return true
}

type codexLookupFunc func(context.Context, PaneConfig, string) (string, error)

// The lookup runs once per launch under the seat’s resume lock. An empty
// successful list means a normal first conversation. Never surface a server
// response or a process error here: both can contain private text.
func codexWakeThread(cfg PaneConfig, lookup codexLookupFunc) (string, string) {
	if lookup == nil {
		lookup = codexConversation
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dir, err := filepath.Abs(cfg.Dir)
	if err != nil || cfg.Dir == "" {
		return "", "seat folder unavailable"
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", "seat folder unavailable"
	}
	id, err := lookup(ctx, cfg, dir)
	if ctx.Err() != nil {
		return "", "Codex conversation lookup timed out"
	}
	if err != nil {
		return "", "Codex conversation lookup failed"
	}
	return id, ""
}

// Ask this installation over private stdio, with the same identity as the
// seat. EOF permits an orderly shutdown. CommandContext stops only this
// process if the handshake, query or shutdown outlasts the deadline.
func codexConversation(ctx context.Context, cfg PaneConfig, dir string) (string, error) {
	argv, err := codexGuardArgv([]string{cfg.Command[0], "app-server", "--listen", "stdio://"}, cfg.Env)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(agentBaseEnv(), cfg.Env...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	defer out.Close()
	if err := cmd.Start(); err != nil {
		return "", err
	}
	// A descendant holding the pipe open must not extend the deadline.
	stop := context.AfterFunc(ctx, func() { out.Close() })
	defer stop()
	id, err := codexThreadList(in, out, dir)
	in.Close()
	if exit := cmd.Wait(); exit != nil {
		return "", exit
	}
	return id, err
}

var codexThreadID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func codexThreadList(in io.Writer, out io.Reader, dir string) (string, error) {
	// Notifications can arrive before either reply. Only the two numbered
	// responses count. Decode no preview, transcript, sign-in or error text.
	type thread struct{ ID, Cwd, Source string }
	type result struct{ Data []thread }
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 1<<20)
	invalid := errors.New("invalid Codex response")
	reply := func(id int) (*result, error) {
		for lines.Scan() {
			var msg struct {
				ID     int
				Result *result
				Error  json.RawMessage
			}
			if json.Unmarshal(lines.Bytes(), &msg) != nil {
				return nil, invalid
			}
			if msg.ID == 0 {
				continue
			}
			if msg.ID != id || msg.Result == nil || msg.Error != nil {
				return nil, invalid
			}
			return msg.Result, nil
		}
		return nil, invalid
	}
	if _, err := fmt.Fprintln(in, `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"initech","version":"1"}}}`); err != nil {
		return "", err
	}
	if _, err := reply(1); err != nil {
		return "", err
	}
	path, err := json.Marshal(dir)
	if err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(in, `{"method":"initialized","params":{}}
{"id":2,"method":"thread/list","params":{"cwd":%s,"sourceKinds":["cli"],"modelProviders":[],"sortKey":"updated_at","limit":1,"useStateDbOnly":true}}
`, path); err != nil {
		return "", err
	}
	list, err := reply(2)
	if err != nil || list.Data == nil || len(list.Data) > 1 {
		return "", invalid
	}
	if len(list.Data) == 0 {
		return "", nil
	}
	found := list.Data[0]
	if found.Cwd != dir || found.Source != "cli" || !codexThreadID.MatchString(found.ID) {
		return "", invalid
	}
	return found.ID, nil
}

// ResumeUnconfirmed is the wake outcome the CLI distinguishes from a
// hard failure. A live child is never replaced on the strength of a timer.
func ResumeUnconfirmed(agent string) string {
	return fmt.Sprintf("%s is awake, but initech could not confirm its conversation came back; peek %s", agent, agent)
}

// An error printed by a rejected resume is PTY output too. Let the existing
// reader recognize the composer or a dialog, never answering the question.
func (p *Pane) codexResumeReady(quit <-chan struct{}, until time.Time) bool {
	var since time.Time
	var box []string
	tick := time.NewTicker(codexReadyPollInterval)
	defer tick.Stop()
	deadline := time.NewTimer(time.Until(until))
	defer deadline.Stop()
	for {
		select {
		case <-tick.C:
			if !p.IsAlive() {
				return false
			}
			rows, _ := tryMessageRows(p)
			f := p.agentFrameFrom(rows)
			if f.dialog || (!f.box && screenShowsModal(rows)) {
				return true
			}
			// A resumed conversation can paint its box before loading
			// finishes. Keep the mail on the old pane through redraws.
			if state, ok := codexScreenSignature(rows); !ok || state != StateIdle {
				since = time.Time{}
				continue
			}
			if since.IsZero() || !slices.Equal(f.paddedRows, box) {
				since, box = time.Now(), f.paddedRows
			} else if time.Since(since) >= codexReadyStableDuration {
				return true
			}
		case <-deadline.C:
			return false
		case <-quit:
			return false
		}
	}
}

type codexSeat struct{ name, dir string }
type codexClear struct {
	thread string
	known  bool
}

// Called under sendMu after submission, including on a held message's
// actual release. A draft, hold or uncertain clear is not a reset.
// Codex saves a new conversation only after its first turn. Remember
// which saved ID predates the clear, without storing it on disk.
func (t *TUI) recordCodexTurn(cfg PaneConfig, text string, enter bool, v SendVerdict) {
	if !enter || (v.Outcome != DeliveryDelivered && v.Outcome != DeliverySteered) {
		return
	}
	key := codexSeat{cfg.Name, cfg.Dir}
	if text == "/clear" && v.Outcome == DeliveryDelivered {
		id, reason := codexWakeThread(cfg, t.codexLookup)
		t.codexClears.Store(key, codexClear{thread: id, known: reason == ""})
	} else if !strings.HasPrefix(strings.TrimSpace(text), "/") {
		t.codexClears.Delete(key)
	}
}

// The operator can also type a turn directly. A different saved ID in
// this exact folder proves that turn even if no send went through us.
func (t *TUI) codexStillCleared(cfg PaneConfig, thread string) bool {
	key := codexSeat{cfg.Name, cfg.Dir}
	v, ok := t.codexClears.Load(key)
	if !ok {
		return false
	}
	mark := v.(codexClear)
	if mark.known && thread != "" && thread != mark.thread {
		t.codexClears.Delete(key)
		return false
	}
	return true
}

// CodexClearedStart reports a deliberate fresh start after a clear.
func CodexClearedStart(agent string) string {
	return agent + " starts with a new session: it was cleared"
}

// A codexNotice accompanies a live replacement. A deliberate clear
// succeeds. A failed resume or an unconfirmed launch does not.
type codexNotice struct {
	agent, reason string
	cleared       bool
}

func (n *codexNotice) Error() string {
	if n.cleared {
		return CodexClearedStart(n.agent)
	}
	if n.reason == "" {
		return ResumeUnconfirmed(n.agent)
	}
	return fmt.Sprintf("%s is awake with a new session: its earlier conversation could not be continued (%s); re-dispatch its bead", n.agent, n.reason)
}

// continueCodex runs off-main before handing the pane its mail. The terminal
// starts here so a rejected resume can exit before the pane is published.
// The caller starts only the journal when it installs the chosen child.
func (t *TUI) continueCodex(cfg PaneConfig, wakeUntil time.Time, spawn func(PaneConfig) (*Pane, error)) (*Pane, *codexNotice, error) {
	// A wake with queued mail already has a deadline on those messages.
	deadline := wakeUntil
	if deadline.IsZero() {
		deadline = time.Now().Add(resumeTimeout)
	}
	thread, reason := codexWakeThread(cfg, t.codexLookup)
	cleared := t.codexStillCleared(cfg, thread)
	if cleared {
		thread, reason = "", ""
	}
	for {
		launch := cfg
		if thread != "" {
			launch.Command = append(slices.Clone(cfg.Command), "resume", thread)
		}
		p, err := spawn(launch)
		if err != nil {
			return nil, nil, err
		}
		// Never save a one-shot selector for the next launch.
		p.cfg.Command = cfg.Command
		p.safeGo = t.safeGo
		if wakeUntil.IsZero() {
			// A restart or a wake without queued mail has no message
			// carrying the deadline. Reserve it for the first send.
			p.firstCodexSendUntil = deadline
		}
		p.startTerminal()
		ready := p.codexResumeReady(t.quitCh, deadline)
		if !p.IsAlive() {
			p.Close()
			if thread == "" {
				return nil, nil, errors.New("Codex exited during startup")
			}
			thread, reason = "", "Codex exited while resuming"
			continue // One ordinary start, using only the remaining time.
		}
		if !ready {
			return p, &codexNotice{agent: cfg.Name}, nil
		}
		if cleared {
			return p, &codexNotice{agent: cfg.Name, cleared: true}, nil
		}
		if reason != "" {
			return p, &codexNotice{agent: cfg.Name, reason: reason}, nil
		}
		return p, nil, nil
	}
}
