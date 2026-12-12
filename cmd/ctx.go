package cmd

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/ctxreport"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
)

func init() {
	cmd := &cobra.Command{
		Use:           "ctx <agents|glob|all> --since <duration|time> [--until <time>]",
		Short:         "Show mean, latest and peak context tokens per model call",
		Example:       "  initech ctx all --since 1h\n  initech ctx 'eng*' --since 09:00 --until 10:00\n  initech ctx eng1,qa1 --since 30m",
		Args:          cobra.ExactArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          runCtx,
	}
	cmd.Flags().String("since", "", "Start time (RFC 3339 or local HH:MM) or duration back from the end")
	cmd.Flags().String("until", "", "End time, excluded (RFC 3339 or local HH:MM, default now)")
	rootCmd.AddCommand(cmd)
}

func ctxTime(s string, now time.Time) (time.Time, error) {
	if clock, err := time.Parse("15:04", s); err == nil {
		return time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, now.Location()), nil
	}
	return time.Parse(time.RFC3339, s)
}

func ctxWindow(since, until string, now time.Time) (time.Time, time.Time, error) {
	end := now
	var start time.Time
	var err error
	if until != "" {
		end, err = ctxTime(until, now)
		if err != nil {
			return start, end, fmt.Errorf("--until %q must be RFC 3339 or HH:MM", until)
		}
	}
	if d, e := time.ParseDuration(since); e == nil {
		start = end.Add(-d)
	} else if start, err = ctxTime(since, now); err != nil {
		return start, end, fmt.Errorf("--since requires a duration, RFC 3339 time or HH:MM")
	}
	if !start.Before(end) {
		return start, end, fmt.Errorf("--since must precede the end of the period")
	}
	return start, end, nil
}

func ctxAgents(selector string, roles []string) ([]string, error) {
	var result []string
	seen := make(map[string]bool)
	for pattern := range strings.SplitSeq(selector, ",") {
		pattern = strings.TrimSpace(pattern)
		matched := false
		for _, role := range roles {
			ok, err := path.Match(pattern, role)
			if err != nil {
				return nil, fmt.Errorf("invalid agent pattern %q", pattern)
			}
			if ok || pattern == "all" {
				matched = true
				if !seen[role] {
					result = append(result, role)
					seen[role] = true
				}
			}
		}
		if !matched {
			return nil, fmt.Errorf("no local agents match %q", pattern)
		}
	}
	return result, nil
}

func runCtx(cmd *cobra.Command, args []string) error {
	since, _ := cmd.Flags().GetString("since")
	until, _ := cmd.Flags().GetString("until")
	start, end, err := ctxWindow(since, until, time.Now())
	if err != nil {
		return err
	}
	cfg, err := config.Discover(".")
	if err != nil {
		return err
	}
	proj, err := config.Load(cfg)
	if err != nil {
		return err
	}
	agents, err := ctxAgents(args[0], proj.Roles)
	if err != nil {
		return err
	}
	cache, err := ctxreport.Open()
	if err != nil {
		return fmt.Errorf("open context cache: %w", err)
	}

	// A failure on the last agent must not leave a partial report on stdout.
	var out strings.Builder
	fmt.Fprintf(&out, "Window [%s, %s)\n", ctxStamp(start), ctxStamp(end))
	table := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(table, "AGENT\tSAMPLE\tMEAN\tLATEST\tPEAK\tCOMPACTIONS\tFIRST CALL\tLAST CALL")
	var group ctxreport.Sessions
	var recorded map[string]bool
	for _, name := range agents {
		ov := proj.RoleOverrides[name]
		agentType, _, _ := resolvePaneBehavior(ov)
		if agentType != config.AgentTypeClaudeCode {
			fmt.Fprintf(table, "%s\tnot reported\n", name)
			continue
		}
		dir := ov.Dir
		if dir == "" {
			dir = filepath.Join(proj.Root, name)
		}
		sessions, found, err := cache.Sessions(dir)
		if err != nil {
			return fmt.Errorf("ctx %s: %w", name, err)
		}
		if !found {
			// A scaffolded role may never have run. Consult the rig's
			// records once, only when a folder is missing.
			if recorded == nil {
				recorded, err = tui.RecordedSessionRoles(proj.Root, proj.Name)
				if err != nil {
					return fmt.Errorf("ctx %s: read session records: %w", name, err)
				}
			}
			if recorded[name] {
				return fmt.Errorf("ctx %s: no Claude session folder found for a previously recorded session", name)
			}
		}
		writeCtxRow(table, name, sessions.Stats(start, end))
		group.Merge(sessions)
	}
	writeCtxRow(table, "group", group.Stats(start, end))
	if err := table.Flush(); err != nil {
		return err
	}
	_, err = fmt.Fprint(cmd.OutOrStdout(), out.String())
	return err
}

func ctxStamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func writeCtxRow(w *tabwriter.Writer, name string, s ctxreport.Stats) {
	if s.Calls == 0 {
		fmt.Fprintf(w, "%s\t0 calls\t-\t-\t-\t%d\t-\t-\n", name, s.Compactions)
		return
	}
	mean := (s.Total + int64(s.Calls)/2) / int64(s.Calls)
	fmt.Fprintf(w, "%s\t%d call%s\t%d\t%d\t%d\t%d\t%s\t%s\n", name, s.Calls, plural(s.Calls), mean, s.Latest, s.Peak, s.Compactions, ctxStamp(s.First), ctxStamp(s.Last))
}
