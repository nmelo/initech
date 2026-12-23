package cmd

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nmelo/initech/internal/appserve"
	"github.com/nmelo/initech/internal/beadcomments"
	"github.com/nmelo/initech/internal/config"
	iexec "github.com/nmelo/initech/internal/exec"
	"github.com/nmelo/initech/internal/progress"
	"github.com/nmelo/initech/internal/tui"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var (
	appServeListen   string
	appServePort     int
	appServeProjects []string
)

var appServeCmd = &cobra.Command{
	Use:   "app-serve",
	Short: "Serve the initech app (iPhone and iPad) over the tailnet",
	Long: `initech app-serve is the Mac-side service the initech app talks to. It
listens on one address only: by default this Mac's Tailscale address, and
with --listen local-network the LAN address, for the build phase while
Tailscale is stopped. It never binds 0.0.0.0 or loopback.

It serves HTTPS only (TLS 1.3) with its own self-signed certificate, which
the app pins by the fingerprint in the pairing link. Every request carries
the device token (Authorization: Bearer <token>); a missing or wrong token
is refused with 401 and no body. Issue the token with initech app-serve
token, which prints it once.

It finds rigs by scanning each --projects folder for <folder>/*/initech.yaml
and serves, for every rig whose initech answers: GET /v1/rigs and
GET /v1/status (what initech status --json prints, with each pane's last
screen lines while it shows a dialog, a banner or a prompt; read at most once
every 5 seconds), and the rest of the API in the operator guide. Its only bd
and git calls on a timer are the progress read every 5 minutes.`,
	Args: cobra.NoArgs,
	RunE: runAppServe,
}

var appServeTokenCmd = &cobra.Command{
	Use:   "token",
	Short: "Issue the app's device token and print it once, as the pairing link",
	Long: `initech app-serve token makes a new device token, stores only its
SHA-256 (~/.config/initech/app-serve/token.sha256, mode 0600) and prints the
pairing link once:

  initech://pair?host=<address>&port=<port>&token=<token>&fp=<pin>

fp is the SHA-256 of the service's certificate (made on the first run,
~/.config/initech/app-serve/cert.pem, key 0600, kept across re-pairing),
which the app pins. The address is the one initech app-serve binds with the same --listen and
--port. A new token replaces the old one, so the device paired before is
refused from then on. The token is never printed again; run this again to
pair a device.`,
	Args: cobra.NoArgs,
	RunE: runAppServeToken,
}

func init() {
	for _, c := range []*cobra.Command{appServeCmd, appServeTokenCmd} {
		c.Flags().StringVar(&appServeListen, "listen", appserve.ListenTailnet, "where to listen: tailnet (the default and the release setting) or local-network (the LAN, while Tailscale is stopped)")
		c.Flags().IntVar(&appServePort, "port", appserve.DefaultPort, "TCP port")
	}
	appServeCmd.Flags().StringSliceVar(&appServeProjects, "projects", nil, "a folder whose subfolders are rigs (repeatable); default: the folder holding the rig found from the current directory")
	appServeCmd.Flags().StringVar(&appServeSource, "source", "", "the path install was run as, when the job runs a copy of it (written by install)")
	appServeCmd.Flags().MarkHidden("source") //nolint:errcheck // the flag is defined on the line above
	appServeCmd.AddCommand(appServeTokenCmd)
	rootCmd.AddCommand(appServeCmd)
}

// Seams for tests.
var (
	appServeStateDir = func() string {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, ".config", "initech", "app-serve")
	}
	appServeAddrs                  = appserve.SystemAddrs
	appServeRunner    iexec.Runner = &iexec.DefaultRunner{}
	appServeAddrEvery              = 30 * time.Second
	// appServeAfter is the timer the address watch and the wait for a
	// tailnet address use: a seam, so a test fires each tick itself.
	appServeAfter = time.After
	// appServeSource is --source: the path install was run as, the link an
	// upgrade moves, when the job runs a copy at appserve.CopyPath.
	appServeSource      string
	appServeListenOn    = appserve.Listen
	appServeExecutable  = os.Executable
	appServeLstat       = os.Lstat
	appServeResolve     = filepath.EvalSymlinks
	appServeBinaryEvery = appserve.BinaryEvery
	appServeDrainGrace  = appserve.DrainGrace
)

// errBinaryReplaced ends a serve whose initech an upgrade replaced: a
// planned restart, which RunMarked counts clean and the command exits 0 on,
// so its one log line is the only one.
var errBinaryReplaced = fmt.Errorf("the initech it runs was replaced: %w", appserve.ErrPlannedRestart)

func runAppServeToken(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	ip, err := appServeBindIP()
	if err != nil {
		return err
	}
	_, fp, err := appserve.EnsureCert(appServeStateDir())
	if err != nil {
		return fmt.Errorf("make certificate: %w", err)
	}
	token, err := appserve.IssueToken(appServeStateDir())
	if err != nil {
		return fmt.Errorf("issue token: %w", err)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintln(out, "Pair the app with this link (shown once; a new token revokes the previous device):")
	link := appserve.PairURL(ip.String(), appServePort, token, fp)
	fmt.Fprintln(out, link)
	code, err := appserve.RenderQR(link)
	if err != nil {
		return fmt.Errorf("draw the QR code: %w; the link above still pairs", err)
	}
	fmt.Fprint(out, "\n"+code)
	return nil
}

func appServeBindIP() (net.IP, error) {
	return appServeBindIPFrom(appServeListen, appServeAddrs)
}

// appServeBindIPFrom is the address to bind for listen over the interfaces
// addrs reads.
func appServeBindIPFrom(listen string, addrs func() ([]appserve.IfaceAddr, error)) (net.IP, error) {
	list, err := addrs()
	if err != nil {
		return nil, fmt.Errorf("read interfaces: %w", err)
	}
	return appserve.BindAddr(listen, list)
}

// appServeAPNsClient is the client pushes go out on (HTTP/2 to Apple), and
// appServeAPNsHost, when set, the host instead of Apple's: seams for tests.
var (
	appServeAPNsClient = &http.Client{}
	appServeAPNsHost   = ""
)

// appServePushes sends pushes from the feed once a poll has read the rigs'
// settings: one apns block, then its key. Until then it says once why not and
// looks again after every poll; once they load it says where pushes go, and
// keeps those settings until the next start. A devices file that cannot be
// read is said once and is final.
func appServePushes(ctx context.Context, srv *appserve.Server, b *appBackend, errw io.Writer) {
	select {
	case <-ctx.Done():
		return
	case <-srv.FirstPoll():
	}
	// No block, two different blocks, or a key that does not load is not
	// final: a first scan held at a permission dialog reads no rig. Say so
	// once, look again after every poll, and say so once when pushes start.
	var cfg appserve.APNsConfig
	var key *ecdsa.PrivateKey
	said := false
	for {
		next := srv.NextPoll()
		var err error
		if cfg, err = b.APNs(); err == nil {
			if key, err = appserve.LoadAPNsKey(cfg); err == nil {
				break
			}
		}
		if !said {
			fmt.Fprintf(errw, "initech app-serve: no pushes yet: %v; looking again at each poll\n", err)
			said = true
		}
		select {
		case <-ctx.Done():
			return
		case <-next:
		}
	}
	if srv.Devices() == nil {
		fmt.Fprintln(errw, "initech app-serve: no pushes: the devices file could not be read")
		return
	}
	host := cfg.Host()
	if appServeAPNsHost != "" {
		host = appServeAPNsHost
	}
	sender := appserve.NewSender(cfg, key, host, appServeAPNsClient, srv.Devices(), time.Now, func(line string) { fmt.Fprintln(errw, line) })
	fmt.Fprintf(errw, "initech app-serve: pushes go to %s for %s\n", host, cfg.Topic)
	appserve.NewPusher(srv.Feed(), func(p appserve.Payload) { sender.Push(p, nil) }).Run(ctx)
}

// Waiting is the rig's beads in waiting_on_nelson, from one bd list in its
// root; a rig with beads off has none.
func (b *appBackend) Waiting(r appserve.Rig) ([]appserve.WaitingBead, error) {
	p, err := config.Load(filepath.Join(r.Root, "initech.yaml"))
	if err != nil {
		return nil, err
	}
	if !p.Beads.IsEnabled() {
		return nil, nil
	}
	raw, err := b.runner.RunInDir(r.Root, "bd", "list", "--status", "waiting_on_nelson", "--json")
	if err != nil {
		return nil, err
	}
	var beads []appserve.WaitingBead
	if err := json.Unmarshal([]byte(raw), &beads); err != nil {
		return nil, err
	}
	return beads, nil
}

// appServeLeavePane drops what a shell inside a pane inherits. The service
// serves every rig and speaks as the operator: INITECH_SOCKET would aim its
// reads at that pane's rig and INITECH_AGENT would sign its sends as that
// agent.
func appServeLeavePane() {
	os.Unsetenv("INITECH_SOCKET")
	os.Unsetenv("INITECH_AGENT")
}

func runAppServe(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	appServeLeavePane()
	appserve.NarrowLog(os.Stderr, cmd.ErrOrStderr())
	errw := cmd.ErrOrStderr()
	base := cmd.Context()
	if base == nil {
		base = context.Background()
	}
	ctx, stop := signal.NotifyContext(base, os.Interrupt, syscall.SIGTERM)
	defer stop()

	dirs, err := appServeRigFolders()
	if err != nil {
		return err
	}
	state := appServeStateDir()
	cert, _, err := appserve.EnsureCert(state)
	if err != nil {
		return fmt.Errorf("certificate: %w", err)
	}
	if _, err := appserve.LoadDigest(state); err != nil {
		fmt.Fprintf(errw, "initech app-serve: %v; every request is refused until then\n", err)
	}
	backend := &appBackend{dirs: dirs, runner: appServeRunner, report: func(dir, why string) {
		appserve.ReportFolder(state, appServeNotify, errw, dir, why)
	}}
	srv := appserve.New(appserve.Config{
		Backend:  backend,
		TokenDir: state,
		StateDir: state,
		OnStuck:  func(notice string) { fmt.Fprintln(errw, notice) },
	})
	// The seams the service reads after it starts are taken as values here,
	// so a test that restores them once the service returns does not race a
	// goroutine that has not yet seen ctx end.
	addrEvery, addrs, listen, listenOn, port := appServeAddrEvery, appServeAddrs, appServeListen, appServeListenOn, appServePort
	after, notify := appServeAfter, appServeNotify
	find := func() (net.IP, error) { return appServeBindIPFrom(listen, addrs) }
	// With no tailnet address the service waits for one in-process (ini-she):
	// one line in, the listening line out, a retry from 2 s to 60 s between,
	// nothing per try and never a wider bind. An exit here would only have
	// launchd start it again ten seconds later, forever.
	waitForTailnet := func(stop <-chan struct{}) (net.IP, error) {
		return appserve.WaitForTailnet(ctx, stop, find, after, errw, func() {
			appserve.ReportTailnetWait(state, notify, errw)
		})
	}
	ip, err := waitForTailnet(nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil // stopped while waiting: a clean exit, and nothing was serving
		}
		return err
	}
	ln, err := listenOn(ip, port)
	if err != nil {
		return err
	}
	fmt.Fprintf(errw, "initech app-serve listening on %s (%s), rigs under %v\n", ln.Addr(), listen, dirs)
	go srv.Run(ctx)
	go srv.RunProgress(ctx)
	go srv.RunTail(ctx)
	go srv.RunPaneText(ctx)
	go srv.RunWaiting(ctx)
	go appServePushes(ctx, srv, backend, errw)

	binEvery, resolve, grace := appServeBinaryEvery, appServeResolve, appServeDrainGrace
	codesign, source := appServeCodesign, appServeSource
	// watchAddr looks at the bound address every addrEvery while ln serves.
	// The tailnet address gone (Tailscale stopped) closes lost and the
	// listener: the service waits for it in-process and binds again. Any other
	// change (DHCP, a new address) closes moved and the listener: the run
	// ends, and launchd starts it again on the new one. Closing done ends the
	// look.
	watchAddr := func(ln net.Listener, ip net.IP) (lost, moved, done chan struct{}) {
		lost, moved, done = make(chan struct{}), make(chan struct{}), make(chan struct{})
		go func() {
			for {
				select {
				case <-ctx.Done():
					ln.Close()
					return
				case <-done:
					return
				case <-after(addrEvery):
				}
				cur, err := find()
				if errors.Is(err, appserve.ErrNoTailnet) {
					close(lost)
					ln.Close()
					return
				}
				if err != nil || !cur.Equal(ip) {
					close(moved)
					ln.Close()
					return
				}
			}
		}()
		return lost, moved, done
	}
	// An upgrade moves the link to a new build. When the job runs the copy
	// at the fixed path (--source names the link), the service copies the new
	// build over its copy first: macOS keys the Desktop grant by that path, so
	// it holds. Then it says so once, lets requests in flight finish and
	// exits, and KeepAlive starts the new build. A copy that fails is logged
	// once, notified at most hourly, and tried again at the next tick, while
	// the old build keeps running. Without --source the service follows its
	// own path, the link launchd ran.
	replaced := make(chan struct{})
	if exe, err := appServeExecutable(); err != nil {
		fmt.Fprintf(errw, "initech app-serve: its own path is unknown (%v), so an upgrade does not restart the service\n", err)
	} else {
		watch, copyTo := exe, ""
		if source != "" {
			watch, copyTo = source, exe
		}
		if start, ok := appserve.ArmBinaryWatch(watch, appServeLstat, resolve, errw); ok {
			from := start
			if copyTo != "" && !appserve.SameBytes(start, copyTo) {
				// Upgraded while the service was not running: the copy is
				// behind the link, so the first tick puts the new build in.
				start, from = "", copyTo
			}
			go func() {
				tick := time.NewTicker(binEvery)
				defer tick.Stop()
				said := ""
				for {
					to := appserve.BinaryReplaced(ctx, watch, start, resolve, tick.C)
					if to == "" {
						return
					}
					if copyTo != "" {
						if err := appserve.InstallCopy(codesign, to, copyTo); err != nil {
							line := appserve.UpgradeFailedLine(to, copyTo, err)
							if line != said {
								fmt.Fprintln(errw, line)
								said = line
							}
							appserve.ReportUpgradeFailure(state, notify, errw, line)
							continue
						}
					}
					fmt.Fprintln(errw, appserve.ReplacedLine(from, to))
					close(replaced)
					return
				}
			}()
		}
	}
	err = appserve.RunMarked(state, notify, errw, func() error {
		for {
			lost, moved, done := watchAddr(ln, ip)
			err := appserve.ServeTLSUntil(ln, srv.Handler(), cert, replaced, grace)
			close(done)
			select {
			case <-replaced:
				return errBinaryReplaced
			default:
			}
			select {
			case <-moved:
				return fmt.Errorf("the address %s went away; restarting on the new one: %w", ip, appserve.ErrPlannedRestart)
			default:
			}
			if ctx.Err() != nil {
				return nil
			}
			select {
			case <-lost:
			default:
				return err
			}
			// The tailnet address went away: wait for it here, the same way
			// as at start, and serve again on the address that comes back.
			if ip, err = waitForTailnet(replaced); err != nil {
				if errors.Is(err, appserve.ErrWaitStopped) {
					return errBinaryReplaced
				}
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
			if ln, err = listenOn(ip, port); err != nil {
				return err
			}
			fmt.Fprintf(errw, "initech app-serve listening on %s (%s), rigs under %v\n", ln.Addr(), listen, dirs)
		}
	})
	if errors.Is(err, errBinaryReplaced) {
		return nil
	}
	return err
}

// appServeRigFolders is the folders to scan for rigs: --projects, else the
// folder holding the rig found from the current directory.
func appServeRigFolders() ([]string, error) {
	if len(appServeProjects) > 0 {
		return appServeProjects, nil
	}
	if p := discoverProjectBestEffort(); p != nil {
		return []string{filepath.Dir(p.Root)}, nil
	}
	return nil, fmt.Errorf("no rig folder: run from inside a rig or pass --projects <folder>")
}

// appBackend is the app service's Backend over the code initech status,
// peek and send run.
type appBackend struct {
	dirs   []string
	runner iexec.Runner
	report func(dir, why string) // told once when a rig folder does not answer or is refused

	textMu   sync.Mutex
	textOlds map[string]os.FileInfo // by rig root: the socket of a TUI too old for PaneTexts

	readersMu sync.Mutex
	readers   map[string]*beadcomments.Reader // by rig folder

	scanOnce sync.Once
	folders  *appserve.FolderScan

	apnsMu sync.Mutex
	apns   map[string]appserve.APNsConfig // by initech.yaml path

	refusedMu sync.Mutex
	refused   map[string]bool // folders reported refused, until they read again
}

// FindRigs is the rigs in the scan folders, a folder that does not answer in
// time left out (appserve.FolderScan).
func (b *appBackend) FindRigs() []appserve.Rig {
	return b.scan().Scan(b.dirs)
}

// scan is the backend's one FolderScan, kept across scans so a held folder
// stays one read and one report.
func (b *appBackend) scan() *appserve.FolderScan {
	b.scanOnce.Do(func() {
		b.folders = &appserve.FolderScan{Read: b.readRigFolder, OnHeld: func(dir string) {
			if b.report != nil {
				b.report(dir, "it has not answered")
			}
		}}
	})
	return b.folders
}

// apnsBlock is the part of an initech.yaml the pushes read.
type apnsBlock struct {
	APNs *appserve.APNsConfig `yaml:"apns"`
}

// readAPNs records the apns block of the initech.yaml at path, if it has one.
func (b *appBackend) readAPNs(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var blk apnsBlock
	if yaml.Unmarshal(raw, &blk) != nil || blk.APNs == nil {
		return
	}
	b.apnsMu.Lock()
	defer b.apnsMu.Unlock()
	if b.apns == nil {
		b.apns = map[string]appserve.APNsConfig{}
	}
	b.apns[path] = *blk.APNs
}

// APNs is the push settings: the apns block of whichever rig's initech.yaml
// the scans found holding one. None is an error, and so are two different
// ones, which would make the push depend on scan order.
func (b *appBackend) APNs() (appserve.APNsConfig, error) {
	b.apnsMu.Lock()
	defer b.apnsMu.Unlock()
	var paths []string
	for p := range b.apns {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return appserve.APNsConfig{}, errors.New("no apns block in any rig's initech.yaml")
	}
	first := b.apns[paths[0]]
	for _, p := range paths[1:] {
		if b.apns[p] != first {
			return appserve.APNsConfig{}, fmt.Errorf("%s and %s hold different apns blocks", paths[0], p)
		}
	}
	return first, nil
}

// readRigFolder is every <dir>/*/initech.yaml that loads. Glob swallows I/O
// errors, so the folder is read first: one macOS refuses, or that is not
// there, would otherwise read as a folder with no rigs and nothing said.
func (b *appBackend) readRigFolder(dir string) []appserve.Rig {
	_, err := os.ReadDir(dir)
	b.refusedMu.Lock()
	first := err != nil && !b.refused[dir]
	if err != nil {
		if b.refused == nil {
			b.refused = map[string]bool{}
		}
		b.refused[dir] = true
	} else {
		delete(b.refused, dir)
	}
	b.refusedMu.Unlock()
	if first && b.report != nil {
		b.report(dir, err.Error())
	}
	if err != nil {
		return nil
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*", "initech.yaml"))
	sort.Strings(matches)
	var rigs []appserve.Rig
	for _, m := range matches {
		b.readAPNs(m)
		p, err := config.Load(m)
		if err != nil || p.Root == "" {
			continue
		}
		rigs = append(rigs, appserve.Rig{Name: p.Name, Root: p.Root, Socket: tui.SocketPath(p.Root, p.Name)})
	}
	return rigs
}

// Panes is the TUI's pane list with screen detail: state and banner, as
// status --json reads them, and no bd.
func (b *appBackend) Panes(r appserve.Rig) ([]appserve.PaneState, error) {
	return b.PanesFor(r, "")
}

// PanesFor is Panes, telling the TUI that pane's conversation is wanted.
func (b *appBackend) PanesFor(r appserve.Rig, pane string) ([]appserve.PaneState, error) {
	if _, err := os.Stat(r.Socket); err != nil {
		return nil, err
	}
	resp, err := ipcCallSocket(r.Socket, tui.IPCRequest{Action: "list", Detail: true, Target: pane})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	var panes []paneInfo
	if err := json.Unmarshal([]byte(resp.Data), &panes); err != nil {
		return nil, err
	}
	out := make([]appserve.PaneState, 0, len(panes))
	for _, pi := range panes {
		ps := appserve.PaneState{Name: pi.Name, Banner: pi.Banner, SessionFile: transcriptOf(pi, r.Root),
			Strip: pi.Strip, Draft: pi.Draft,
			OtherEngine: !tui.KeepsClaudeTranscript(engineOf(pi)), SaidNothing: pi.SessionNone}
		if s := agentState(pi); s != nil {
			ps.State = *s
		}
		out = append(out, ps)
	}
	return out, nil
}

// PaneTexts asks the rig's TUI whose strip or unsent text changed since mark. A
// TUI that does not know the question is asked once: a restarted one, and so
// perhaps a newer one, has another socket.
func (b *appBackend) PaneTexts(r appserve.Rig, mark string) (string, []appserve.PaneText, error) {
	sock, err := os.Stat(r.Socket)
	if err != nil {
		return "", nil, err
	}
	b.textMu.Lock()
	old := b.textOlds[r.Root]
	b.textMu.Unlock()
	if old != nil && os.SameFile(old, sock) && old.ModTime().Equal(sock.ModTime()) {
		return "", nil, appserve.ErrNoPaneText
	}
	resp, err := ipcCallSocket(r.Socket, tui.IPCRequest{Action: tui.PaneTextAction, Mark: mark})
	if err != nil {
		return "", nil, err
	}
	if strings.HasPrefix(resp.Error, "unknown action") {
		b.textMu.Lock()
		if b.textOlds == nil {
			b.textOlds = map[string]os.FileInfo{}
		}
		b.textOlds[r.Root] = sock
		b.textMu.Unlock()
		return "", nil, appserve.ErrNoPaneText
	}
	if !resp.OK {
		return "", nil, fmt.Errorf("%s", resp.Error)
	}
	var answer struct {
		Mark  string              `json:"mark"`
		Panes []appserve.PaneText `json:"panes"`
	}
	if err := json.Unmarshal([]byte(resp.Data), &answer); err != nil {
		return "", nil, errors.New("the TUI's answer could not be read") // without its words
	}
	return answer.Mark, answer.Panes, nil
}

// Status is initech status --json for the rig, bd read in its root.
func (b *appBackend) Status(r appserve.Rig) ([]map[string]any, error) {
	p, err := config.Load(filepath.Join(r.Root, "initech.yaml"))
	if err != nil {
		return nil, err
	}
	st, err := collectStatus(b.runner, r.Socket, p, r.Root, true)
	if err != nil {
		return nil, err
	}
	return agentsAsMaps(statusAgents(st))
}

// agentsAsMaps is the agents as the JSON objects status --json prints.
func agentsAsMaps(agents []agentJSON) ([]map[string]any, error) {
	raw, err := json.Marshal(agents)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []map[string]any{}
	}
	return out, nil
}

// appServeProgressHours is the window of the service's progress reports,
// initech progress's default.
const appServeProgressHours = 6

// ActiveProgress is one report for each effort with a bead in flight or in
// waiting, so an effort holding only waiting beads still has one, all built
// from one read of bd; a rig with beads off has none.
func (b *appBackend) ActiveProgress(r appserve.Rig) ([]progress.Report, error) {
	p, err := config.Load(filepath.Join(r.Root, "initech.yaml"))
	if err != nil {
		return nil, err
	}
	if !p.Beads.IsEnabled() {
		return nil, nil
	}
	rd, err := readProgress(b.runner, p, b.commentReader(p.Root))
	if err != nil {
		return nil, err
	}
	var out []progress.Report
	for _, prefix := range activeEfforts(rd.all) {
		out = append(out, rd.report(prefix, appServeProgressHours, p.Beads.Value(), progressNow().UTC()))
	}
	return out, nil
}

// activeEfforts is the effort prefixes of the beads in flight or in waiting,
// sorted.
func activeEfforts(beads []progress.Bead) []string {
	seen := map[string]bool{}
	var out []string
	for _, bd := range beads {
		if !isShownStatus(bd.Status) && bd.Status != "waiting" {
			continue
		}
		prefix, _ := progress.Effort(bd.ID)
		if !seen[prefix] {
			seen[prefix] = true
			out = append(out, prefix)
		}
	}
	slices.Sort(out)
	return out
}

// Progress is initech progress --json for the rig and prefix.
func (b *appBackend) Progress(r appserve.Rig, prefix string) (progress.Report, error) {
	p, err := config.Load(filepath.Join(r.Root, "initech.yaml"))
	if err != nil {
		return progress.Report{}, err
	}
	rd, err := readProgress(b.runner, p, b.commentReader(p.Root))
	if err != nil {
		return progress.Report{}, err
	}
	return rd.report(prefix, appServeProgressHours, p.Beads.Value(), progressNow().UTC()), nil
}

// commentReader is the rig at root's comment reader, one for the life of the
// service: one service reads rigs whose bd answers SQL and rigs whose bd
// refuses it.
func (b *appBackend) commentReader(root string) *beadcomments.Reader {
	b.readersMu.Lock()
	defer b.readersMu.Unlock()
	if b.readers == nil {
		b.readers = map[string]*beadcomments.Reader{}
	}
	if b.readers[root] == nil {
		b.readers[root] = &beadcomments.Reader{Runner: b.runner, Dir: root}
	}
	return b.readers[root]
}

// Screen is the pane's last lines, as initech peek reads them.
func (b *appBackend) Screen(r appserve.Rig, pane string, lines int) ([]string, error) {
	resp, err := ipcCallSocket(r.Socket, tui.IPCRequest{Action: "peek", Target: pane, Lines: lines})
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		return nil, fmt.Errorf("%s", resp.Error)
	}
	return appserve.SplitScreen(resp.Data), nil
}
