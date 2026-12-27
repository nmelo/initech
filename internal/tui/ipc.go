package tui

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"github.com/charmbracelet/x/vt"
	"io"
	"net"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/mattn/go-runewidth"
	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/machine"
	"github.com/nmelo/initech/internal/rignumbers"
)

const (
	prodRawSubmitDelay            = 200 * time.Millisecond
	prodBracketedPasteSubmitDelay = 500 * time.Millisecond
)

// submitDelaySetting is a submit wait read atomically on every send. The
// production value never changes; the shared test helpers shorten it for one
// test and restore it in Cleanup, while a send another test left running may
// still be reading it, so a bare variable would race (ini-tio).
type submitDelaySetting struct{ ns atomic.Int64 }

func newSubmitDelaySetting(d time.Duration) *submitDelaySetting {
	s := &submitDelaySetting{}
	s.ns.Store(int64(d))
	return s
}

// Get returns the current wait.
func (s *submitDelaySetting) Get() time.Duration { return time.Duration(s.ns.Load()) }

func (s *submitDelaySetting) set(d time.Duration) { s.ns.Store(int64(d)) }

// rawSubmitDelay lets a non-bracketed paste burst expire before the Enter;
// bracketedPasteSubmitDelay lets Claude Code finish a bracketed paste.
var (
	rawSubmitDelay            = newSubmitDelaySetting(prodRawSubmitDelay)
	bracketedPasteSubmitDelay = newSubmitDelaySetting(prodBracketedPasteSubmitDelay)
)

// IPCRequest is the JSON structure sent by CLI commands to the TUI socket.
type IPCRequest struct {
	Action string `json:"action"`          // "send", "peek", "list", "peers_query"
	Target string `json:"target"`          // Role name (for send/peek).
	Host   string `json:"host"`            // Remote peer name (for cross-machine send). Empty = local.
	Text   string `json:"text"`            // Text to inject (for send).
	Lines  int    `json:"lines"`           // Number of lines to return (for peek, 0 = all).
	Enter  bool   `json:"enter"`           // Append Enter after text (for send).
	Prune  bool   `json:"prune,omitempty"` // reload: also remove deconfigured self-started agents.
	// PaneKey is the caller's INITECH_PANE_KEY, sent by strip, cron and watch
	// (ini-x8qm): a secret, never logged or echoed. Optional; an older window
	// ignores it.
	PaneKey  string   `json:"pane_key,omitempty"`
	FromApp  bool     `json:"from_app,omitempty"`  // keystroke: app input starts the typing pause, unlike a CLI key.
	Keys     []string `json:"keys,omitempty"`      // keystroke: the key names, in order
	Mark     string   `json:"mark,omitempty"`      // pane_text: the mark of the last answer, "" for none.
	Detail   bool     `json:"detail,omitempty"`    // list: also read each pane's footer and dialog (status --json).
	ForSec   int      `json:"for_sec,omitempty"`   // dnd on: end after this many seconds, not at turn end.
	UntilOff bool     `json:"until_off,omitempty"` // dnd on: hold through turn ends until dnd off (ini-pt3j).
	From     string   `json:"from,omitempty"`      // send: the sending agent, "@outside" (a CLI send outside any pane), or "@operator" (the companion, an app keystroke); none from an older CLI.
	Items    []string `json:"items,omitempty"`     // strip: the pane's list, in order; none clears it.
	Urgent   bool     `json:"urgent,omitempty"`    // send --urgent: super breaks do-not-disturb.
}

// String formats the request with its pane key redacted: a
// request printed or logged, in any verb, alone or in a slice, never
// carries a key. JSON encoding is unaffected.
func (r IPCRequest) String() string { return fmt.Sprintf("%+v", ipcRequestPrint(r.redacted())) }

// GoString is String for %#v.
func (r IPCRequest) GoString() string { return fmt.Sprintf("%#v", ipcRequestPrint(r.redacted())) }

// ipcRequestPrint is IPCRequest without its methods, so String does not
// call itself.
type ipcRequestPrint IPCRequest

// redacted is r with any pane key replaced by a mark.
func (r IPCRequest) redacted() IPCRequest {
	if r.PaneKey != "" {
		r.PaneKey = "[redacted]"
	}
	return r
}

// origin is who sent req, as its initech stamped it.
func (req IPCRequest) origin() sendOrigin {
	return sendOrigin{From: req.From, Urgent: req.Urgent, After: req.Action == "send_after"}
}

// IPCResponse is the JSON structure returned by the TUI socket.
type IPCResponse struct {
	Notices    []string            `json:"notices,omitempty"` // Teaching lines, printed after the normal result; never overwrite another detector.
	WindowPort *WindowPortStatus   `json:"window_port,omitempty"`
	Project    *IPCProject         `json:"project,omitempty"` // The serving process's project, on list (ini-l8s5).
	Rig        *rignumbers.Numbers `json:"rig,omitempty"`     // Window 1's cached rig numbers, on list (ini-3sl); absent before the first gather.
	Fleet      *rignumbers.Fleet   `json:"fleet,omitempty"`   // The machine ceiling's last reading, on list (ini-49q); absent before the first.
	OK         bool                `json:"ok"`
	Error      string              `json:"error,omitempty"`
	Data       string              `json:"data,omitempty"`     // Pane content for peek, pane list for list.
	Delivery   string              `json:"delivery,omitempty"` // A send's verdict (ini-69fy): a Delivery* outcome, its reason in Data.
	Removed    int                 `json:"removed,omitempty"`  // A send's count of control characters removed before typing (ini-47vy).
}

// IPCProject names the project behind a socket, so a caller that reached it
// through INITECH_SOCKET labels what it reads with that project rather than
// its own folder's (ini-l8s5). An older server sends none.
type IPCProject struct {
	Name         string `json:"name"`
	BeadsEnabled bool   `json:"beads_enabled"`
	// Root is the project's folder, where its bd database is read from
	// (ini-lg62). Omitted when unknown.
	Root string `json:"root,omitempty"`
}

// projectSnapshot is the IPCProject for a loaded project, nil without one.
func projectSnapshot(p *config.Project) *IPCProject {
	if p == nil {
		return nil
	}
	return &IPCProject{Name: p.Name, BeadsEnabled: p.Beads.IsEnabled(), Root: p.Root}
}

// ProjectSnapshot is the project this TUI serves, for the list reply.
func (t *TUI) ProjectSnapshot() *IPCProject { return projectSnapshot(t.project) }

// SocketPath returns the IPC endpoint path for a project. On Unix this is a
// domain socket inside .initech/; on Windows a port file names a loopback TCP endpoint.
func SocketPath(projectRoot, projectName string) string {
	return socketPath(projectRoot, projectName)
}

// startIPC launches the IPC server in a goroutine.
// Returns a cleanup function that closes the listener and removes the endpoint.
func (t *TUI) startIPC(sp string) (cleanup func(), err error) {
	ln, err := listenIPC(sp)
	if err != nil {
		return nil, err
	}

	t.safeGo(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			t.safeGo(func() { t.handleIPCConn(conn) })
		}
	})

	cleanup = func() {
		ln.Close()
		os.Remove(sp)
	}
	return cleanup, nil
}

func (t *TUI) handleIPCConn(conn net.Conn) {
	defer conn.Close()

	// Prevent goroutine leak from clients that connect but never send data.
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))

	scanner := NewIPCScanner(conn)
	if !scanner.Scan() {
		return
	}

	var req IPCRequest
	if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
		LogWarn("ipc", "invalid JSON from client", "err", err)
		writeIPCResponse(conn, IPCResponse{Error: "invalid JSON"})
		return
	}
	LogDebug("ipc", "request", "action", req.Action, "target", req.Target)

	dispatchIPC(t, conn, req, scanner.Bytes())
}

// ── IPCHost implementation ─────────────────────────────────────────

func (t *TUI) FindPaneView(name string) (PaneView, bool) {
	var pv PaneView
	ok := t.runOnMain(func() { pv = t.findPaneByName(name) })
	return pv, ok
}

func (t *TUI) AllPanes() ([]PaneInfo, bool) {
	panes, _, ok := t.allPanesWithViews()
	return panes, ok
}

// allPanesWithViews is AllPanes plus the pane behind each entry, taken in the
// same main-loop turn so the two cannot disagree.
func (t *TUI) allPanesWithViews() ([]PaneInfo, []PaneView, bool) {
	var panes []PaneInfo
	var views []PaneView
	ok := t.runOnMain(func() {
		panes = make([]PaneInfo, len(t.panes))
		views = make([]PaneView, len(t.panes))
		for i, p := range t.panes {
			views[i] = p
			panes[i] = PaneInfo{
				Name:         p.Name(),
				Host:         p.Host(),
				Activity:     p.Activity().String(),
				Alive:        p.IsAlive(),
				Visible:      !t.layoutState.Hidden[agentKey(p)],
				Beads:        ribbonBeads(p),
				NoBead:       noBeadOf(p),
				BeadStale:    beadStaleOf(p),
				Unattributed: unattributedOf(p),
				Busy:         paneBusy(p, time.Now()),
				ContextSoon:  contextSoon(p),
				Strip:        stripOfPane(p),
			}
			if lp, ok := p.(*Pane); ok {
				panes[i].AgentType = config.NormalizeAgentType(lp.AgentType())
				panes[i].ActivityWarning = lp.withJobWarning(lp.activityWarning(time.Now()))
				check := lp.modelCheck()
				panes[i].ModelCheck = &check
				if !lp.IsAlive() || lp.IsSuspended() {
					panes[i].Ceiling = lp.ceilingNoteText()
				}
			}
			// The latch is why mail stops moving, so it belongs where someone
			// looks when mail stops moving (ini-gbqc). Age and depth, not a
			// bare flag: the live incident was diagnosed by a human peeking at
			// a pane because status could not say a dialog had been up for
			// hours with four messages behind it.
			if lp, ok := p.(*Pane); ok {
				if age, latched := lp.latchAge(time.Now()); latched {
					panes[i].ModalLatched = true
					panes[i].ModalAgeSec = int(age.Seconds())
					panes[i].QueuedCount = lp.QueuedMessageCount()
				}
			}
			// Do-not-disturb holds mail too: its count rides beside it.
			panes[i].DND, panes[i].DNDAgeSec = dndFields(p, time.Now())
			panes[i].DNDUntil = dndUntilField(p)
			if panes[i].DNDAgeSec != nil {
				panes[i].QueuedCount = p.(*Pane).QueuedMessageCount()
			}
			if lp, ok := p.(*Pane); ok && lp.agentReader() != noAgentReader {
				panes[i].QueuedCount = lp.heldBackCount() // the ribbon's dnd (N) too
			}
			panes[i].IdleSec = idleSecOf(p, time.Now())
			if lp, ok := p.(*Pane); ok {
				asleep, awake := t.idleSleepOf(lp)
				if !asleep.IsZero() {
					panes[i].AsleepByIdlenessSince = asleep.Format(time.RFC3339)
				}
				panes[i].StaysAwake = awake
			}
		}
	})
	return panes, views, ok
}

func (t *TUI) HandleSend(conn net.Conn, req IPCRequest) {
	t.handleIPCSend(conn, req)
}

func (t *TUI) HandleExtended(conn net.Conn, req IPCRequest, rawJSON []byte) bool {
	switch req.Action {
	case "remotes_reload":
		t.handleIPCRemotesReload(conn)
	case "cron_list", "cron_add", "cron_remove":
		t.handleIPCCron(conn, req)
	case "watch_set", "watch_list", "watch_cancel", "watch_count":
		t.handleIPCWatch(conn, req)
	case "stop":
		t.handleIPCStop(conn, req)
	case "start":
		t.handleIPCStart(conn, req)
	case "send_ready":
		t.handleIPCSendReady(conn, req)
	case "restart":
		t.handleIPCRestart(conn, req)
	case "reload":
		t.handleIPCReload(conn, req)
	case "bead":
		t.handleIPCBead(conn, req)
	case "strip":
		t.handleIPCStrip(conn, req)
	case "no_bead":
		t.handleIPCNoBead(conn, req)
	case "patrol":
		t.handleIPCPatrol(conn, req)
	case "add":
		t.handleIPCAdd(conn, req)
	case "remove":
		t.handleIPCRemove(conn, req)
	case "interrupt":
		t.handleIPCInterrupt(conn, req)
	case "resume":
		t.handleIPCResume(conn, req)
	case ActionProtect, ActionProtectList:
		t.handleIPCProtect(conn, req)
	case "suspend":
		t.handleIPCSuspend(conn, req)
	case "attention":
		t.handleIPCAttention(conn, req)
	case "emit_event":
		t.handleIPCEmitEvent(conn, req)
	case "peers_query":
		t.handleIPCPeers(conn)
	case "quit":
		t.handleIPCQuit(conn)
	default:
		return false
	}
	return true
}

// maxSendTextLen is the maximum size of text accepted by the send IPC action.
// Prevents a misbehaving client from injecting megabytes of keystroke data
// that would freeze the TUI while processing rune-by-rune under sendMu.
const maxSendTextLen = 64 * 1024 // 64 KB

// IPCScanBufSize is the buffer limit for all IPC and control-stream scanners.
// Must exceed maxSendTextLen plus JSON framing overhead so that a legal
// near-limit send is tokenized successfully before the explicit size check
// runs. 256 KB gives ~4x headroom over the 64 KB text limit (ini-piyb.2).
const IPCScanBufSize = 256 * 1024

// NewIPCScanner creates a bufio.Scanner with a buffer large enough to handle
// the largest supported IPC/control message (maxSendTextLen + JSON framing).
func NewIPCScanner(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 0, IPCScanBufSize), IPCScanBufSize)
	return s
}

// NewHeldListScanner reads the one answer that can hold a whole queue: up to
// maxQueueBytes of text, of which JSON can make six bytes from one.
func NewHeldListScanner(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 0, 64*1024), 8*maxQueueBytes)
	return s
}

// handleIPCSendReady answers whether a send to the target would be delivered
// now, waiting on the same startup gate a send waits on (ini-i35w). assign
// asks this BEFORE it claims anything, so a booting agent never ends up with
// a claimed bead and no message. Only a local pane can be judged here: a
// suspended one is fine (the send queues and wakes it), and a remote target
// is applied by the window that owns it.
func (t *TUI) handleIPCSendReady(conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required"})
		return
	}
	var pv PaneView
	var notRunning error
	if !t.runOnMain(func() {
		pv = t.findPaneByName(req.Target)
		if lp, ok := pv.(*Pane); ok {
			notRunning = lp.notRunningReason()
		}
	}) {
		writeIPCResponse(conn, IPCResponse{Error: "TUI shutting down"})
		return
	}
	if pv == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q not found", req.Target)})
		return
	}
	// A stopped or exited agent is not ready, so assign claims nothing
	// (ini-2s7q).
	if notRunning != nil {
		writeIPCResponse(conn, IPCResponse{Error: notRunning.Error()})
		return
	}
	// A starting agent is ready to receive: its dispatch is held until it
	// is up (ini-krly), so assign claims and nothing is rolled back.
	writeIPCResponse(conn, IPCResponse{OK: true})
}

func (t *TUI) handleIPCSend(conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required"})
		return
	}
	if len(req.Text) > maxSendTextLen {
		writeIPCResponse(conn, IPCResponse{Error: "text too large (max 64KB)"})
		return
	}

	// Cross-machine routing: if Host is set, look up by host:agent.
	// Empty host or host matching our own peer name resolves locally.
	if req.Host != "" {
		localPeerName := ""
		if t.project != nil {
			localPeerName = t.project.PeerName
		}
		if req.Host != localPeerName {
			t.forwardSendToRemote(conn, req)
			return
		}
	}

	if req.Action == "withdraw" {
		pv, ok := t.FindPaneView(req.Target)
		if !ok || pv == nil {
			writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("agent %q not found", req.Target)})
			return
		}
		if rp, ok := pv.(*RemotePane); ok {
			t.sendViaRemote(conn, rp, req)
			return
		}
		if lp, ok := pv.(*Pane); ok {
			writeIPCResponse(conn, lp.receiptReply(req.Text, req.From))
			return
		}
		writeIPCResponse(conn, IPCResponse{Error: "target cannot withdraw mail"})
		return
	}
	// Look up the pane. The suspended-pane path needs *Pane for EnqueueMessage
	// and resumePane; the normal path uses PaneView.SendText.
	var pv PaneView
	var concretePane *Pane
	var queued, joined bool
	var wakeMessage *Message // the one queued for a suspended pane
	var queueRefused string  // the cap's refusal for a suspended pane (ini-pt3j)
	var wakeVerdict SendVerdict
	var queuedAhead int
	var notRunning error
	var preflightRefusal string
	if !t.runOnMain(func() {
		pv = t.findPaneByName(req.Target)
		if pv == nil {
			return
		}
		// A slash command that would paste is refused before the suspended
		// queue below, which would otherwise keep it and paste it on wake
		// (ini-hoy). sendText refuses it for every other path.
		if lp, ok := pv.(*Pane); ok {
			if req.origin().After && lp.agentReader() == noAgentReader {
				preflightRefusal = afterUnsupportedReason
				return
			}
			if openCodeEmpty(lp.AgentType(), req.Text, req.Enter) {
				preflightRefusal = openCodeEmptyReason
				return
			}
			if preflightRefusal = lp.slashPasteRefusal(req.Text); preflightRefusal != "" {
				return
			}
			// A body of only control characters is refused here too, before
			// the suspended queue would keep it (ini-47vy).
			if preflightRefusal = onlyControlsRefusal(req.Text); preflightRefusal != "" {
				return
			}
		}
		// A process that is gone gets nothing typed and the sender is told
		// (ini-2s7q). Read here, with the suspended check, on main.
		if lp, ok := pv.(*Pane); ok {
			if notRunning = lp.notRunningReason(); notRunning != nil {
				return
			}
		}
		if lp, ok := pv.(*Pane); ok && lp.suspended {
			concretePane = lp
			clean, _ := cleanMessage(req.Text)
			o := req.origin()
			wakeVerdict, joined = lp.queueNew(clean, req.Enter, o, func(o sendOrigin) SendVerdict {
				wakeMessage = o.Msg
				return lp.queueForWake(req.Text, req.Enter, o)
			})
			if joined {
				return // its first copy already wakes the agent
			}
			if wakeVerdict.Outcome == DeliveryNotDelivered {
				queueRefused = wakeVerdict.Reason
			} else {
				queued = true
				queuedAhead = lp.QueuedMessageCount() - 1
			}
		}
	}) {
		writeIPCResponse(conn, IPCResponse{Error: "TUI shutting down"})
		return
	}
	if pv == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q not found", req.Target)})
		return
	}
	// A bare name on another machine's or window's agent takes the host:agent
	// route (ini-69fy G7): the owner answers with its own verdict. Its
	// SendText answers nothing.
	if rp, ok := pv.(*RemotePane); ok {
		t.sendViaRemote(conn, rp, req)
		return
	}
	if preflightRefusal != "" {
		LogInfo("ipc", "SEND NOT DELIVERED", "target", req.Target, "reason", preflightRefusal)
		writeIPCResponse(conn, verdictIPCResponse(req.Target, SendVerdict{Outcome: DeliveryNotDelivered, Reason: preflightRefusal}, ""))
		return
	}
	if notRunning != nil {
		LogInfo("ipc", "SEND NOT DELIVERED", "target", req.Target, "reason", notRunning)
		writeIPCResponse(conn, IPCResponse{Error: notRunning.Error()})
		return
	}
	if queueRefused != "" {
		LogInfo("ipc", "SEND NOT DELIVERED", "target", req.Target, "reason", "queue at its limit")
		writeIPCResponse(conn, verdictIPCResponse(req.Target, SendVerdict{Outcome: DeliveryNotDelivered, Reason: queueRefused}, ""))
		return
	}
	if joined {
		writeIPCResponse(conn, verdictIPCResponse(req.Target, wakeVerdict, ""))
		return
	}
	if queued {
		// Trigger resume-on-message: respawn the agent and wait until it is
		// up; the queue then drains on its own goroutine (ini-pt3j), so the
		// reply never waits for the mail queued ahead of this message.
		if err := t.resumePaneDrain(concretePane, "incoming message", true); err != nil {
			if isAtCeiling(err) {
				// Held, not lost (ini-49q): the message is on the pane's
				// queue, and the gate's clearing wakes it and delivers.
				LogInfo("ipc", "send held at the machine ceiling", "target", req.Target)
				concretePane.noteReceiptKind(waitingFrom(wakeMessage, time.Now()), ReceiptKindCeiling, ReceiptHeld, "")
				if wakeVerdict.Outcome == DeliveryHeld {
					wakeVerdict.Reason = strings.TrimSuffix(wakeVerdict.Reason, receiptLine(wakeVerdict.Receipt)) + "; " + CeilingDeferral
					writeIPCResponse(conn, verdictIPCResponse(req.Target, wakeVerdict, ""))
				} else {
					writeIPCResponse(conn, IPCResponse{OK: true, Data: withReceipt(CeilingDeferral, wakeVerdict.Receipt), Delivery: DeliveryDeferred})
				}
				return
			}
			writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("resume failed: %v", err)})
			return
		}
		reply := resumedSendReply(req.Target, queuedAhead)
		reply.Data = withReceipt(reply.Data, wakeVerdict.Receipt)
		if wakeVerdict.Outcome == DeliveryHeld {
			reply = verdictIPCResponse(req.Target, wakeVerdict, "")
		}
		_, reply.Removed = cleanMessage(req.Text)
		writeIPCResponse(conn, reply)
		return
	}

	// A pane still booting would eat text sent into it (ini-i35w), so the
	// send is HELD until it is ready (ini-krly): a receipt, the held line,
	// exit 0, and nothing written until the startup gate opens.
	if lp, ok := pv.(*Pane); ok && lp.startingNow(time.Now()) {
		clean, _ := cleanMessage(req.Text)
		o := req.origin()
		v, _ := lp.queueNew(clean, req.Enter, o, func(o sendOrigin) SendVerdict {
			return lp.holdWhileStarting(req.Text, req.Enter, o)
		})
		writeIPCResponse(conn, verdictIPCResponse(req.Target, v, ""))
		return
	}

	// Age and depth travel with the deferral (ini-gbqc): "deferred" alone
	// cannot tell a sender a dialog opened a second ago from one that has held
	// their mail for hours, and the second is the case worth acting on. The
	// live report was hours of silent deferral, diagnosed only by a human
	// peeking at the pane.
	var latchAge time.Duration
	var queuedDepth int
	if lp, ok := pv.(*Pane); ok {
		t.runOnMain(func() {
			latchAge, _ = lp.latchAge(time.Now())
			queuedDepth = lp.QueuedMessageCount()
		})
	}

	// Normal path: deliver via PaneView.SendText (works for local and remote).
	//
	// The efficiency rig's delivery probe (ini-pqdy.4): a send carrying an
	// IQPERF token is stamped as accepted, armed BEFORE the write so its echo
	// cannot race ahead, and stamped again once written. Local panes only.
	marker := perfMarkerToken(req.Text)
	if lp, ok := pv.(*Pane); ok && marker != "" {
		LogInfo("perf", "marker accepted", "pane", req.Target, "marker", marker)
		lp.armPerfMarker(marker)
	}
	// The reply waits for the verdict and carries it (ini-69fy): the send
	// path decides it as it delivers, so a deferral is the send path's own
	// (ini-7txh), not a guess made before it ran. A PaneView that is neither
	// kind answers what it can: nothing checked.
	verdict := SendVerdict{Outcome: DeliveryUnchecked, Reason: uncheckedVerdictReason}
	if lp, ok := pv.(*Pane); ok {
		verdict = lp.SendTextVerdictFrom(req.Text, req.Enter, t.checkedOrigin(conn, req))
	} else {
		pv.SendText(req.Text, req.Enter)
	}
	resp := verdictIPCResponse(req.Target, verdict, deferredMsg(req.Target, latchAge, queuedDepth))
	if verdict.Outcome == DeliveryNotDelivered {
		LogInfo("ipc", "SEND NOT DELIVERED", "target", req.Target, "reason", verdict.Reason)
		writeIPCResponse(conn, resp)
		return
	}
	if verdict.Outcome == DeliveryDeferred || verdict.Outcome == DeliveryHeld {
		writeIPCResponse(conn, resp)
		return
	}

	// Log the send event (no toast, too frequent).
	preview := req.Text
	if len(preview) > 60 {
		preview = preview[:57] + "..."
	}
	t.runOnMain(func() {
		t.logEvent(AgentEvent{
			Type:   EventMessageSent,
			Pane:   req.Target,
			Detail: "Message sent to " + req.Target + ": " + preview,
		})
	})
	err := writeIPCResponse(conn, resp)
	if lp, ok := pv.(*Pane); ok && err == nil {
		clean, _ := cleanMessage(req.Text)
		lp.noteAnswered(req.From, clean)
	}
}

// CeilingDeferral is the deferred reply to a send held at the machine
// ceiling (ini-49q); the sender prints it after "deferred to <agent> — ".
const CeilingDeferral = machine.Deferred

// resumedSendReply answers a send that woke a suspended agent and delivered
// its queue.
func resumedSendReply(agent string, ahead int) IPCResponse {
	return IPCResponse{OK: true, Delivery: DeliveryHeld, Data: fmt.Sprintf(
		"queued for %s, woken: delivered in order now that it is up (%d ahead)", agent, ahead)}
}

// injectText sends text into a pane's PTY. Two modes based on the pane's
// noBracketedPaste config:
//
// Bracketed paste (default, for Claude Code): wraps text in ESC[200~/ESC[201~
// markers and writes directly to the PTY. Claude Code's parser handles this
// natively, collapsing large pastes (>800 chars) to references.
//
// Raw PTY write (noBracketedPaste=true, for OpenCode and generic agents):
// writes the message body directly to the PTY. For OpenCode, protect tabs
// and newlines in a message with paste markers and check the submit.
//
// Codex uses typeAgentMessage: bracketed paste, visible echo, separate Enter.
// Replayed operator keys use the pane input writer instead. Codex can
// accept text plus Enter at idle but read the same burst after a send
// as a paste ending in a newline.
//
// Safe to call from any goroutine.
//
// It returns the send's verdict (ini-69fy), each one decided where the path
// already decides it: nothing about when anything is written or pressed
// depends on the return.
func sendPaneTextLocked(pane *Pane, text string, enter bool) SendVerdict {
	if !pane.hasPTY() {
		// Never silent (ini-2s7q): the IPC handler refuses a stopped or
		// exited agent before reaching here, so a send arriving here was
		// routed past that check and its text goes nowhere.
		LogWarn("inject", "send dropped: pane has no PTY", "pane", pane.Name(), "text", logSnippet(text))
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: noPTYVerdictReason}
	}

	// NOTHING IN A MESSAGE TYPES KEYS (ini-47vy). Every message is typed
	// from here, so the body is cleaned here, before the paste opens: an
	// ESC[201~ inside it would end the paste and the rest would arrive as
	// keystrokes. sendText cleaned already and this removes nothing more; a
	// queue filled without sendText (the suspended path in handleIPCSend) is
	// cleaned only here. Both of this function's callers are fed by paths
	// that refuse a body of only control characters first (the census holds
	// the callers to those two).
	text, _ = cleanMessage(text)
	if pane.agentReader() != noAgentReader {
		return pane.agentSendLocked(text, enter)
	}

	// Modal guard (ini-7txh): never paste a body or fire a submit into an open
	// Claude Code modal (AskUserQuestion / permission prompt). An option picker
	// swallows the pasted body and reads the submit key as "confirm the
	// highlighted option" — auto-answering a destructive default the operator
	// never saw. Defer the message to the queue instead; readLoop re-delivers it
	// once the modal closes. This guards EVERY send caller (IPC) and is
	// reached after sendMu is held, so the check races minimally with
	// the paste it gates. The resume/modal-drain paths only inject when the modal
	// is gone, so they pass straight through; if a modal reopens mid-drain the
	// message is safely re-enqueued rather than lost.
	if paneHasModal(pane) {
		// A drain re-delivering mail it already holds (ini-1898): back to the
		// front with its original time, quietly. The "deferred" line below is
		// logged once per message, when it is first held.
		if m, ok := pane.takeRedelivery(); ok {
			pane.requeueFront(m)
			LogDebug("inject", "held message still held: dialog open", "pane", pane.Name(),
				"held_for", time.Since(m.Since).Round(time.Second))
			return SendVerdict{Outcome: DeliveryDeferred, Receipt: m.Receipt}
		}
		refusal, receipt := pane.enqueueHeldReceipt(text, enter, sendAgainWhenDialog)
		if refusal != "" {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: refusal}
		}
		preview := text
		if len(preview) > 60 {
			preview = preview[:57] + "..."
		}
		// INFO, not Debug (ini-9gvn): the live incident left ZERO trace in a
		// 7.8MB fleet log because this was the only record and it was below the
		// default level. A message the fleet is holding is not debug detail.
		LogInfo("inject", "deferred: modal open", "pane", pane.Name(), "enter", enter,
			"queued", pane.QueuedMessageCount())
		pane.reportEvent(AgentEvent{
			Type:   EventMessageSent,
			Pane:   pane.Name(),
			Detail: "deferred (modal open): " + preview,
		})
		return SendVerdict{Outcome: DeliveryDeferred, Receipt: receipt}
	}

	// A pane with a stuck write takes nothing until that write returns, or the
	// bytes of this send could interleave with it (ini-7rd).
	if pane.inputWedged() {
		return holdForStuckInput(pane, text, enter)
	}

	// TOO SHORT TO CONFIRM (ini-w6kr): below shortPaneRows Claude Code 2.1.326
	// draws no row of a scrolled box, so a message taller than one box row
	// could only be left typed and unsent. It is refused before anything is
	// typed; one that fits a box row types as today.
	openCode := pane.AgentType() == config.AgentTypeOpenCode && enter
	claudeSubmit := !openCode && !pane.noBracketedPaste && enter
	if claudeSubmit {
		if refusal := shortPaneRefusal(pane.Name(), text, pane); refusal != "" {
			LogInfo("inject", "send refused: pane too short to confirm a long message", "pane", pane.Name(), "reason", refusal)
			from := pane.beingSent(text, enter).From
			pane.mu.Lock()
			waited := pane.sendWaited
			pane.mu.Unlock()
			// A caller waiting on the verdict tells the sender (exit 1); a
			// send nobody waits on (held or queued mail drained later)
			// tells its sender here, once, through the not-delivered line.
			if !waited {
				pane.emitSubmitReportTo(undeliveredSubmitPrefix, "before typing ("+refusal+")", from,
					"not delivered: "+refusal)
			}
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: refusal}
		}
	}

	// One text at a time: this one waits while initech still goes on with one
	// it typed before. A text that was left is passed like a person's draft.
	pane.tendBoxTextLocked()
	if v, held := pane.holdBehindBox(text, enter); held {
		return v
	}
	if b := pane.boxText; b != nil {
		defer func() { b.passed = time.Now() }()
	}
	pane.untakenText = ""

	rawBody := pane.noBracketedPaste && !(openCode && strings.ContainsAny(text, "\n\t"))
	mode := "bracketed"
	if rawBody {
		mode = "raw"
	}
	LogDebug("inject", "send start", "pane", pane.Name(), "agent_type", pane.AgentType(), "mode", mode, "bytes", len(text), "enter", enter)
	// Hold before the edit snapshot. A key queued during this paste
	// invalidates a later repaint only once the key reaches the pane.
	defer pane.holdOperatorInput()()
	var before agentFrame
	var keys uint64
	if openCode {
		if openCodeEmpty(pane.AgentType(), text, enter) {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: openCodeEmptyReason}
		}
		keys = pane.operatorKeys.Load()
		before, _ = pane.openCodeFrameUntil(time.Now().Add(submitConfirmWindow))
		if pane.isClosing() {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: noPTYVerdictReason}
		}
		if before.dialog || (before.box && !before.free()) {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: "OpenCode has a draft or dialog open, nothing was typed"}
		}
	}
	var paste *pendingSubmit
	var draft string
	if claudeSubmit {
		paste = newPendingSubmit(text, mode, "")
		paste.keysBeforePaste.Store(pane.operatorKeys.Load())
		rows := emuRowsBlocking(pane.emu)
		cols, _ := pane.emuSize()
		paste.hadDraft = submitHasDraft(rows, cols)
		if paste.hadDraft {
			draft, _, _ = composerTailFromRows(rows)
		}
	}
	// Stash any partially typed input before injecting so that the incoming
	// message doesn't corrupt text the user was composing (ini-gd0). Codex/raw
	// panes skip this because they inject directly to the PTY instead of through
	// the emulator keystroke path.
	//
	// ONLY WHEN WE ARE GOING TO SUBMIT (ini-a9d8). Claude restores stashed
	// text after a SUBMIT, so stashing on a send that never submits strands
	// what the operator typed: paste into a viewer window routes through here
	// with enter=false, and an operator who had typed "review this: " before
	// pasting would lose it. Today they lose the paste; inheriting the stash
	// unconditionally would have made the fix worse than the bug for them.
	// Safe by construction: no caller passed enter=false before a9d8, so this
	// condition changes no existing behaviour.
	//
	// ONLY INTO A TERMINAL IN RAW MODE (ini-933): read at this moment, see
	// stash_mode.go. In cooked mode the byte is XOFF and freezes the pane.
	if paste != nil && pane.stashKeyAllowed() {
		paste.stashedDraft = draft
		pane.emu.SendKey(uv.KeyPressEvent(uv.Key{Code: 's', Mod: uv.ModCtrl}))
		time.Sleep(75 * time.Millisecond)
	}

	// Belt baseline (ini-zjhg), sampled AFTER the stash because the stash is
	// itself a composer edit. hasComposer false means no prompt glyph anywhere
	// on screen -- a plain shell, a booting agent, a pane whose UI we do not
	// model -- and the belt stands down for those rather than blocking their
	// submits. That is a stated choice, not an oversight: every Claude dialog
	// this guards against is an option picker and therefore HAS a glyph, so a
	// glyph-free screen is not the dangerous state.
	//
	// This check covers Claude's bracketed paste. OpenCode verifies its
	// own echo in submitOpenCode. A generic raw send has no reader.
	var tailBefore string
	var hasComposer bool
	if paste != nil {
		rows := emuRowsBlocking(pane.emu)
		tailBefore, _, hasComposer = composerTailFromRows(rows)
		cols, _ := pane.emuSize()
		paste.hadDraft = paste.hadDraft || !hasComposer || submitHasDraft(rows, cols)
		paste.screenBefore = rows
		shape, _ := submitFrameRows(rows)
		pane.mu.Lock()
		starting := time.Since(pane.startedAt) < startupGateWindow
		pane.mu.Unlock()
		// While Claude starts, the rest of its history can still follow.
		paste.boxOnly = !hasComposer || shape != wholeBox && (starting || paste.wordsOn(rows))
	}

	var wrote childWrite
	if rawBody {
		// Direct PTY write for text bytes, but route Enter through the emulator.
		// The raw text path avoids the emulator's key-to-byte translation for the
		// message body, which Codex can misinterpret. For the final submit key we
		// deliberately use the emulator path so Enter encoding stays aligned with
		// the PTY/terminal mode the emulator is already managing.
		wrote = pane.writeBody([]byte(text), mode)
	} else {
		// Bracketed paste: ESC[200~ + text + ESC[201~ directly to PTY.
		wrote = pane.writeBody(bracketedBody(text), mode)
	}
	if wrote == childPartial && paste != nil && !pane.isClosing() {
		// The rest cannot be recalled: it goes in when Claude reads again, and
		// the text then stands in the box.
		LogWarn("inject", "pane stopped reading while the message was written", "pane", pane.Name(), "bytes", len(text))
		return pane.keepClaudeText(paste)
	}
	if wrote != childWritten {
		return endStuckSend(pane, text, enter, wrote)
	}
	// The delivery probe's "written" stamp (ini-pqdy.4) belongs HERE, at the
	// body's PTY write, not after SendText returns: SendText goes on to wait
	// before the submit, and the child echoes the body as soon as it lands.
	notePerfMarkerWritten(pane, text)

	// The whole body is in the child's terminal, so it is never resent. A close
	// that came meanwhile ends the send before its waits, with no Enter.
	if pane.isClosing() {
		return endStuckSend(pane, text, enter, childPartial)
	}

	if !enter {
		LogInfo("inject", "typed, no submit requested", "pane", pane.Name(), "mode", mode, "bytes", len(text))
		return SendVerdict{Outcome: DeliveryDelivered}
	}

	// NEVER-SUBMIT BELT (ini-zjhg), layer 2 of two. Layer 1 (the modal guard
	// above) decided this pane had no dialog; if it was wrong, the body has just
	// been swallowed by a picker and the submit key below would ANSWER it. So
	// the submit is conditional on positive evidence that the body reached a
	// composer, which is evidence layer 1 never consults.
	//
	// The constraint this must not violate: a CORRECT drain still delivers a
	// complete, actionable message. Text sitting unsubmitted in a composer is
	// delayed delivery, not delivery. That is why the belt is a positive check
	// on our own echo rather than a blanket withholding of the terminator --
	// in the normal case it passes and the submit goes out unchanged.
	if hasComposer {
		accepted, lastTail := composerAcceptedBody(pane, tailBefore, paste)
		if !accepted {
			return withholdSubmit(pane, paste, tailBefore, lastTail)
		}
		paste.echoed = true
	}

	if openCode || pane.noBracketedPaste {
		// Keep the raw path's paste delay for readers that group a fast
		// Enter with the preceding text. Codex uses the agent path above.
		time.Sleep(rawSubmitDelay.Get())
		if openCode {
			return pane.submitOpenCode(text, before, keys)
		}
		LogInfo("inject", "submit sent, unconfirmed", "pane", pane.Name(), "mode", mode, "why", "no composer check for this agent type")
		sendSubmitKey(pane.emu, pane.submitKey)
		pane.awaitEncodedInput() // No confirmation wait to put Enter ahead of released bytes.
		return SendVerdict{Outcome: DeliveryUnchecked, Reason: uncheckedVerdictReason}
	}

	// Bracketed paste mode: wait for Claude Code's paste completion
	// (100ms PASTE_COMPLETION_TIMEOUT_MS) plus async rendering time. The
	// sighting looks for our body in the box during this wait, on its own
	// goroutine; it is joined only after the Enter, so it cannot move or gate
	// it (ini-pkin).
	sampled := newPendingSubmit(text, mode, "") // its own: the sampler writes into it
	sampled.boxOnly = paste.boxOnly
	sighting := startPreEnterSighting(pane, sampled)
	time.Sleep(bracketedPasteSubmitDelay.Get())
	// An edit during the paste delay invalidates the earlier echo.
	if hasComposer && !paste.provesSubmit(pane, emuRowsBlocking(pane.emu), true) {
		sighting.wait()
		last, _ := composerTail(pane)
		return withholdSubmit(pane, paste, tailBefore, last)
	}
	LogDebug("inject", "submit", "pane", pane.Name(), "mode", mode, "method", "emulator", "delay_ms", bracketedPasteSubmitDelay.Get().Milliseconds())
	sendSubmitKey(pane.emu, pane.submitKey)
	paste.seenInBox, paste.census = sighting.wait()
	return confirmAndRetrySubmit(pane, paste)
}

// submitConfirmWindow is how long the send path watches the composer after
// the Enter for OUR body to leave it (ini-nma5). Claude clears a taken
// submit within a frame or two; the window is generous for a loaded host.
// Two windows (the Enter, then one resend) keep a second miss surfaced
// within ~2s (AC 2). A variable so tests can shorten it.
var submitConfirmWindow = 1000 * time.Millisecond

// submitSampleMidpoint, when set, runs inside each confirmation sample, with
// the pane being sampled, between the ❯-row read and the box read. Nil in
// production. Tests set it (setSampleMidpoint) to land a repaint exactly
// there, the tear the stable-sample check exists for, which timing alone
// produces only by luck. It is atomic because a test swaps it while a send
// another test left running may still be sampling its own pane.
var submitSampleMidpoint atomic.Pointer[func(*Pane)]

// submitOutcome is what confirmSubmit saw.
type submitOutcome int

const (
	submitTaken submitOutcome = iota
	submitNotTaken
	submitUnknown
)

// confirmSubmit watches the composer after the Enter and logs ONE Info
// outcome line, so how often a submit is lost becomes readable from the
// operator's own log. It reports the outcome: taken, not taken (our body is
// provably still in the composer), or unknown.
//
// TAKEN IS A TRANSITION (ini-k3g2): our body must first be SEEN in the box,
// then a later sample must show a composer that no longer holds it.
// Confirming on a sample that could not prove our text was ever there counted
// a box that never held it as a delivery: measured on a 52-agent fleet, 253
// of 1,613 sends confirmed at 0 ms and the retry almost never ran.
//
// THE SIGHTING MAY COME BEFORE THE ENTER (ini-pkin). ps.seenInBox carries a
// sighting from the wait before the Enter (startPreEnterSighting), so the
// first stable sample after it that shows a composer without our body
// completes the transition, possibly at 0 ms. Without it, a busy agent lost
// its one post-Enter sample of our text to a torn frame and Claude had
// cleared the box by the next: measured, 325 of 1,413 sends ended unknown
// and every one checked had been delivered.
//
// OUR BODY, NOT ANY TEXT: after a submit, Claude restores the operator's
// stashed draft into the composer, so "the composer has content" is not
// evidence the Enter was lost. The pre-Enter acceptance check (the box
// changed) is not consulted: it is not a sighting of our text.
func confirmSubmit(pane *Pane, ps *pendingSubmit, sentAt time.Time) submitOutcome {
	outcome, _ := watchSubmit(pane, ps, sentAt)
	return outcome
}

// watchSubmit is confirmSubmit with the reason an UNKNOWN outcome gives the
// operator.
func watchSubmit(pane *Pane, ps *pendingSubmit, sentAt time.Time) (submitOutcome, string) {
	deadline := sentAt.Add(submitConfirmWindow)
	seen, sawComposer := ps.seenInBox, false
	var tail, mismatch string
	var found, held bool
	// The screen the last sample before the Enter read, for the second proof
	// (ini-1yp5): our body above the prompt counts only where it was not
	// already there.
	beforeRows := ps.lastRows
	var emptyBefore []string // the last stable sample that met that proof
	for {
		sTail, sFound, sHeld, stable := submitSample(pane, ps)
		ps.census.after++
		ps.census.count(sHeld, stable)
		if stable && !seen && sFound && sTail == "" && !time.Now().Before(sentAt.Add(submitRestoreWindow)) &&
			bodyShownAbove(ps.lastRows, ps) && beforeRows != nil && !bodyShownAbove(beforeRows, ps) {
			// SUBMITTED WITHOUT A SIGHTING (ini-1yp5): our text was never seen
			// in the box (a stale or mid-redraw screen before the Enter, after
			// a resume or a resize), but two equal samples after the restore
			// window show an empty composer with our body above it, where the
			// screen before the Enter did not have it. Measured: both live
			// UNKNOWN captures were this shape, and both were delivered.
			if emptyBefore != nil && slices.Equal(emptyBefore, ps.lastRows) {
				cols, rows := pane.emuSize()
				LogInfo("inject", "submitted: composer empty, our body above the prompt", "pane", pane.Name(), "mode", ps.mode,
					"ms", time.Since(sentAt).Milliseconds(), "text", ps.preview,
					"cols", cols, "rows", rows, "claude_code", pane.ClaudeCodeVersion())
				return submitTaken, ""
			}
			emptyBefore = append([]string(nil), ps.lastRows...)
		} else if stable {
			emptyBefore = nil
		}
		if stable {
			tail, found, held = sTail, sFound, sHeld
			if found {
				sawComposer, ps.census.boxAfter = true, &sTail
			}
			if !held && found && mismatch == "" {
				mismatch = placeholderMismatch(tail, ps)
			}
			if held {
				seen = true
			} else if seen && found {
				// The body has gone, but a clear frame can precede
				// restoration. Keep held keys behind the draft even then.
				if ps.stashedDraft != "" && tail != ps.stashedDraft {
					pane.awaitDraftRestore(ps.stashedDraft, sentAt)
				}
				cols, rows := pane.emuSize()
				LogInfo("inject", "submitted: composer cleared", "pane", pane.Name(), "mode", ps.mode,
					"ms", time.Since(sentAt).Milliseconds(), "text", ps.preview,
					"composer", composerSnapshot(pane), "cols", cols, "rows", rows, "claude_code", pane.ClaudeCodeVersion())
				return submitTaken, ""
			}
		}
		if time.Now().After(deadline) {
			if held {
				cols, rows := pane.emuSize()
				LogInfo("inject", "SUBMIT NOT TAKEN: composer still holds our text", "pane", pane.Name(),
					"mode", ps.mode, "waited_ms", time.Since(sentAt).Milliseconds(), "text", ps.preview,
					"composer", composerSnapshot(pane), "cols", cols, "rows", rows, "claude_code", pane.ClaudeCodeVersion())
				return submitNotTaken, ""
			}
			why := unconfirmedReason(mismatch, sawComposer, seen, ps.census)
			// The rows the last sample read, kept beside the log (ini-xl9), with
			// the emulator's size: what made an UNKNOWN is read from them. No
			// read of its own: the sample already took them.
			cols, rows := pane.emuSize()
			capture := writeInjectCapture(pane.Name(), cols, rows, ps.lastRows)
			LogInfo("inject", "submit outcome UNKNOWN: could not confirm", "pane", pane.Name(),
				"mode", ps.mode, "reason", why, "waited_ms", time.Since(sentAt).Milliseconds(),
				"text", ps.preview, "composer", composerSnapshot(pane),
				"samples_before", ps.census.before, "samples_after", ps.census.after,
				"torn", ps.census.torn, "stable", ps.census.stable, "sighted", ps.census.sighted,
				"cols", cols, "rows", rows, "claude_code", pane.ClaudeCodeVersion(), "capture", capture)
			return submitUnknown, why
		}
		time.Sleep(composerEchoPoll)
	}
}

// submitRestoreWindow is how long after the Enter the second proof waits for
// Claude to restore a stashed draft into the box, so an empty composer read
// before the restore is not taken as the box having cleared.
var submitRestoreWindow = 200 * time.Millisecond

// awaitDraftRestore uses only the time left in the existing restore window
// after this Enter. A missing restore cannot cause a retry or pin the keys.
func (p *Pane) awaitDraftRestore(draft string, sentAt time.Time) {
	for {
		left := time.Until(sentAt.Add(submitRestoreWindow))
		if left <= 0 {
			return
		}
		select {
		case <-p.closingC():
			return
		case <-time.After(min(left, composerEchoPoll)):
		}
		if rows, ok := tryScreenRows(p); ok {
			if tail, _, found := composerTailFromRows(rows); found && tail == draft {
				return
			}
		}
	}
}

// bodyShownAbove reports whether the first and last lines of our body show
// above the box's prompt row (the transcript, or the queued line, which Claude
// prints above the box) on rows. Space-stripped, so a line wrapped at any
// width still matches. A body too short to prove itself (minProvenRunes)
// never matches: a short word would match anything.
func bodyShownAbove(rows []string, ps *pendingSubmit) bool {
	if len(ps.bodyLines) == 0 {
		return false
	}
	first, last := stripSpace(ps.bodyLines[0]), stripSpace(ps.bodyLines[len(ps.bodyLines)-1])
	if utf8.RuneCountInString(first+last) < minProvenRunes {
		return false
	}
	top, _ := composerSpan(rows)
	if top <= 0 {
		return false
	}
	above := stripSpace(strings.Join(rows[:top], ""))
	return strings.Contains(above, first) && strings.Contains(above, last)
}

// submitSample reads the box once: the composer tail, whether a composer was
// found, whether it shows OUR body (submitSighted), and whether the frame was
// stable.
//
// ONE FRAME PER SAMPLE. The reads below each copy the screen row by row, and a
// repaint landing between them assembles a sample from two frames: the ❯ row
// from before, the box from after. Measured in a fake 1 run in 5 confirmed
// "taken" from such a tear while the screen was changing to one with no
// composer at all. A sample counts only when the composer rows read the same,
// at the same place, before and after it; otherwise it is skipped, neither
// seen nor gone.
//
// THE COMPOSER ROWS, NOT THE SCREEN (ini-s1kd). The sample's evidence lives
// in the box (composerSpan), and a tear that matters changes the box. A busy
// agent repaints its answer, spinner and status rows between any two reads,
// and comparing the whole screen tore every sample of a streaming pane, before
// the Enter as well as after: measured, 95 of 100 "could not confirm" in one
// loaded morning read "our text was never seen in the box", and not one of
// the 305 sends that morning was found still in a box.
//
// A DIALOG IS NOT A COMPOSER (ini-pkin). A picker's ❯ row reads like one, and
// once a sighting is carried from before the Enter, "a composer without our
// body" confirms. A dialog that opened during the wait takes the Enter while
// our body sits under it, unsent; that must never read as the box clearing.
func submitSample(pane *Pane, ps *pendingSubmit) (tail string, found, held, stable bool) {
	before := emuRowsBlocking(pane.emu)
	ps.lastRows = before // what an UNKNOWN's capture shows: the rows this sample read (ini-xl9)
	tail, found = composerTail(pane)
	found = found && !paneHasModal(pane)
	if h := submitSampleMidpoint.Load(); h != nil {
		(*h)(pane)
	}
	held = submitSighted(pane, tail, found, ps)
	if held && ps.boxOnly {
		shape, _ := submitFrameRows(before)
		held = shape == wholeBox // else it can be an old turn that reads as a prompt
	}
	return tail, found, held, sameComposerSpan(before, emuRowsBlocking(pane.emu))
}

// sameComposerSpan reports whether two reads of the screen show the same
// composer rows at the same place. A box that moved counts as changed: the
// sample's inner reads index rows, and a moved box may have read rows of two
// frames.
func sameComposerSpan(a, b []string) bool {
	topA, spanA := composerSpan(a)
	topB, spanB := composerSpan(b)
	return topA == topB && slices.Equal(spanA, spanB)
}

// composerSpan is where a sample's evidence sits on a screen: the prompt row
// composerTailFromRows finds, through the first rule below it (Claude's bottom
// border), or through the last row when none follows; or, when the prompt row
// has scrolled off, the rows above the last rule up to the rule before it. top
// is the first row's index, -1 when the screen has neither.
//
// One rule test for both, ruleBoundedRegion's (isRegionRule), not the
// full-width isComposerRule: a pane narrower than its 40 runes draws a shorter
// border, and a span that ran past it would take in the status row and tear
// on its repaints. Scanning down from the prompt row, only our own body can
// sit above the border; a dash line in it ends the span early, and the prompt
// row, which changes whenever the box clears, is always in it.
func composerSpan(rows []string) (top int, span []string) {
	if _, row, found := composerTailFromRows(rows); found {
		end := len(rows)
		for r := row + 1; r < len(rows); r++ {
			if isRegionRule(rows[r]) {
				end = r + 1
				break
			}
		}
		return row, rows[row:end]
	}
	bottom := -1
	for r := len(rows) - 1; r >= 0; r-- {
		if isRegionRule(rows[r]) {
			bottom = r
			break
		}
	}
	if bottom <= 0 {
		return -1, nil
	}
	top = 0
	for r := bottom - 1; r >= 0; r-- {
		if isRegionRule(rows[r]) {
			top = r + 1
			break
		}
	}
	return top, rows[top : bottom+1]
}

// isRegionRule is ruleBoundedRegion's rule test: ten or more box-drawing
// dashes and nothing else.
func isRegionRule(s string) bool {
	t := strings.TrimSpace(s)
	return utf8.RuneCountInString(t) >= 10 && strings.Trim(t, "\u2500") == ""
}

// submitCensus counts what one send's samples saw (ini-s1kd), for the
// UNKNOWN line. Reporting only: it decides nothing.
type submitCensus struct {
	before, after int // samples taken before and after the Enter
	torn          int // samples whose composer rows changed while they were read
	stable        int // samples whose composer rows held still
	sighted       int // stable samples that showed our text
	// The first line of the box in the last stable sample that showed one,
	// before the Enter and after it (ini-dmi).
	boxBefore, boxAfter *string
}

// count records one sample's verdict.
func (c *submitCensus) count(held, stable bool) {
	if !stable {
		c.torn++
		return
	}
	c.stable++
	if held {
		c.sighted++
	}
}

// preEnterSighting looks for OUR body in the box during the wait before the
// Enter (ini-pkin). The body sits there untouched for the whole wait, which
// is the one time a busy agent reliably shows it: after the Enter Claude
// clears it within about one sample.
type preEnterSighting struct {
	stop   chan struct{}
	done   chan struct{}
	seen   bool         // written by the sampler before done closes
	census submitCensus // likewise; read only after wait
}

// startPreEnterSighting samples the box every composerEchoPoll until one
// stable sample holds our body, with exactly the evidence the watch after the
// Enter uses (submitSample). A box that merely changed is not a sighting.
func startPreEnterSighting(pane *Pane, ps *pendingSubmit) *preEnterSighting {
	s := &preEnterSighting{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		for {
			tail, found, held, stable := submitSample(pane, ps)
			if stable && found {
				s.census.boxBefore = &tail
			}
			s.census.before++
			s.census.count(held, stable)
			if held && stable {
				s.seen = true
				return
			}
			select {
			case <-s.stop:
				return
			case <-time.After(composerEchoPoll):
			}
		}
	}()
	return s
}

// wait stops the sampler and reports whether it saw our body. Called after
// the Enter is written, so the Enter never waits on a screen read.
//
// It returns the sighting and the sampler's census. A sampler that overstays
// the window is still writing its census, so then neither is read: no
// sighting and an empty census (ini-hkxn: reading it raced the sampler).
func (s *preEnterSighting) wait() (bool, submitCensus) {
	close(s.stop)
	// The sampler ends on stop; its screen reads are bounded (screen_read.go).
	// The sender waits for it no longer than one confirm window, and a sampler
	// that overstays exits on its own.
	select {
	case <-s.done:
	case <-time.After(submitConfirmWindow):
		LogWarn("inject", "pre-Enter sampler did not stop within its window", "window", submitConfirmWindow)
		return false, submitCensus{}
	}
	return s.seen, s.census
}

// submitSighted reports whether this sample positively shows OUR body in the
// box: its own text (in the composer block, or in the rule-bounded region when
// the ❯ row has scrolled off), the short-body whole match, or Claude's
// collapsed placeholder with our exact line count.
func submitSighted(p *Pane, tail string, found bool, ps *pendingSubmit) bool {
	return (found && submitStillHeld(p, tail, ps)) || bodyTextVisible(p, ps) || boxRunIsOurs(p, ps)
}

// placeholderMismatch describes a collapsed placeholder in the box that is
// not ours by its count, or "" when the tail holds none.
func placeholderMismatch(tail string, ps *pendingSubmit) string {
	m := collapsedPaste.FindStringSubmatch(tail)
	if m == nil {
		return ""
	}
	if m[1] == "" {
		if ps.pasteCount == 0 {
			return "the box showed a collapsed one-line paste; ours is short enough to show in full"
		}
		return "the box showed a collapsed one-line paste; ours would read +" + strconv.Itoa(ps.pasteCount) + " lines"
	}
	return "the box showed a collapsed paste of +" + m[1] + " lines; ours would read +" +
		strconv.Itoa(ps.pasteCount) + ", a line count that does not match"
}

// unconfirmedReason says, for the operator, why a submit could not be
// confirmed either way. mismatch is the first placeholder of another count
// seen during the window: Claude may have taken it and cleared the box by the
// end, and it is still the explanation.
//
// NEVER SEEN NAMES ITS EVIDENCE (ini-dmi): the samples taken, and the first
// line of the box in the last sample before the Enter and the last after it,
// bounded like the log's. A false "never seen" is then read for its cause
// from the sender's own screen: the one that found this bug showed
// "[Pasted text #1]" before the Enter, a placeholder of ours nothing read.
func unconfirmedReason(mismatch string, sawComposer, seen bool, c submitCensus) string {
	switch {
	case seen:
		return "our text left the box but no composer was visible afterwards"
	case mismatch != "":
		return mismatch
	case !sawComposer:
		return "no composer visible"
	}
	return "our text was never seen in the box: " + strconv.Itoa(c.before+c.after) +
		" samples; the box before the Enter showed " + boxLine(c.boxBefore) + ", after it " + boxLine(c.boxAfter)
}

// boxLine is the first line of a box for the operator: quoted and bounded,
// or what stood in for it.
func boxLine(tail *string) string {
	switch {
	case tail == nil:
		return "no box"
	case *tail == "":
		return "an empty box"
	}
	return strconv.Quote(logSnippet(*tail))
}

// confirmAndRetrySubmit watches the Enter land; if the composer provably
// still holds OUR body it resends Enter ONCE (ini-nma5 AC 2). An unknown
// outcome presses nothing here: a blind Enter could answer a dialog. Whatever
// this second does not settle goes on in the record (keepClaudeText), which
// owns every later Enter and tells the sender only if it fails.
func confirmAndRetrySubmit(pane *Pane, ps *pendingSubmit) SendVerdict {
	taken := func() SendVerdict { return SendVerdict{Outcome: DeliveryDelivered, Reason: leftInBoxNote(pane)} }
	ps.enters, ps.enteredAt = 1, time.Now()
	switch outcome, why := watchSubmit(pane, ps, time.Now()); outcome {
	case submitTaken:
		return taken()
	case submitUnknown:
		ps.unsure = why
		return pane.keepClaudeText(ps)
	}
	ps.echoed, ps.seenInBox = true, true // it was read in the box after the Enter
	// A COMMAND CAN OPEN A MENU. An agent that has drawn nothing may not have
	// read the first Enter yet, and a second one behind it would choose from that
	// menu. So it is watched for the same second, and no key goes out.
	if strings.HasPrefix(ps.text, "/") && !pane.drewSince(ps.enteredAt) {
		outcome, why := watchSubmit(pane, ps, time.Now())
		if outcome == submitTaken {
			return taken()
		}
		if outcome == submitUnknown || !pane.drewSince(ps.enteredAt) {
			ps.unsure = cmp.Or(why, "nothing drawn since Enter on a command")
			return pane.keepClaudeText(ps)
		}
	}
	// NEVER INTO A DIALOG (ini-ytxc): the verdict above rests on a sample up to
	// one poll old, and a permission prompt that opened since would take this
	// Enter and select its highlighted option. Checked at the moment of
	// pressing; under a dialog the text waits in the record.
	if paneHasModal(pane) {
		LogInfo("inject", "submit retry withheld: dialog open", "pane", pane.Name(), "mode", ps.mode, "text", ps.preview)
		ps.unsure = "a dialog was open at the second Enter"
		return pane.keepClaudeText(ps)
	}
	LogInfo("inject", "submit retry: Enter not taken, resending once", "pane", pane.Name(), "mode", ps.mode, "text", ps.preview)
	notTaken := "Enter not taken twice"
	switch pane.secondClaudeEnter(ps) {
	case enterPressed:
		ps.enters, ps.enteredAt = 2, time.Now()
	case enterStale:
		notTaken = "the screen moved until the second Enter was due no more"
	default:
		ps.unsure = "a key or a dialog came before the second Enter"
		return pane.keepClaudeText(ps)
	}
	outcome, why := watchSubmit(pane, ps, time.Now())
	switch outcome {
	case submitTaken:
		return taken()
	case submitNotTaken:
		why = notTaken
	}
	ps.unsure = why
	return pane.keepClaudeText(ps)
}

// secondClaudeEnter presses the send's second Enter on the very screen that
// still shows our text. When the screen moves before the key it looks again, for
// one window; then the record goes on with the text.
func (p *Pane) secondClaudeEnter(ps *pendingSubmit) enterResult {
	for until := time.Now().Add(submitConfirmWindow); ; time.Sleep(composerEchoPoll) {
		f := agentFrame{writes: p.writes.Load()} // before the read: a later write makes it stale
		_, found, held, stable := submitSample(p, ps)
		if stable && held {
			if r := p.pressClaudeEnter(f, ps.keysBeforePaste.Load()); r != enterStale {
				return r
			}
		}
		if stable && found && !held || !time.Now().Before(until) {
			return enterStale // it left the box, or the screen never held still
		}
	}
}

// submitStillHeld reports whether the composer still shows our body after an
// Enter. The belt's proof, plus a short-body form: under minProvenRunes the
// rune proof can never fire, so a short message is held when its whole
// whitespace-stripped body is in the composer block.
func submitStillHeld(p *Pane, tail string, ps *pendingSubmit) bool {
	if composerHoldsOurBody(p, tail, ps) {
		return true
	}
	body := stripSpace(strings.Join(ps.bodyLines, ""))
	if body == "" || len([]rune(body)) >= minProvenRunes {
		return false
	}
	rows, ok := composerBlock(p)
	return ok && strings.Contains(stripSpace(strings.Join(rows, "")), body)
}

// bodyTextVisible reports whether OUR body's own text is in the composer
// block: the rune proof, or for a body under the proof floor the whole-body
// match. Not the collapsed placeholder. Authorizing Enter needs the stricter whole-box check.
func bodyTextVisible(p *Pane, ps *pendingSubmit) bool {
	rows, ok := composerRegion(p)
	if !ok {
		return false
	}
	// Rune proof only. No short-body form: unlike submitStillHeld, a wrong
	// yes here presses Enter, and a short body is text the operator could
	// have typed.
	return provenRunes(rows, ps.bodyLines) >= minProvenRunes
}

// boxRunIsOurs reports whether everything the composer box shows is a run of
// OUR body (ini-lvxw). Claude Code 2.1.310 caps the box at a few rows and
// scrolls a long message inside it, keeping the end in view: in a narrow pane
// the box starts mid-message, the start of our text is never on screen, and
// provenRunes, which proves a body line only when the whole line is visible,
// proves nothing. Here the box's whole visible text, the rows between its
// two rules with the prompt glyph dropped, must appear contiguously in our
// space-stripped body, and be at least minProvenRunes long. Any text in the
// box that is not ours, and an empty box, prove nothing. Never under a
// dialog, like the rule-bounded read it uses. VERDICT ONLY: submitSighted
// reads it, so it decides taken or held after an Enter and the sighting
// before it; nothing that decides whether to press Enter reads it.
//
// A BOX THAT RUNS OFF THE BOTTOM EDGE (ini-jpal). In a short pane (a cell of
// a full grid, about 10 rows) the box's bottom rule and the footer fall below
// the pane's last row, so there is no second rule; the box is then the rows
// from its top rule to the last row (openBottomBox), read by the same rule.
// Measured: 20 of 20 long sends read "never seen" in a 10-row pane, all of
// them landed.
//
// THE BOX IS READ ONE WAY AT EVERY WIDTH (ini-cnp): composerBoxRows first. A named
// session draws its name into the box's top border ("──── pa ─"), and a
// reader that knew only plain dash borders took the rows above the box in
// with it, so the run was never ours. Measured: in a 32-column named pane
// both 300-character sends read "never seen", both landed.
func boxRunIsOurs(p *Pane, ps *pendingSubmit) bool {
	if paneHasModal(p) {
		return false
	}
	screen := emuRowsBlocking(p.emu)
	// A scrolled box (Claude Code 2.1.326) first, cut off by the bottom edge
	// on a short pane or not (ini-w6kr): its rows are the middle and end of
	// a long message, exactly the run this proof reads.
	rows, ok := scrolledBoxRows(screen)
	if !ok {
		rows, ok = composerBoxRows(screen)
	}
	if !ok {
		rows, ok = openBottomBox(screen)
	}
	if !ok {
		rows, ok = ruleBoundedRegion(screen)
	}
	if !ok {
		return false
	}
	run := strings.TrimPrefix(stripSpace(strings.Join(rows, "")), "\u276f")
	if len([]rune(run)) < minProvenRunes {
		return false
	}
	return strings.Contains(stripSpace(strings.Join(ps.bodyLines, "")), run)
}

// composerBoxRows is the input box's own rows, trimmed, read from the frame
// the footer and the dialog guard share (lowestComposerFrame: any pane width,
// a plain or a labelled top border) (ini-cnp). boxRunIsOurs falls back from
// it, in order, to a box whose bottom border is off the screen
// (openBottomBox) and, for a prompt row scrolled off the top, the rows
// between the last two plain rules (ruleBoundedRegion). The text is compared
// space-stripped, so where the composer wrapped a line does not matter.
func composerBoxRows(screen []string) ([]string, bool) {
	top, bottom, ok := lowestComposerFrame(screen)
	if !ok {
		return nil, false
	}
	var box []string
	for _, r := range screen[top+1 : bottom] {
		box = append(box, strings.TrimSpace(r))
	}
	return box, true
}

// isBoxBorder is a box border the open-bottom read accepts: a plain rule
// (isRegionRule), or a top border carrying a session name, ten or more
// dashes then " <name> ─".
func isBoxBorder(s string) bool {
	if isRegionRule(s) {
		return true
	}
	m := labelledRule.FindStringSubmatch(strings.TrimSpace(s))
	return m != nil && utf8.RuneCountInString(m[1]) >= 10
}

// openBottomBox returns a box whose bottom rule is off the screen: the rows
// after the last border on screen, through the last row, when the first of
// them is the prompt row. A box whose bottom rule is on screen has
// the footer, not a prompt row, after its last rule, so it is not one.
func openBottomBox(rows []string) ([]string, bool) {
	last := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if isBoxBorder(rows[i]) {
			last = i
			break
		}
	}
	if last < 0 || last+1 >= len(rows) || !strings.HasPrefix(strings.TrimSpace(rows[last+1]), "\u276f") {
		return nil, false
	}
	var box []string
	for _, r := range rows[last+1:] {
		box = append(box, strings.TrimSpace(r))
	}
	return box, true
}

// composerRegion is the composer block, or -- when Claude's ❯ row has
// scrolled off the top of a short pane under a long wrapped body -- the rows
// above Claude's bottom rule (ini-cg8y). Measured: in a 10-row pane a
// one-paragraph message wrapped to six rows pushed the ❯ row off screen, the
// finder saw no composer, and the belt withheld a body sitting in plain
// view. Used ONLY for positive evidence that our own text is there; the
// tail comparison still needs the ❯ row. Never while a dialog is up: a
// dialog quoting our text above a rule must not read as our composer.
func composerRegion(p *Pane) ([]string, bool) {
	if rows, ok := composerBlock(p); ok {
		return rows, true
	}
	if paneHasModal(p) {
		return nil, false
	}
	return ruleBoundedRegion(emuRowsBlocking(p.emu))
}

// ruleBoundedRegion returns the rows between the last full-width rule on
// screen (Claude's composer bottom border) and the rule before it, or the
// top of the screen when that one has scrolled off.
func ruleBoundedRegion(rows []string) ([]string, bool) {
	isRule := func(s string) bool {
		t := strings.TrimSpace(s)
		return utf8.RuneCountInString(t) >= 10 && strings.Trim(t, "\u2500") == ""
	}
	bottom := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if isRule(rows[i]) {
			bottom = i
			break
		}
	}
	if bottom <= 0 {
		return nil, false
	}
	top := 0
	for i := bottom - 1; i >= 0; i-- {
		if isRule(rows[i]) {
			top = i + 1
			break
		}
	}
	var region []string
	for _, r := range rows[top:bottom] {
		region = append(region, strings.TrimSpace(r))
	}
	return region, len(region) > 0
}

// composerSnapshot is the composer block for a log line, bounded.
func composerSnapshot(p *Pane) string {
	rows, ok := composerBlock(p)
	if !ok {
		return "(no composer)"
	}
	return logSnippet(strings.Join(rows, " | "))
}

// logSnippet bounds composer text written to the log to the preview's
// length (60), so a log line never carries more of a message than the
// preview field already does (ini-cg8y).
func logSnippet(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 60 {
		return string(r[:57]) + "..."
	}
	return s
}

func (t *TUI) injectText(pane *Pane, m QueuedMessage) SendVerdict {
	pane.mu.Lock()
	pane.lastMessageReceived = time.Now()
	pane.mu.Unlock()
	waitForCodexReadyIfNeeded(pane)
	defer pane.waitTypingHold()()
	pane.sendMu.Lock()
	defer pane.sendMu.Unlock()
	defer pane.setSending(m.Message)() // a re-hold keeps the sender and receipt (ini-8rkg, ini-yjcy)
	return sendPaneTextLocked(pane, m.Text, m.Enter)
}

// waitForCodexReadyIfNeeded polls for the Codex/OpenCode ready prompt
// BEFORE acquiring sendMu. This prevents the up-to-10s poll from blocking
// concurrent sends on other goroutines that share the same pane mutex.
func waitForCodexReadyIfNeeded(pane *Pane) {
	if pane.agentReader() != noAgentReader {
		return
	}
	if !pane.hasPTY() {
		return
	}
	if config.IsCodexLikeAgentType(pane.AgentType()) {
		ready := pane.waitForCodexReady(codexReadyTimeout)
		LogDebug("inject", "ready wait", "pane", pane.Name(), "ready", ready)
	}
}

// promptHasContent checks if the last ❯ prompt line has non-whitespace content.
// Used as a lightweight retry signal: if content remains after Enter, it was
// likely swallowed during paste processing.
func promptHasContent(p *Pane) bool {
	tail, found := composerTail(p)
	return found && tail != ""
}

// composerTail returns the text after the pane's lowest prompt glyph, and
// whether such a glyph exists at all.
//
// MEASURED CAVEAT, and it is the reason the never-submit belt is a DELTA on
// this value rather than a test of it (ini-zjhg, real Claude 2.1.232): a glyph
// on screen does not mean a composer. Claude's option pickers use the same \u276f as
// their SELECTION CURSOR, so an open trust prompt returns tail
// "1. Yes, I trust this folder" -- non-empty, and promptHasContent answers true
// with no composer anywhere on screen. Anything that reads this as "the app is
// accepting typed input" is reading a dialog as a prompt.
//
// What DOES discriminate, from the same capture: whether the tail CHANGES when
// we write a body. Composer, small body: "" -> "zjhg-small-body". Composer,
// 2KB body: "" -> "[Pasted text #1 +39 lines]" (Claude collapses large pastes,
// so matching the body text itself would false-negative exactly the big
// messages agents send). Open dialog: unchanged, and nothing on screen moved --
// the picker swallowed the paste silently.
func composerTail(p *Pane) (string, bool) {
	text, _, found := composerTailAt(p)
	return text, found
}

// composerTailAt is composerTail plus the row the prompt was found on, which
// the block reader needs and the tail readers do not.
func composerTailAt(p *Pane) (string, int, bool) {
	// emuRows copies each row under a lock, so a torn read here cannot flip
	// the submit decision (ini-wizq). This BLOCKS on the emulator; the main
	// loop uses composerTailFromRows over a tryScreenRows snapshot instead.
	return composerTailFromRows(emuRowsBlocking(p.emu))
}

// composerTailFromRows is composerTailAt over an already-read screen.
//
// CLAUDE'S ❯ WINS when the screen has one (ini-cg8y). Claude draws hint rows
// BELOW its composer with the › glyph -- "› stashed" whenever its stash
// holds something -- and a lowest-glyph-of-any-kind rule read that hint as
// the composer. Measured: once a withheld body was stashed, every later send
// compared "stashed" to "stashed", was withheld, and the agent received
// nothing. › and > stay as fallbacks for screens with no ❯ at all (Codex's
// own prompt is ›).
func composerTailFromRows(rows []string) (string, int, bool) {
	for tier, glyphs := range [][]string{{"\u276f"}, {"\u203a", ">"}} {
		// THE SCROLLED BOX (ini-hkxn) comes after ❯ and before the › and >
		// fallbacks: Claude Code 2.1.326 draws a text taller than the box
		// with no ❯ at all, under a "↑ N more" rule, and its first row stands
		// where 2.1.325's ❯ row stood. Before the fallbacks, so a ">" in the
		// text is never taken for a prompt.
		if tier == 1 {
			if row, ok := scrolledBoxFirstRow(rows); ok {
				return strings.TrimSpace(rows[row]), row, true
			}
		}
		for row := len(rows) - 1; row >= 0; row-- {
			text := rows[row]
			for _, prompt := range glyphs {
				if idx := strings.LastIndex(text, prompt); idx >= 0 {
					return strings.TrimSpace(text[idx+len(prompt):]), row, true
				}
			}
		}
	}
	return "", 0, false
}

// composerEchoWindow bounds how long the belt waits for the body to appear in
// the composer before concluding it was swallowed. Measured body-to-composer
// latency was under one poll interval on real Claude; the window is generous
// against a slow render because the cost of being wrong is asymmetric -- too
// short withholds a legitimate submit (delayed delivery), too long only delays
// the submit of a message that was going to be submitted anyway.
var composerEchoWindow = 1500 * time.Millisecond

// beltEchoWindow is composerEchoWindow stretched by the main loop's lag
// (ini-cg8y): the window was measured on a light loop, and a loop missing
// dozens of ticks a minute delivers the echo late. One extra window per 30
// missed ticks in the last minute, capped at 3x.
func beltEchoWindow() time.Duration {
	missed := loopMissedLastMinute.Load()
	scale := 1 + float64(missed)/30
	if scale > 3 {
		scale = 3
	}
	return time.Duration(float64(composerEchoWindow) * scale)
}

// composerEchoPoll is the belt's sampling interval within that window.
const composerEchoPoll = 50 * time.Millisecond

// composerAcceptedBody reports whether the body we just wrote visibly landed in
// a composer -- the never-submit belt of ini-zjhg.
//
// It deliberately asks a question the modal guard never asks. The guard asks
// "is a dialog present?", from the application's declaration and from the
// screen; this asks "did MY OWN text land somewhere that accepts text?". The
// two fail under different conditions, which is the entire point of having
// both: a dialog that is open but scrolled out defeats the screen term of the
// guard and is caught here, because a picker swallows the paste and the
// composer never changes. Neither layer can see the other's failure.
//
// A false answer here costs a stray unsubmitted line. A false answer the other
// way costs an operator's question answered by a machine.
func composerAcceptedBody(p *Pane, before string, ps *pendingSubmit) (accepted bool, lastTail string) {
	ps.tailAtWithhold = before
	deadline := time.Now().Add(beltEchoWindow())
	lastTail = "(no composer)"
	for {
		rows := emuRowsBlocking(p.emu)
		after, _, found := composerTailFromRows(rows)
		if found {
			lastTail = after
		}
		shape, input := submitFrameRows(rows)
		if (shape != partialBox || !time.Now().Before(deadline)) && ps.provesSubmit(p, rows, true) {
			ps.echoRows = input
			return true, lastTail
		}
		if time.Now().After(deadline) {
			return false, lastTail
		}
		time.Sleep(composerEchoPoll)
	}
}

// withholdSubmit is the end of a send whose text the belt could not prove to be
// in the box: no Enter goes out. The text goes on in the record, which presses
// the key once the box provably holds it (ini-vpwg).
func withholdSubmit(pane *Pane, ps *pendingSubmit, tailBefore, lastPolled string) SendVerdict {
	tail, found := composerTail(pane)
	receipt := pane.beingSent(ps.text, true).Receipt

	// INFO, not Debug (ini-vpwg, applying the rule ini-9gvn already bought).
	// The comment twenty lines up in this file states it for the modal-guard
	// path: a message the fleet is holding is not debug detail, because the
	// live 9gvn incident left ZERO trace in a 7.8MB fleet log when its only
	// record sat below the default level. THIS path holds a message in a worse
	// way than that one -- the body is already in the composer and nothing
	// re-delivers it -- and it was logging at Debug.
	// body_in_block records a sighting. A mixed draft can contain the
	// message, so this alone never authorizes Enter.
	// The screen as the belt read it (ini-hkxn): a WITHHELD is where a new
	// Claude Code screen shows first, so it is kept like an UNKNOWN's.
	cols, rows := pane.emuSize()
	screen := emuRowsBlocking(pane.emu)
	capture := writeWithheldCapture(pane.Name(), cols, rows, screen)
	LogInfo("inject", "submit WITHHELD: composer ownership not proven", "pane", pane.Name(), "mode", ps.mode, "receipt", receipt,
		"cols", cols, "rows", rows, "capture", capture,
		"tail_before", logSnippet(tailBefore), "last_polled", logSnippet(lastPolled),
		"composer", composerSnapshot(pane), "body_in_block", found && submitStillHeld(pane, tail, ps),
		"echo_window_ms", beltEchoWindow().Milliseconds(), "loop_missed_last_min", loopMissedLastMinute.Load())
	EmitEvent(pane.eventCh, AgentEvent{
		Type:   EventMessageSent,
		Pane:   pane.Name(),
		Detail: withheldVerdictReason + receiptLine(receipt) + ": " + ps.preview,
	})
	return pane.keepClaudeText(ps)
}

// bracketedBody wraps text in the bracketed-paste markers.
func bracketedBody(text string) []byte {
	buf := make([]byte, 0, len(text)+12)
	buf = append(buf, "\x1b[200~"...)
	buf = append(buf, text...)
	return append(buf, "\x1b[201~"...)
}

// writeBody hands a send's body to the writer and waits for it, bounded.
func (p *Pane) writeBody(body []byte, mode string) childWrite {
	wrote, err := p.writeInputWait(body)
	LogDebug("inject", "body written", "pane", p.Name(), "mode", mode, "bytes", len(body), "outcome", int(wrote), "err", err)
	return wrote
}

// holdForStuckInput keeps a message none of which reached the child, for
// redelivery once the pane reads again. A message a drain is redelivering goes
// back to the front with its original time, as it does for a dialog.
func holdForStuckInput(pane *Pane, text string, enter bool) SendVerdict {
	if m, ok := pane.takeRedelivery(); ok {
		pane.requeueFront(m)
		return SendVerdict{Outcome: DeliveryDeferred, Reason: StuckInputDeferral, Receipt: m.Receipt}
	}
	refusal, receipt := pane.enqueueHeldReceipt(text, enter, sendAgainWhenReading)
	if refusal != "" {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: refusal}
	}
	LogInfo("inject", "deferred: pane is not reading its input", "pane", pane.Name(), "enter", enter,
		"queued", pane.QueuedMessageCount())
	return SendVerdict{Outcome: DeliveryDeferred, Reason: StuckInputDeferral, Receipt: receipt}
}

// endStuckSend ends a send whose body did not finish. The rule (ini-7rd): a
// body none of which reached the writer is held; once any of it did, a blocked
// write can still land later, so it is never resent, and the sender is told so.
func endStuckSend(pane *Pane, text string, enter bool, wrote childWrite) SendVerdict {
	if wrote == childNotReached {
		return holdForStuckInput(pane, text, enter)
	}
	LogWarn("inject", "message not resent: pane stopped reading while it was written",
		"pane", pane.Name(), "bytes", len(text))
	pane.takeRedelivery() // Not put back, and it ends a drain: the pane is stuck.
	return SendVerdict{Outcome: DeliveryUnconfirmed, Reason: stoppedReadingVerdictReason}
}

func (t *TUI) handleIPCPatrol(conn net.Conn, req IPCRequest) {
	lines := req.Lines
	if lines <= 0 {
		lines = 20
	}
	type patrolEntry struct {
		Name     string    `json:"name"`
		Activity string    `json:"activity"`
		Bead     string    `json:"bead,omitempty"`
		Alive    bool      `json:"alive"`
		Visible  bool      `json:"visible"`
		Content  string    `json:"content"`
		Busy     *PaneBusy `json:"busy,omitempty"`
		// DNDAgeSec is how long the agent has been in do-not-disturb.
		DNDAgeSec *int   `json:"dnd_age_sec,omitempty"`
		DNDUntil  string `json:"dnd_until,omitempty"` // how the hold ends (ini-pt3j)
		// BeadStale: Bead is the last one bd gave; bd did not answer since.
		BeadStale bool `json:"bead_stale,omitempty"`
		// Unattributed: fifteen minutes of work with no bead (ini-wra.3).
		Unattributed bool `json:"unattributed,omitempty"`
		// ContextSoon: the context figure while at or above ContextFlagAt.
		ContextSoon *int `json:"context_soon,omitempty"`
	}
	var result []patrolEntry
	t.runOnMain(func() {
		result = make([]patrolEntry, len(t.panes))
		for i, p := range t.panes {
			result[i] = patrolEntry{
				Name:     p.Name(),
				Activity: p.Activity().String(),
				Bead:     p.BeadID(),
				Alive:    p.IsAlive(),
				Visible:  !t.layoutState.Hidden[agentKey(p)],
				Content:  peekContent(p, lines),
				Busy:     paneBusy(p, time.Now()),
			}
			result[i].BeadStale = beadStaleOf(p)
			result[i].Unattributed = unattributedOf(p)
			result[i].ContextSoon = contextSoon(p)
			_, result[i].DNDAgeSec = dndFields(p, time.Now())
			result[i].DNDUntil = dndUntilField(p)
		}
	})
	data, _ := json.Marshal(result)
	writeIPCResponse(conn, IPCResponse{OK: true, Data: string(data)})
}

// peekContent extracts the last N lines of terminal content from a pane's
// emulator. Returns the content as a string with newline-separated lines.
// If lines <= 0, returns all non-blank content.
func peekContent(p PaneView, lines int) string {
	// Reached from the main loop (:peek, patrol under runOnMain), so it may
	// not wait on the pane (ini-psjt): a pane whose lock stays held for
	// peekTryBudget reports that instead of content. Callers on a goroutine
	// that MAY wait use peekReadBlocking.
	var r peekRead
	if !withEmulator(p.Emulator(), peekTryBudget, func(e *vt.Emulator) { r = readHistory(e, lines) }) {
		return peekUnreadable + "\n"
	}
	return r.text
}

// peekNotice says why a peek returned fewer lines than asked, for stderr
// (ini-jpal, condition from ini-ctrw): a full-screen program is read as its
// screen only; otherwise the pane's whole output is shorter than asked, and
// the line names how much history a pane keeps. "" when the reply holds what
// was asked, nothing was asked (0), or nothing could be read.
func peekNotice(r peekRead, lines int) string {
	if r.found >= lines || r.rows == 0 {
		return ""
	}
	if r.alt {
		return fmt.Sprintf("pane is %d rows; peek reads the screen only", r.rows)
	}
	return fmt.Sprintf("peek returned %d of %d lines: all the pane keeps (up to %d lines of history)", r.found, lines, r.kept)
}

// peekLastLines trims trailing blanks and keeps the last N rows -- the one
// formatting both peek forms share, so their output cannot diverge.
func peekLastLines(allLines []string, lines int) string {
	for i := range allLines {
		allLines[i] = strings.TrimRight(allLines[i], " ")
	}
	// Strip trailing blank lines.
	contentEnd := len(allLines)
	for contentEnd > 0 && allLines[contentEnd-1] == "" {
		contentEnd--
	}
	allLines = allLines[:contentEnd]

	// Return last N lines.
	if lines > 0 && lines < len(allLines) {
		allLines = allLines[len(allLines)-lines:]
	}

	var buf strings.Builder
	for _, line := range allLines {
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
	return buf.String()
}

func (t *TUI) handleIPCBead(conn net.Conn, req IPCRequest) {
	// One log line per call, refusals included, so a triage can tell from
	// initech.log whether a ribbon write (a clear above all) arrived.
	reply := func(resp IPCResponse) {
		result := "ok"
		if !resp.OK {
			result = "refused: " + resp.Error
		}
		LogInfo("ipc", "bead action", "target", req.Target, "beads", beadsForLog(req.Text), "result", result)
		writeIPCResponse(conn, resp)
	}
	if req.Target == "" {
		reply(IPCResponse{Error: "target is required (set INITECH_AGENT or use --agent)"})
		return
	}
	// Validate bead text before touching TUI state. Tab is allowed as the
	// id\ttitle delimiter; other control characters are rejected.
	if len(req.Text) > 256 {
		reply(IPCResponse{Error: "bead text too long (max 256 chars)"})
		return
	}
	for _, ch := range req.Text {
		if ch != '\t' && (ch < 0x20 || ch == 0x7F) {
			reply(IPCResponse{Error: "bead text contains control characters"})
			return
		}
	}
	var pv PaneView
	if !t.runOnMain(func() { pv = t.findPaneByName(req.Target) }) {
		reply(IPCResponse{Error: "TUI shutting down"})
		return
	}
	if pv == nil {
		reply(IPCResponse{Error: fmt.Sprintf("pane %q not found", req.Target)})
		return
	}
	if !pv.IsAlive() {
		// SUSPENDED IS NOT DEAD (ini-g7fl): the old message said "restart it",
		// which fights resume-on-message -- a restart discards the queue and
		// the suspension bookkeeping. Name the state and the designed remedy.
		if pv.IsSuspended() {
			reply(IPCResponse{Error: fmt.Sprintf(
				"pane %q is suspended; it resumes on message (initech send %s ...) and the bead can be set then",
				req.Target, req.Target)})
			return
		}
		// A dead pane's process has exited; silently "succeeding" here would
		// mean the bead display update is lost the moment the pane is
		// restarted (NewPane starts with no bead state), indistinguishable
		// from the request never having been sent (ini-cs7).
		reply(IPCResponse{Error: fmt.Sprintf("pane %q is not alive (agent process has exited); restart it before setting its bead", req.Target)})
		return
	}
	// Parse bead text. Supports:
	// - "id\ttitle" (tab-delimited: ID with title)
	// - "id1,id2,id3" (comma-separated: multiple IDs, no titles)
	// - "id" (plain: single ID, no title)
	// - "" (clear)
	// The tab comes first: everything after it is the title, display only, so
	// a comma in a title never splits it into ids (ini-5qf). Only ids are
	// stored; anything else is refused and nothing changes.
	text := req.Text
	if text == "" {
		pv.SetBead("", "")
		reply(IPCResponse{OK: true})
		return
	}
	idPart, title := text, ""
	if idx := strings.IndexByte(text, '\t'); idx >= 0 {
		idPart, title = text[:idx], text[idx+1:]
	}
	ids := strings.Split(idPart, ",")
	for i := range ids {
		ids[i] = strings.TrimSpace(ids[i])
		if !IsBeadID(ids[i]) {
			reply(IPCResponse{Error: fmt.Sprintf("not a bead id: %q", ids[i])})
			return
		}
	}
	if len(ids) > 1 {
		pv.SetBeads(ids)
	} else {
		pv.SetBead(ids[0], title)
	}
	reply(IPCResponse{OK: true})
}

// beadsForLog renders a bead action's text for the log: "clear" for none,
// the ids without the title otherwise, cut short if long.
func beadsForLog(text string) string {
	if text == "" {
		return "clear"
	}
	if i := strings.IndexByte(text, '\t'); i >= 0 {
		text = text[:i]
	}
	if r := []rune(text); len(r) > 80 {
		text = string(r[:80]) + "..."
	}
	return text
}

// noBeadPane is a pane that can show the no-bead marker.
type noBeadPane interface {
	SetNoBeadWork(words string)
	NoBeadWork() string
}

// noBeadOf returns pv's no-bead marker words, or "" for a pane without one.
func noBeadOf(pv PaneView) string {
	if nb, ok := pv.(noBeadPane); ok {
		return nb.NoBeadWork()
	}
	return ""
}

// handleIPCNoBead marks a pane as working without a bead (initech assign
// with -m and no bead): its ribbon shows "no bead" and the words in Text
// until the next bead registration or clear. A separate action, not a form
// of "bead", so an older TUI answers "unknown action" and leaves the ribbon
// as it was instead of reading the words as a bead. Text is checked and the
// pane state refused exactly as the bead action does.
func (t *TUI) handleIPCNoBead(conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required"})
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeIPCResponse(conn, IPCResponse{Error: "no_bead needs the work's first words"})
		return
	}
	if len(req.Text) > 256 {
		writeIPCResponse(conn, IPCResponse{Error: "no_bead text too long (max 256 chars)"})
		return
	}
	for _, ch := range req.Text {
		if ch < 0x20 || ch == 0x7F {
			writeIPCResponse(conn, IPCResponse{Error: "no_bead text contains control characters"})
			return
		}
	}
	var pv PaneView
	if !t.runOnMain(func() { pv = t.findPaneByName(req.Target) }) {
		writeIPCResponse(conn, IPCResponse{Error: "TUI shutting down"})
		return
	}
	if pv == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q not found", req.Target)})
		return
	}
	if !pv.IsAlive() {
		if pv.IsSuspended() {
			writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf(
				"pane %q is suspended; it resumes on message (initech send %s ...) and the bead can be set then",
				req.Target, req.Target)})
			return
		}
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q is not alive (agent process has exited); restart it before setting its bead", req.Target)})
		return
	}
	nb, ok := pv.(noBeadPane)
	if !ok {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q cannot show a no-bead marker", req.Target)})
		return
	}
	nb.SetNoBeadWork(req.Text)
	writeIPCResponse(conn, IPCResponse{OK: true})
}

func (t *TUI) findPane(name string) *Pane {
	for _, p := range t.panes {
		if p.Name() == name {
			if lp, ok := p.(*Pane); ok {
				return lp
			}
		}
	}
	return nil
}

func (t *TUI) handleIPCQuit(conn net.Conn) {
	writeIPCResponse(conn, IPCResponse{OK: true})
	t.quitOnce.Do(func() { close(t.quitCh) })
}

// ipcAction is a closure dispatched to the TUI main event loop for safe
// access to unsynchronised TUI state (primarily t.panes). IPC goroutines
// must not read or write t.panes directly; all such access goes through
// runOnMain to serialise with the render loop.
type ipcAction struct {
	fn   func()
	done chan struct{}
}

// currentGoroutineID returns the ID of the calling goroutine, parsed from the
// "goroutine N [state]:" header runtime.Stack always writes first. Go does
// not expose goroutine IDs as a supported API; this is the standard, if
// inelegant, way to answer "is this the goroutine I think it is" without
// threading a token through every runOnMain call site (present and future).
// Used only by runOnMain's reentrancy check below, never on a per-frame or
// per-byte hot path, so the cost of parsing a short stack trace is immaterial.
func currentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	b := bytes.TrimPrefix(buf[:n], []byte("goroutine "))
	if i := bytes.IndexByte(b, ' '); i >= 0 {
		b = b[:i]
	}
	id, _ := strconv.ParseUint(string(b), 10, 64)
	return id
}

// runOnMain dispatches fn to the TUI main event loop and blocks until it
// executes. Returns false if the TUI is shutting down (quitCh was closed).
// When ipcCh is nil (test contexts without a running event loop) fn is
// executed directly on the calling goroutine.
//
// Reentrancy guard (ini-jesh): if the CALLER is already the TUI's own main
// goroutine — a command-bar handler like cmdAdd running inline as part of
// Run()'s own synchronous key handling, rather than an IPC connection or
// background goroutine — enqueueing onto ipcCh would deadlock forever: the
// only goroutine that ever drains ipcCh is this one, and it would be
// blocked waiting on itself. fn is executed directly in that case, which is
// exactly what the main loop would have done had the op reached its select
// statement, just without the pointless (and here, fatal) channel round trip.
// mainGoroutineID is captured once at TUI construction, before any other
// goroutine starts, so this comparison needs no additional synchronization.
// Tests that never set mainGoroutineID (the zero value) are unaffected —
// this guard cannot fire for them, so they exercise the same channel-based
// path they always have.
//
// Two-phase select: first, race the send against quit; second, race the
// completion signal against quit. This ensures quitCh always wins even when
// ipcCh has buffer space.
func (t *TUI) runOnMain(fn func()) bool {
	if t.ipcCh == nil {
		LogInfo("runOnMain", "ipcCh is nil, executing directly on caller goroutine")
		fn()
		return true
	}
	if t.mainGoroutineID != 0 && currentGoroutineID() == t.mainGoroutineID {
		LogInfo("runOnMain", "already on main goroutine, executing directly")
		fn()
		return true
	}
	op := ipcAction{fn: fn, done: make(chan struct{})}
	LogInfo("runOnMain", "queued op", "pending", len(t.ipcCh), "cap", cap(t.ipcCh))
	select {
	case t.ipcCh <- op:
		LogInfo("runOnMain", "op sent, waiting for execution")
		select {
		case <-op.done:
			LogInfo("runOnMain", "op executed")
			return true
		case <-t.quitCh:
			LogInfo("runOnMain", "quit while waiting")
			return false
		}
	case <-t.quitCh:
		LogInfo("runOnMain", "quit while sending")
		return false
	}
}

// forwardSendToRemote routes a send request to a remote peer by finding the
// RemotePane with matching Host() and calling SendText. The RemotePane's
// SendText sends the command over the yamux control stream to the daemon.
//
// The reply is the peer's (ini-58m8): OK only once the other machine accepted
// the send, otherwise "not delivered" with the peer's error or the transport
// failure. It used to answer OK before anyone had replied.
func (t *TUI) forwardSendToRemote(conn net.Conn, req IPCRequest) {
	rp, errResp := t.findRemoteTarget(req)
	if rp == nil {
		writeIPCResponse(conn, errResp)
		return
	}
	t.sendViaRemote(conn, rp, req)
}

// sendViaRemote sends to an agent another initech owns and answers with that
// owner's verdict (ini-69fy). A peer that answers OK with no verdict answers
// before its verdict, as initech did before ini-69fy: could not confirm,
// never delivered. Its deferral still reads as one (ini-ei8l).
func (t *TUI) sendViaRemote(conn net.Conn, rp *RemotePane, req IPCRequest) {
	name := rp.Host() + ":" + rp.Name()
	action := req.Action
	if action == "" {
		action = "send"
	}
	resp, err := rp.Request(ControlCmd{Action: action, Text: req.Text, Enter: req.Enter, From: req.From, Urgent: req.Urgent})
	if reason := peerFailure(resp, err); reason != "" {
		writeIPCResponse(conn, IPCResponse{Error: sendFailureLine(name, reason), Delivery: resp.Delivery, Data: resp.Error})
		return
	}
	switch {
	case resp.Delivery != "":
		writeIPCResponse(conn, IPCResponse{OK: true, Delivery: resp.Delivery, Data: resp.Data, Removed: resp.Removed})
	case strings.Contains(resp.Data, "deferred"):
		writeIPCResponse(conn, IPCResponse{OK: true, Delivery: DeliveryDeferred, Data: resp.Data})
	default:
		writeIPCResponse(conn, IPCResponse{OK: true, Delivery: DeliveryUnconfirmed, Data: fmt.Sprintf(olderPeerVerdictFormat, rp.Host())})
	}
}

// forwardInterruptToRemote sends interrupt host:agent to the peer as an
// interrupt control command (ini-58m8), never as a send: the peer writes
// Escape, or Ctrl+C for "hard", to its own agent. A peer that does not know
// the action answers "unknown action", which is returned as the error.
func (t *TUI) forwardInterruptToRemote(conn net.Conn, req IPCRequest) {
	rp, errResp := t.findRemoteTarget(req)
	if rp == nil {
		writeIPCResponse(conn, errResp)
		return
	}
	resp, err := rp.Request(ControlCmd{Action: "interrupt", Text: req.Text})
	if reason := peerFailure(resp, err); reason != "" {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("not interrupted (%s:%s): %s", req.Host, req.Target, reason)})
		return
	}
	writeIPCResponse(conn, IPCResponse{OK: true})
}

// findRemoteTarget resolves host:agent to that peer's RemotePane, matching
// host AND name. A missing one yields the error reply naming both.
func (t *TUI) findRemoteTarget(req IPCRequest) (*RemotePane, IPCResponse) {
	var target *RemotePane
	t.runOnMain(func() {
		for _, p := range t.panes {
			if rp, ok := p.(*RemotePane); ok && rp.Host() == req.Host && rp.Name() == req.Target {
				target = rp
				return
			}
		}
	})
	if target == nil {
		return nil, IPCResponse{Error: fmt.Sprintf("agent %q not found on peer %q. Run 'initech peers' to see available targets.", req.Target, req.Host)}
	}
	return target, IPCResponse{}
}

// peerFailure is the reason a forwarded request failed, or "" when the peer
// accepted it.
func peerFailure(resp ControlResp, err error) string {
	switch {
	case err != nil:
		return err.Error()
	case resp.Error != "":
		return resp.Error
	case !resp.OK:
		return "the peer did not accept the request"
	}
	return ""
}

// PeerInfo describes a peer and its agents for the peers_query response.
type PeerInfo struct {
	Name   string   `json:"name"`
	Agents []string `json:"agents"`
}

// handleIPCPeers builds a peer table from local + remote panes and responds
// with a JSON list of PeerInfo.
func (t *TUI) handleIPCPeers(conn net.Conn) {
	var peers []PeerInfo
	t.runOnMain(func() {
		// Group panes by host.
		groups := make(map[string][]string)
		localName := "local"
		if t.project != nil && t.project.PeerName != "" {
			localName = t.project.PeerName
		}
		for _, p := range t.panes {
			host := p.Host()
			if host == "" {
				host = localName
			}
			groups[host] = append(groups[host], p.Name())
		}
		// Local peer first, then remotes in alphabetical order.
		if agents, ok := groups[localName]; ok {
			peers = append(peers, PeerInfo{Name: localName, Agents: agents})
			delete(groups, localName)
		}
		for name, agents := range groups {
			peers = append(peers, PeerInfo{Name: name, Agents: agents})
		}
	})
	data, _ := json.Marshal(peers)
	writeIPCResponse(conn, IPCResponse{OK: true, Data: string(data)})
}

func writeIPCResponse(conn net.Conn, resp IPCResponse) error {
	data, _ := json.Marshal(resp)
	_, err := conn.Write(append(data, '\n'))
	return err
}

// handleIPCAttention marks a pane as waiting on the operator, from the
// consent-gated Notification hook (ini-2x8.4).
//
// The hook is the REDUNDANCY tier: OSC 777 is tier-1 and always on, so this
// path adds a second independent witness for approvals rather than being the
// only signal. It still reports at chime tier, because the payload comes from
// Claude Code declaring its own state -- the same class of evidence as OSC 777,
// not an inference.
//
// Only permission_prompt payloads ever reach here; the CLI filters idle_prompt
// out before sending, since that event fires for every idle agent and would put
// the resting fleet on the list.
func (t *TUI) handleIPCAttention(conn net.Conn, req IPCRequest) {
	if req.Target == "" {
		writeIPCResponse(conn, IPCResponse{Error: "target is required"})
		return
	}
	var pv PaneView
	if !t.runOnMain(func() { pv = t.findPaneByName(req.Target) }) {
		writeIPCResponse(conn, IPCResponse{Error: "TUI shutting down"})
		return
	}
	if pv == nil {
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q not found", req.Target)})
		return
	}
	lp, ok := pv.(*Pane)
	if !ok {
		// A remote pane's waiting state belongs to the window that owns it.
		writeIPCResponse(conn, IPCResponse{Error: fmt.Sprintf("pane %q is not local to this session", req.Target)})
		return
	}
	t.runOnMain(func() { lp.SetWaitingInputTier(req.Text, WaitingTierChime) })
	writeIPCResponse(conn, IPCResponse{OK: true})
}

// pendingSubmit is one Claude send's own first second, and after it the proof
// its record (boxText) asks before every Enter: what a box must show to hold
// our text and nothing else. Who sent it, how long it waits and what became of
// it is the record's.
//
// THE WITHHELD THING IS THE SUBMIT, SO THE RETRY IS THE SUBMIT (ini-vpwg). The
// body is already sitting in the composer; re-pasting it would double-deliver.
type pendingSubmit struct {
	text            string        // Exactly what was typed.
	keysBeforePaste atomic.Uint64 // Reset when the text moves to a replacement pane.
	hadDraft        bool          // A scrolled box may hide text that preceded this paste.
	bodyLines       []string      // Our body's distinct non-blank lines, the evidence a composer must show to prove it holds OURS.
	pasteCount      int           // The +M a COLLAPSED paste of our body shows: its newline count (ini-vpwg, re-measured ini-k3g2).
	bodyRunes       int           // The body's length, which decides whether a one-line paste of it collapses with no count (ini-dmi).
	bodyFlat        string        // The whole body with every whitespace rune removed: what a box holding only our text is a run of (ini-xl9).
	preview         string        // For operator-facing records.
	mode            string        // Injection mode, for the log.
	echoRows        []string      // The proven echo before the first Enter's paste delay.
	screenBefore    []string      // The screen right before the paste.
	tailAtWithhold  string        // The composer tail before the paste.
	stashedDraft    string        // Before Ctrl+S. Only used during the bounded restore window.
	seenInBox       bool          // Our body was already seen in the box before the watch began (ini-pkin).
	echoed          bool          // The belt proved our body in the box, or the watch read it there after an Enter.
	enters          int           // Enters this send pressed.
	enteredAt       time.Time     // The last of them.
	unsure          string        // What the send could not read, for the event log.
	census          submitCensus  // What this send's samples saw, before the Enter and after, for the UNKNOWN line (ini-s1kd).
	madeAt          time.Time     // Before anything was typed.
	boxOnly         bool          // Only a whole box can show our text: before the paste there was no prompt, or an old turn of a history could pass for one.
	lastRows        []string      // The screen the last sample read, for the UNKNOWN capture (ini-xl9); written only by the goroutine sampling this pendingSubmit.
}

// withheldSubmitWindow bounds how long initech goes on with a text in a box
// that is not at a dialog. Generous, because the state it waits out is a BUSY
// agent and the alternative is a message the sender has to look after by hand.
// Measured (ini-vpwg): a live Claude writing a 600-word essay does not repaint
// its composer for the belt's whole window, and a turn that runs tools
// routinely outlasts a minute.
const withheldSubmitWindow = 5 * time.Minute

// submitMarker returns a distinctive slice of the text to look for in the
// composer later. The LAST line is used because the composer tail is one row,
// and a bounded slice because a long paste wraps and only its end stays on the
// tail row.
// newPendingSubmit derives everything a withheld submit needs from the body,
// in ONE place.
//
// A constructor rather than a struct literal at each arming site, because this
// fleet has now paid three times for the same mechanism: a replacement object
// beside a hand-written list of fields to carry over is a silent-omission
// machine, and the omission type-checks. A future arming path gets the
// evidence and the bound whether or not its author remembered them.
func newPendingSubmit(text, mode, tailAtWithhold string) *pendingSubmit {
	preview := text
	if len(preview) > 60 {
		preview = preview[:57] + "..."
	}
	return &pendingSubmit{
		text:           text,
		madeAt:         time.Now(),
		bodyLines:      bodyEvidenceLines(text),
		bodyFlat:       stripSpace(text),
		pasteCount:     collapsedPasteCount(text),
		bodyRunes:      utf8.RuneCountInString(text),
		preview:        preview,
		mode:           mode,
		tailAtWithhold: tailAtWithhold,
	}
}

// bodyEvidenceLines is the body reduced to what a composer could show us back:
// distinct, non-blank, trimmed lines.
//
// Blank lines are dropped because they are satisfied by any composer at all,
// and evidence that anything satisfies is not evidence.
func bodyEvidenceLines(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
	}
	return out
}

// collapsedPaste matches Claude's collapsed-paste marker and captures the line
// count it exposes: "[Pasted text #1 +39 lines]". A paste with no newline
// shows no count, "[Pasted text #1]" (ini-dmi), and the capture is empty.
var collapsedPaste = regexp.MustCompile(`\[Pasted text #\d+(?: \+(\d+) lines?)?\]`)

// collapsedOneLineRunes is the longest one-line paste Claude still shows in
// full. MEASURED on Claude Code 2.1.312 (ini-dmi), into a busy Haiku pane: a
// one-line body of 800 characters was shown, 801 and 1200 collapsed to
// "[Pasted text #1]" with no count. Our own body is that placeholder only
// when it is longer than this; a shorter one-line body never collapses, so a
// bare placeholder in its box is somebody else's paste. Counted in runes:
// where Claude counts a character as two, it collapses a body we call
// shorter, which we then fail to recognise, the never-seen direction.
const collapsedOneLineRunes = 800

// collapsedPasteCount is the +M Claude prints for a collapsed paste of text:
// the number of newline characters in it. MEASURED, not guessed: on Claude
// 2.1.302 one 40-line body read "+39 lines" with no trailing newline, "+40"
// with one and "+41" with two; the first measurement (Claude 2.1.233, a
// 60-line body with no trailing newline, "+59") fits the same rule. The rule
// it replaces, "lines minus one" with trailing newlines trimmed, called every
// placeholder for a message ending in a newline someone else's.
//
// The comparison against it is EXACT. If a future Claude prints a different
// count, this comment is the instruction: RE-MEASURE, do not add a tolerance.
// A tolerance starts accepting other people's pastes, which is the forged
// submit this whole path exists to avoid.
func collapsedPasteCount(text string) int {
	return strings.Count(text, "\n")
}

// collapsedPasteMeasuredVersion must change alongside the measurement above.
// Surfaced failures name this version so a stale proof is diagnosable.
const collapsedPasteMeasuredVersion = "2.1.312"

// minProvenRunes is how much of OUR OWN text must be visible in the composer
// before we will call it proof.
//
// THIS IS A FLOOR ON EVIDENCE, NOT ON MESSAGE LENGTH, and the difference is
// the whole finding (eng2, against 1529dca). A body ending "...\nthanks"
// yielded a six-rune marker, and the branch that handled it required the
// composer to hold that and nothing else. Strictness is not disambiguation:
// our own paste of "thanks" and the OPERATOR typing "thanks" produce a
// BYTE-IDENTICAL row, so no inspection of it can tell them apart. The branch
// read as a proof and was an assumption -- and it assumed in the state where
// the belt suspected a DIALOG had swallowed our paste, which makes a wrong
// answer the belt answering a picker on the operator's behalf. The words that
// collide are "ok", "done", "thanks": the ones both sides use.
//
// So we no longer ask "is our last line on the last row". We ask how much of
// our body is visible ANYWHERE in the composer, and require enough of it that
// a coincidence is not a plausible explanation. A message whose entire visible
// content is below this floor -- a body that is just "ok" -- cannot be proven
// by anything on screen, and SURFACES rather than being guessed at.
//
// TWELVE STAYS, and its collision classes are recorded here rather than
// designed around (eng2 raised the number and then argued against moving it;
// super agreed). Twelve runes of coincidence is implausible for prose. Two
// ways it can still be reached, both measured:
//
//   - THE SAME COMMAND. Both sides of this fleet type the same things, so a
//     body line like "git pull --rebase" can be satisfied by an operator
//     typing that command while our paste was withheld. This was reachable
//     before the space-stripping and is the dominant case.
//   - ACROSS WORD BOUNDARIES. provenRunes compares SPACE-STRIPPED forms, so
//     the colliding text need not contain our line as written -- only its
//     non-blank runes, contiguously and in order. Measured: our line "git
//     pull --rebase" against a composer reading "we should legit pull
//     --rebase-this later" proves 15 runes, because "legit pull" supplies
//     "gitpull". Recorded because a reader will assume word boundaries
//     constrain this, BECAUSE THEY NORMALLY DO. Order is still required (a
//     scrambled composer proves 0) and unrelated text proves 0, so the
//     widening is contiguity, not arbitrary matching.
//
// The widening is accepted, not overlooked: it is narrower than the
// same-command case above, and the alternative to stripping is the delivery
// bug it fixed, which fires on ordinary traffic rather than on a coincidence.
// If this ever bites, the answer is MORE EVIDENCE, not a bigger number --
// raising the floor trades a rare forge for routine surfacing.
const minProvenRunes = 12

// composerBlock returns the composer's visible text: the prompt row's content
// followed by every row beneath it.
//
// Deliberately layout-agnostic. Claude puts the first line of a multi-line
// body on the prompt row and the rest below it, so "the last row" is not where
// our last line lives -- but the proof below never needs to know that, because
// it asks whether our text is present in the block at all, not where. A proof
// that depends on an unmeasured layout detail is a proof that breaks silently
// when the layout changes.
//
// A second reason, measured by eng2: the tail scan stops at the lowest row
// containing ">" ANYWHERE, so a continuation row that happens to contain a ">"
// becomes the "prompt" row and this block starts MID-BODY. Asking presence
// rather than position is what makes that harmless -- the proof survives a
// composer layout nobody has fully characterised, which is the property to
// preserve if this is ever rewritten.
func composerBlock(p *Pane) ([]string, bool) {
	tail, row, found := composerTailAt(p)
	if !found {
		return nil, false
	}
	rows := []string{tail}
	cols := p.emu.Width()
	for r := row + 1; r < p.emu.Height(); r++ {
		rows = append(rows, strings.TrimSpace(p.emu.RowText(r, cols)))
	}
	return rows, true
}

// provenRunes counts how many runes of OUR body are visible in the composer.
//
// WHITESPACE IS STRIPPED FROM BOTH SIDES BEFORE COMPARING, and that is not
// tidiness -- it is the fix for a delivery bug eng2 found (review of bc92fdb).
// Wrapping splits a line without inserting anything, so joining the rows with
// no separator rebuilds it; but composerBlock must TrimSpace each row, because
// RowText pads to the pane width, and when the split lands exactly ON A SPACE
// the trim then deletes a character the wrap left in place. Concatenation no
// longer rebuilds the line, the line proves ZERO -- provenRunes is
// all-or-nothing per line -- and a single long line surfaces as undelivered
// while sitting plainly in the operator's composer, where a re-send gives the
// agent the message twice.
//
// Comparing space-stripped forms cannot be broken by WHERE the split lands,
// which is a property of the text and the pane width that nobody measured and
// nothing guarantees. It also makes the trim above harmless rather than
// load-bearing. The cost is that a body line's weight is now its non-blank
// rune count, which is the more honest measure anyway: spaces are the cheapest
// thing for a coincidence to supply.
func provenRunes(rows, bodyLines []string) int {
	joined := stripSpace(strings.Join(rows, ""))
	seen := make(map[string]bool, len(bodyLines))
	n := 0
	for _, line := range bodyLines {
		line = stripSpace(line)
		if line == "" || seen[line] || !strings.Contains(joined, line) {
			continue
		}
		seen[line] = true
		n += len([]rune(line))
	}
	return n
}

// stuckBodyProven is the proof a kept UNKNOWN needs before its one Enter
// (ini-xl9, pm's ruling): two-sided. Enough of the body's own characters are
// in the box (the rune proof bodyTextVisible has), AND nothing in the box is
// outside the body: the box's text, whitespace removed, is one run of the
// body's. A narrow tile that crops a long body still passes; a draft typed
// before or after the stuck body, or a collapsed paste placeholder, does
// not, so only initech's own text is ever submitted.
func stuckBodyProven(p *Pane, ps *pendingSubmit) bool {
	rows, ok := composerRegion(p)
	if !ok || provenRunes(rows, ps.bodyLines) < minProvenRunes {
		return false
	}
	return boxHoldsOnlyBody(rows, ps.bodyFlat)
}

// boxHoldsOnlyBody reports whether the box rows composerRegion read (the
// prompt row's text first, the rows below it to the box's bottom border, or
// the rows between two borders) hold nothing but a run of body, whitespace
// removed on both sides. An empty box holds nothing to prove.
func boxHoldsOnlyBody(rows []string, bodyFlat string) bool {
	var box strings.Builder
	for i, r := range rows {
		if isRegionRule(r) {
			if i == 0 {
				continue
			}
			break
		}
		box.WriteString(r)
	}
	text := stripSpace(box.String())
	return text != "" && strings.Contains(bodyFlat, text)
}

// Compare only visible runes on both sides. Line wrapping consumes spaces,
// and the emulator's cell text can omit combining marks and zero-width
// spaces. None of these count toward the proof floor. The paste is unchanged.
func stripSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '\u200b' || unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, s)
}

// composerHoldsOurBody is evidence of a sighting after Enter. A substring
// can establish that our body appeared, but cannot authorize an Enter.
func composerHoldsOurBody(p *Pane, tail string, ps *pendingSubmit) bool {
	if rows, ok := composerBlock(p); ok && provenRunes(rows, ps.bodyLines) >= minProvenRunes {
		return true
	}
	m := collapsedPaste.FindStringSubmatch(tail)
	if m == nil {
		return false
	}
	if m[1] == "" {
		// No count: a paste with no newline (ini-dmi), ours only when our
		// body has none and is long enough that Claude collapses it.
		return ps.pasteCount == 0 && ps.bodyRunes > collapsedOneLineRunes
	}
	shown, err := strconv.Atoi(m[1])
	if err != nil {
		// Corroboration could not run; say so rather than let a reader believe
		// a size check happened. The collapsed shape is still our evidence.
		LogInfo("inject", "collapsed paste line count unparseable; size corroboration SKIPPED",
			"shown", m[1])
		return true
	}
	// "A paste landed" becomes "a paste of OUR SIZE landed" for one comparison.
	//
	// EXACT, not within-a-line-or-two. The first version allowed a slack of
	// one and a mutant that zeroed the then line offset survived every test in
	// the suite: the slack was wide enough to swallow the very constant it was
	// corroborating, which makes the measurement unfalsifiable and admits a
	// neighbouring paste that is not ours. If Claude ever counts differently,
	// this stops proving and we SURFACE -- the safe direction -- and the fix
	// is to re-measure collapsedPasteCount, never to widen this.
	if ps.pasteCount != shown {
		return false // Somebody else's paste is in the composer.
	}
	return true
}

// shortPaneRows is the smallest pane height at which a long send is proven
// (ini-w6kr, measured on Claude Code 2.1.326): at 6 rows the scrolled box
// shows its rule and one row, read by the open-bottom read; at 5 and fewer
// only its rule, or nothing, is drawn.
const shortPaneRows = 6

// shortPaneFits is the longest message, in display columns on one line, that
// a pane width w takes in one box row: the width less the prompt and the
// box's padding.
func shortPaneFits(w int) int { return max(w-4, 0) }

// shortPaneRefusal is the refusal for a message too tall for the box of a
// pane under shortPaneRows, "" when the pane is tall enough or the message
// fits one box row. It names the height and what to send instead.
func shortPaneRefusal(name, text string, p *Pane) string {
	cols, rows := p.emuSize()
	if rows <= 0 || rows >= shortPaneRows {
		return ""
	}
	fit := shortPaneFits(cols)
	if !strings.Contains(text, "\n") && runewidth.StringWidth(text) <= fit {
		return ""
	}
	return fmt.Sprintf("%s is %d rows tall, too short to confirm a long message; widen or raise it, "+
		"or send at most %d characters on one line (a longer text: write it to a file and send its path)",
		name, rows, fit)
}

// withheldUnknownLine is what the sender of a withheld message hears when its
// fate was never seen: the held-mail words.
func withheldUnknownLine(pane string, sentAt time.Time) string {
	return fmt.Sprintf("the message to %s sent at %s may or may not have arrived", pane, sentAt.Format("15:04"))
}

// emitSubmitReportTo sends one submit report event: the prefix, the measured
// Claude version pair, then the detail, with a sender and the one line window 1
// says to them (tellSender); a report with no sender tells no one.
func (p *Pane) emitSubmitReportTo(prefix, detail, from, toSender string) {
	event := AgentEvent{
		Type:     EventAgentStalled,
		Pane:     p.name,
		Detail:   detail,
		Time:     time.Now(),
		From:     from,
		ToSender: toSender,
	}
	// This can run on readLoop while sendMu is held, or on maintenance. The
	// version lookup must not hold either caller up. Capture the event/channel
	// now, so asynchronous reporting never reads mutable pane state.
	probe := p.claudeVersion
	if probe == nil {
		probe = sessionClaudeVersion
	}
	events, sink := p.eventCh, p.reportSink.Load()
	probe.report(func(versions string) {
		event.Detail = prefix + versions + ") " + event.Detail
		deliverReport(events, nil, sink, event)
	})
}

// deferredMsg renders a deferral a sender can act on: how long the latch has
// been up and how much mail is behind it.
func deferredMsg(target string, age time.Duration, queued int) string {
	if age <= 0 {
		return fmt.Sprintf("deferred to %s — modal open, %d queued", target, queued)
	}
	return fmt.Sprintf("deferred to %s — modal open %s, %d queued",
		target, age.Round(time.Minute), queued)
}

// peekRead is what one peek read found.
type peekRead struct {
	text  string
	found int  // lines returned
	alt   bool // the pane is on its alternate screen: screen only
	rows  int  // the pane's height
	kept  int  // the most lines of history the pane keeps
}

// readHistory reads a pane as a tall terminal would show it (ini-ctrw): the
// main screen's scrollback, oldest first, then the screen, last `lines` lines
// after trailing blank rows are trimmed. Scrollback is read only when the
// screen alone may be short of `lines`, and no more of it than could be
// needed. A line leaves the screen's top as it enters scrollback, so the two
// never overlap and nothing repeats at the seam. On the alternate screen (an
// editor, a pager) the scrollback belongs to the screen behind it, so the
// screen alone is read. lines <= 0 takes no scrollback: the screen alone, as
// before.
//
// The caller holds the emulator's lock: peekReadBlocking waits for it on an
// IPC goroutine, peekContent tries for it from the main loop.
func readHistory(e *vt.Emulator, lines int) peekRead {
	// A negative count (initech peek -n -1, a raw request) is 0, the screen:
	// unclamped it sized a slice below zero and panicked the handler.
	lines = max(lines, 0)
	screen := readScreenRows(e)
	r := peekRead{alt: e.IsAltScreen(), rows: e.Height()}
	all := screen
	if sb := e.Scrollback(); sb != nil && !r.alt {
		r.kept = sb.MaxLines()
		from := max(sb.Len()-lines, 0)
		hist := make([]string, 0, sb.Len()-from+len(screen))
		for i := from; i < sb.Len(); i++ {
			hist = append(hist, sb.Line(i).String())
		}
		all = append(hist, screen...)
	}
	r.text = peekLastLines(all, lines)
	r.found = strings.Count(r.text, "\n")
	return r
}

// peekReadBlocking is the peek handler's read: it waits for the emulator's
// lock, holding it for the scrollback and the screen together so a line
// cannot move between them mid-read. IPC goroutine and daemon only, never
// the main loop (lock-discipline allowlist).
//
// WHY TWO FORMS (ini-oxnl): psjt's bounded try protects the MAIN LOOP from
// parking behind a wedged pane. Applied to every caller, it also made peek
// on Linux answer "pane unreadable" for the whole of an agent's sustained
// output burst -- the scheduler there never yields a gap the 250ms try can
// win, while macOS does (v2.13.0 release run 34702544631). A goroutine that
// exists to answer one request has no display to protect and may wait; the
// lock-discipline inventory keeps the two forms on the right callers.
func peekReadBlocking(p PaneView, lines int) peekRead {
	emu := p.Emulator()
	if emu == nil {
		return peekRead{}
	}
	emu.Lock()
	defer emu.Unlock()
	return readHistory(emu.Emulator, lines)
}
