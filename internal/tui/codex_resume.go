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

// The lookup runs once per waking seat under its resume lock. An empty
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
			if f := p.readAgentFrame(); f.box || f.dialog {
				return true
			}
		case <-deadline.C:
			return false
		case <-quit:
			return false
		}
	}
}
