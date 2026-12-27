// Package cmd implements the initech CLI commands using Cobra.
// Each subcommand lives in its own file. Root handles global flags and version.
package cmd

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
	"path/filepath"
	"slices"

	"github.com/nmelo/initech/internal/appserve"
	"github.com/nmelo/initech/internal/color"
	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/roles"
	"github.com/nmelo/initech/internal/tui"
	"github.com/nmelo/initech/internal/usage"
	"github.com/spf13/cobra"
)

// Version is set at build time via ldflags.
var Version = "dev"

var (
	resetLayout bool
	verbose     bool
	noColor     bool
	autoSuspend bool
	pprofAddr   string
	windowNum   int
	recordDir   string
)

var (
	executeRoot     = func() error { return rootCmd.Execute() }
	exitRoot        = os.Exit
	tuiRun          = tui.Run
	startWindowCopy = appserve.RunWindowCopy
	listenTCP       = net.Listen
	serveHTTP       = http.Serve
)

var rootCmd = &cobra.Command{
	Use:   "initech",
	Short: "Bootstrap and manage multi-agent development projects. Have you seen my stapler?",
	Long: initechOverview + "\n\n" + `Running initech with no subcommand launches the TUI.
Requires initech.yaml in the current directory or a parent directory.

Keybindings:
  ` + "`" + `                Open command modal
  Alt+Left/Right   Navigate between panes
  Alt+1            Layout preset 1 (default focus/1 pane, remappable in initech.yaml)
  Alt+2            Layout preset 2 (default 2x1)
  Alt+3            Layout preset 3 (default 3x1)
  Alt+4            Layout preset 4 (default 4x1)
  Alt+5            Layout preset 5 (default 3x2)
  Alt+6            Layout preset 6 (default 4x2)
  Alt+7            Layout preset 7 (default live)
  Shift+Alt+1-7    Same preset slot, in live (auto-managed) mode
  Alt+g            Quick grid popup: type columns, then rows (e.g. 3,2 = grid 3x2)
  Alt+l            Quick live popup: type columns, then rows (e.g. 3,2 = live 3x2)
  Alt+z            Zoom/unzoom focused pane
  Alt+f            Focus split: focused pane left, grid right (toggle)
  Alt+s            Toggle agent status overlay
  Alt+q            Quit

Commands (via ` + "`" + ` modal):
  grid CxR         Set grid layout (e.g. grid 3x3)
  focus [name]     Focus mode, optionally on a named agent
  zoom             Toggle zoom
  panel            Toggle agent overlay
  main             Focused pane left (40%), grid of others right (60%)
  live [CxR|auto]  Live mode: CxR = fixed grid, auto = auto-size
  pin <a> <slot>   Pin agent to live slot (0-based)
  unpin <slot>     Unpin slot, make it dynamic
  layout reset     Reset layout to auto-calculated defaults
  quit             Exit`,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if noColor {
			color.SetEnabled(false)
		}
		return nil
	},
	RunE: runTUI,
}

// exitCoder lets a command distinguish a truthful NO-OP from a failure by
// carrying its own exit code (ini-zffi). `initech resume` on an agent that is
// already running is not breakage the operator must fix, but it is not success
// either, and a script needs to tell those apart without parsing prose.
type exitCoder interface{ ExitCode() int }

// refreshStableCopy keeps the stable initech path for launchd jobs current:
// on the first run of a new release build it refreshes the copy at
// appserve.CopyPath (one stat when current; nothing on any output). A var so
// a test can see it run.
var refreshStableCopy = func() { appserve.RefreshStableCopy(appserve.SystemRefreshEnv(Version)) }

// Execute runs the root command.
func Execute() {
	refreshStableCopy()
	if err := executeRoot(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code := 1
		var ec exitCoder
		if errors.As(err, &ec) {
			code = ec.ExitCode()
		}
		exitRoot(code)
	}
}

func init() {
	rootCmd.Flags().BoolVar(&resetLayout, "reset-layout", false, "Ignore saved layout and start with auto-calculated defaults")
	rootCmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "Enable DEBUG-level logging to .initech/initech.log")
	rootCmd.Flags().BoolVar(&autoSuspend, "auto-suspend", false, "Enable automatic agent suspension under memory pressure")
	rootCmd.Flags().StringVar(&recordDir, "record", "", "Record every pane's output with timing to `DIR` (bare --record: "+recordFlagDefaultHint+"). Off by default; also the record_dir config key")
	rootCmd.Flags().Lookup("record").NoOptDefVal = recordFlagDefault
	rootCmd.Flags().StringVar(&pprofAddr, "pprof", "", "Start pprof HTTP server on the given localhost address (e.g. localhost:6060)")
	rootCmd.Flags().IntVar(&windowNum, "window", 0, "Attach as secondary window N of a running session, showing only the groups assigned to it. Closing it folds its agents back into window 1; rerunning restores them to this window.")
	rootCmd.PersistentFlags().BoolVar(&noColor, "no-color", false, "Disable colored output")

	// Register color functions as template functions so the usage template can
	// apply color to evaluated template expressions like .Name.
	cobra.AddTemplateFunc("cyanBold", color.CyanBold)
	cobra.AddTemplateFunc("blue", color.Blue)

	rootCmd.SetUsageTemplate(colorizedUsageTemplate)
	rootCmd.AddCommand(versionCmd)
}

// colorizedUsageTemplate is a Cobra usage template that applies color to
// section headers (cyan+bold) and subcommand names (blue). It is a modified
// version of Cobra's built-in default template.
const colorizedUsageTemplate = `{{cyanBold "Usage:"}}
{{- if .Runnable}}
  {{.UseLine}}
{{end}}
{{- if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]
{{end}}
{{- if gt (len .Aliases) 0}}

{{cyanBold "Aliases:"}}
  {{.NameAndAliases}}
{{end}}
{{- if .HasExample}}

{{cyanBold "Examples:"}}
{{.Example}}
{{end}}
{{- if .HasAvailableSubCommands}}

{{cyanBold "Available Commands:"}}
{{range .Commands}}{{if (or .IsAvailableCommand (eq .Name "help"))}}  {{.Name | printf "%-15s" | blue}}{{.Short}}
{{end}}{{end}}
{{- end}}
{{- if .HasAvailableLocalFlags}}

{{cyanBold "Flags:"}}
{{.LocalFlags.FlagUsages | trimRightSpace}}
{{end}}
{{- if .HasAvailableInheritedFlags}}

{{cyanBold "Global Flags:"}}
{{.InheritedFlags.FlagUsages | trimRightSpace}}
{{end}}
{{- if .HasHelpSubCommands}}

{{cyanBold "Additional help topics:"}}
{{range .Commands}}{{if .IsAdditionalHelpTopicCommand}}  {{.CommandPath | rpad .CommandPath .CommandPathPadding}} {{.Short}}
{{end}}{{end}}
{{end}}
{{- if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.
{{end}}
{{- if not .HasParent}}
` + usage.Notice + `
{{end}}`

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the initech version",
	RunE: func(cmd *cobra.Command, args []string) error {
		fmt.Printf("initech %s\n", Version)
		return nil
	},
}

func runTUI(cmd *cobra.Command, args []string) error {
	copyErr := startWindowCopy(Version)
	wd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get working directory: %w", err)
	}

	cfgPath, err := config.Discover(wd)
	if err != nil {
		return fmt.Errorf("no initech.yaml found. Run 'initech init' first")
	}

	proj, err := config.Load(cfgPath)
	if err != nil {
		// Execute prints the config error once. Command usage cannot fix it.
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		return fmt.Errorf("load config: %w", err)
	}

	// Secondary-window (viewer) mode. Deliberately applied AFTER config load
	// and validation, so --window is never a validation bypass: a malformed
	// config fails above with exactly the message plain `initech` gives, and
	// viewer mode is not even reachable until it has passed (ini-9ka.6).
	if windowNum != 0 {
		listenAddr := proj.WindowListen
		proj, err = viewerProject(proj, windowNum)
		if err != nil {
			return err
		}
		// Fail fast when there is nothing to attach to, rather than starting
		// an empty window that retries in the background forever.
		if err := checkWindowOneReachable(listenAddr, windowNum); err != nil {
			return err
		}
	}

	agents := make([]tui.PaneConfig, 0, len(proj.Roles))
	for _, roleName := range proj.Roles {
		pcfg, err := buildAgentPaneConfig(roleName, proj)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Warning:", err)
			continue
		}
		agents = append(agents, pcfg)
	}

	// Zero local agents is legal ONLY for a pure viewer: no roles configured
	// at all, with remotes to render instead (ini-9ka.1). This mirrors the
	// same narrow relaxation config.Validate makes, and deliberately keys off
	// len(proj.Roles) rather than len(agents): if the operator DID configure
	// roles and every one of them failed to build (missing directories), that
	// is still the error it always was, even when remotes are present.
	// Collapsing those two cases would turn a real "your workspace is broken"
	// diagnostic into a session that silently starts with nothing.
	if len(agents) == 0 && !(len(proj.Roles) == 0 && len(proj.Remotes) > 0) {
		return fmt.Errorf("no valid role directories found. Run 'initech init' to create them")
	}

	// Resolve auto-suspend: CLI flag overrides config. If the flag was
	// explicitly set on the command line, it wins. Otherwise, fall back to
	// the config file value.
	enableAutoSuspend := proj.Resource.AutoSuspend
	if cmd.Flags().Changed("auto-suspend") {
		enableAutoSuspend = autoSuspend
	}

	// Start pprof HTTP server when --pprof is set. Restricted to localhost
	// to prevent exposing goroutine dumps (which may contain in-memory tokens)
	// to the network.
	if pprofAddr != "" {
		host, _, err := net.SplitHostPort(pprofAddr)
		if err != nil {
			return fmt.Errorf("pprof: invalid address %q: %w", pprofAddr, err)
		}
		if host != "localhost" && host != "127.0.0.1" && host != "::1" && host != "" {
			return fmt.Errorf("pprof: refusing to bind to non-localhost address %q (security risk)", pprofAddr)
		}
		ln, err := listenTCP("tcp", pprofAddr)
		if err != nil {
			return fmt.Errorf("pprof listen on %s: %w", pprofAddr, err)
		}
		fmt.Fprintf(os.Stderr, "pprof server listening on http://%s/debug/pprof\n", ln.Addr())
		go func() { _ = serveHTTP(ln, nil) }()
	}

	recDir, err := resolveRecordDir(cmd.Flags().Changed("record"), recordDir, proj.RecordDir)
	if err != nil {
		return err
	}

	return tuiRun(tui.Config{
		WindowCopyErr:      copyErr,
		Agents:             agents,
		ProjectName:        proj.Name,
		ProjectRoot:        proj.Root,
		ResetLayout:        resetLayout,
		Verbose:            verbose,
		Version:            Version,
		AutoSuspend:        enableAutoSuspend,
		IdleSuspend:        proj.Resource.IdleSuspend.Value(),
		PressureThreshold:  proj.Resource.PressureThreshold,
		Project:            proj,
		ConfigPath:         cfgPath,
		PaneConfigBuilder:  buildReloadingPaneConfigBuilder(cfgPath, buildAgentPaneConfig),
		OnAttentionConsent: attentionConsentRecorder(cfgPath, proj),
		RecordDir:          recDir,
		AfterFirstFrame:    usagePingHook(proj, windowNum, os.Getenv),
	})
}

// usagePingHook returns the daily anonymous usage ping for the TUI to run
// after its first frame, or nil when it must not run: any --window viewer,
// telemetry: false in initech.yaml, or DO_NOT_TRACK in the environment. Nil
// means no client at all: no install id file, no request (ini-62tn). The
// result of the ping is dropped; it never reaches the screen or stderr.
func usagePingHook(proj *config.Project, window int, getenv func(string) string) func() {
	if window != 0 || !usage.Enabled(proj.Telemetry, getenv) {
		return nil
	}
	return func() {
		_ = usage.Ping(usage.Options{
			Version: Version,
			Debug:   func(msg string, args ...any) { tui.LogDebug("usage", msg, args...) },
		})
	}
}

// agentCommand resolves the launch arguments without reading the workspace
// or Claude settings. Only the default command path accepts extra Claude
// settings. A role's command override already supplies the entire command.
func agentCommand(roleName string, proj *config.Project) (argv []string, addClaudeSettings bool) {
	if mock := os.Getenv("INITECH_MOCK_AGENT"); mock != "" {
		return []string{mock}, false
	}
	ov := proj.RoleOverrides[roleName]
	if len(ov.Command) > 0 {
		return slices.Clone(ov.Command), false
	}
	argv = slices.Clone(proj.ClaudeCommand)
	if len(argv) == 0 {
		argv = []string{"claude"}
	}
	return append(argv, roles.ResolveClaudeArgs(roleName, proj.ClaudeArgs, ov.ClaudeArgs)...), true
}

// buildAgentPaneConfig constructs a PaneConfig for the given role from the
// project config. Returns an error if the workspace directory does not exist.
// INITECH_SOCKET and INITECH_AGENT are NOT set here; the TUI injects them
// at pane-creation time so they reflect the live socket path.
func buildAgentPaneConfig(roleName string, proj *config.Project) (tui.PaneConfig, error) {
	ov := proj.RoleOverrides[roleName]
	argv, addClaudeSettings := agentCommand(roleName, proj)

	dir := filepath.Join(proj.Root, roleName)
	if ov.Dir != "" {
		dir = ov.Dir
	}

	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return tui.PaneConfig{}, fmt.Errorf("role %q directory does not exist: %s", roleName, dir)
	}

	// Force Claude's notification channel so tier-1 attention detection does
	// not depend on a terminal-identity resolution that host IDE markers can
	// hijack (ini-2fd). NotifChannelArgs stands down when the operator passes
	// their own --settings or has already chosen a channel, so this is
	// unconditional-when-absent, not a silent override. It goes after the
	// role's claude_args so the arguments it inspects are the final ones.
	if addClaudeSettings {
		argv = append(argv, tui.NotifChannelArgs(dir, argv)...)
	}

	var env []string

	agentType, noBracketedPaste, submitKey := resolvePaneBehavior(ov)

	return tui.PaneConfig{
		Name:             roleName,
		Command:          argv,
		Dir:              dir,
		Env:              env,
		AgentType:        agentType,
		OutputActivity:   ov.AgentType == "" && agentType == config.AgentTypeClaudeCode && !config.IsClaudeCommand(argv),
		NoBracketedPaste: noBracketedPaste,
		SubmitKey:        submitKey,
		BeadsEnabled:     proj.Beads.IsEnabled(),
	}, nil
}
