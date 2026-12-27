// Package tui implements a terminal multiplexer with PTY management,
// VT emulation via charmbracelet/x/vt, and a tcell-based rendering engine.
package tui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/charmbracelet/x/xpty"
	"github.com/gdamore/tcell/v2"
	"github.com/nmelo/initech/internal/claude"
	"github.com/nmelo/initech/internal/config"
	"github.com/nmelo/initech/internal/recording"
)

// ActivityState describes what an agent is doing based on JSONL session tailing.
type ActivityState int

const (
	StateRunning   ActivityState = iota // Claude is processing.
	StateIdle                           // Sitting at the prompt with nothing to do.
	StateDead                           // Process has exited; pane is no longer alive.
	StateSuspended                      // Auto-suspended by resource policy. Eligible for resume.
	// StateWaitingInput means a blocking dialog is open and the OPERATOR is the
	// thing being waited on -- a question, a permission prompt. Distinct from
	// StateIdle (nothing to do) and from StateRunning (working), and NOT
	// derivable from either: both are computed from PTY byte recency, and a
	// dialog that repaints keeps producing bytes, which is exactly why the
	// recorded codex gap shows a permission prompt reading as "running" despite
	// no work happening. Appended rather than inserted so the existing constants
	// keep their values (ini-2x8.1).
	StateWaitingInput
	// StateBackground: the pane is quiet but has an open
	// background shell, monitor or background agent (ini-pi8p). Never stored:
	// Activity derives it from a stored StateIdle and the maintenance tick's
	// background record, so no detector's transitions change. Appended so
	// the existing constants keep their values.
	StateBackground
	// StatePendingInput: the pane is quiet and its input box holds text that
	// was not sent (ini-b5w): a message whose Enter was not taken, a
	// half-typed line, a paste waiting. Never stored, like StateBackground:
	// Activity derives it from a stored StateIdle and the maintenance tick's
	// reading of the box. Appended so the existing constants keep their
	// values.
	StatePendingInput
)

// String returns a human-readable label for the state.
func (s ActivityState) String() string {
	switch s {
	case StateRunning:
		return "running"
	case StateIdle:
		return "idle"
	case StateDead:
		return "dead"
	case StateSuspended:
		return "suspended"
	case StateWaitingInput:
		return "waiting"
	case StateBackground:
		return "background"
	case StatePendingInput:
		return "pending"
	}
	return "unknown"
}

// JournalEntry represents a parsed JSONL entry from a Claude Code session.
type JournalEntry struct {
	calls       []jobCall
	results     []claudeJobEvent
	job         *claudeJobEvent
	timers      []claudeTimerEvent // Calls and results of Claude's own timers.
	localOutput bool               // A local result in a system or metadata record.
	model       *modelFields       // Model and effort fields of a reply or a switch record.

	Type      string    // "user", "assistant", "progress", "system", "last-prompt", etc.
	Content   string    // Text content (assistant message, tool output). Capped at 4KB.
	ToolName  string    // For tool_use/tool_result: which tool was called.
	ExitCode  int       // For Bash tool results: exit code if available.
	Timestamp time.Time // When this entry was written.
	SessionID string    // The transcript's sessionId: the Claude session the entry belongs to.

	// Context reading (ini-484): the reply's model and the tokens it was
	// sent (input + cache creation + cache read), when it carries usage.
	Model          string
	ContextTokens  int64
	HasUsage       bool
	Sidechain      bool   // A subagent's entry, not the pane's own conversation.
	Subtype        string // A system entry's kind: "compact_boundary" after a compaction.
	CompactSummary bool   // Claude places a conversation summary in a synthetic user record.
	CompactTrigger string // Manual or automatic compaction, on a boundary.
	StopReason     string // Assistant turn boundary reported in the transcript.
	Version        string // The Claude Code version that wrote the entry, as the transcript names it.
}

const (
	journalRingSize = 20   // Number of recent entries to keep per pane.
	maxContentLen   = 4096 // Max content bytes per JournalEntry.
)

const codexReadyPollInterval = 50 * time.Millisecond
const codexReadyTimeout = 10 * time.Second
const codexReadyStableDuration = 500 * time.Millisecond

var codexNotReadyPromptPatterns = []string{
	"do you trust the contents of this directory",
	"press enter to continue",
	"1. yes, continue",
	"2. no, quit",
	"booting mcp server",
}

var codexTrustPromptPatterns = []string{
	"do you trust the contents of this directory",
	"press enter to continue",
	"1. yes, continue",
	"2. no, quit",
}

// PaneView abstracts pane behavior so both local panes (Pane) and future
// network-backed panes (RemotePane) can be used interchangeably by the TUI.
type PaneView interface {
	Name() string
	Host() string // "" for local panes.
	IsAlive() bool
	IsSuspended() bool
	IsProtected() bool
	Activity() ActivityState
	LastOutputTime() time.Time
	BeadID() string
	BeadIDs() []string
	SessionDesc() string
	Emulator() *vt.SafeEmulator
	GetRegion() Region
	SetBead(id, title string)
	SetBeads(ids []string)
	SendKey(ev *tcell.EventKey)
	SendText(text string, enter bool)
	// FlushPaste delivers a buffered bracketed paste to the agent, UNSUBMITTED.
	//
	// On the contract rather than reached by type assertion (ini-a9d8): the
	// assertion in handlePaste silently discarded every paste into a viewer
	// window for two years, because a *RemotePane simply failed it and there
	// was nothing to notice. A method here cannot be skipped by a new pane
	// kind -- it will not compile without an answer.
	FlushPaste(content []byte)
	// ScrollUp/ScrollDown/InScrollback/ForwardWheel are the wheel contract
	// (ini-di8h). On the interface for the same reason FlushPaste is: the
	// wheel arms in mouse.go asserted *Pane, so every viewer window silently
	// had no scrolling at all.
	ScrollUp(n int)
	ScrollDown(n int)
	InScrollback() bool
	// ForwardWheel sends one wheel notch to a fullscreen child at pane-local
	// content coordinates; the child scrolls itself (ini-i3v).
	ForwardWheel(lx, ly int, up bool, mods tcell.ModMask)
	AgentType() string
	SubmitKey() string // "" or "enter" (default), "ctrl+enter".
	ActiveRunStart() time.Time
	ActiveRunBytes() int64
	LastMessageReceived() time.Time
	LastEventTime() time.Time
	Render(screen tcell.Screen, focused bool, dimmed bool, index int, sel Selection)
	Resize(rows, cols int)
	Close()
}

// fleetNumbered carries the position in window 1's agents grid. A viewer
// can arrange its panes differently, so it starts with the hello_ok numbers
// and uses window 1's agent_order as soon as it arrives.
type fleetNumbered interface {
	FleetIdx() int
}

// fleetIdxOf returns the pane's fleet-canonical index, falling back to the
// caller's local index for panes that predate or don't carry one.
func fleetIdxOf(p PaneView, localIdx int) int {
	if fn, ok := p.(fleetNumbered); ok {
		if i := fn.FleetIdx(); i >= 0 {
			return i
		}
	}
	return localIdx
}

// FleetIdx implements fleetNumbered. Negative means never stamped.
func (p *Pane) FleetIdx() int { return p.fleetNum - 1 }

// SetFleetIdx stamps an agent's number on the main goroutine at startup,
// on hot-add and whenever the agents grid is reordered.
func (p *Pane) SetFleetIdx(i int) { p.fleetNum = i + 1 }

// agentKey is THE ONE NAMED TRANSLATION EDGE (ini-yc03): the single place a
// pane's observer-relative form becomes the agent's canonical identity, and
// the only identity any fleet-scoped structure may be keyed by.
//
// WHAT IS OBSERVER-RELATIVE AND WHAT IS IDENTITY. A pane's host prefix means
// two different things depending on which host it names:
//
//   - The WINDOW-1 ALIAS is presentation. A viewer reaches window 1's agents
//     through a peer literally named "window1", so the same agent is "eng1" to
//     window 1 and "window1:eng1" to a viewer. That prefix describes the
//     OBSERVER, not the agent, and is stripped here.
//   - A REAL CROSS-MACHINE HOST is identity. "workbench:eng1" and a local
//     "eng1" are different agents on different machines, and stripping that
//     prefix would collapse them into one. It survives.
//
// WHY THE EDGE IS THE IDENTITY FUNCTION ITSELF rather than a translator called
// at each boundary: ini-6m4, xq4r, qkwc and i7fr were four fences around four
// fields while the divergence boundary spanned every field, present and
// future. A per-call translation is another fence. Making the identity
// canonical at the point it is COMPUTED means every structure downstream is
// canonical by construction, and a new fleet-scoped field cannot forget to
// translate because there is nothing left to translate.
//
// This generalizes fleetStoreKey, which performed exactly this strip for the
// fleet store alone -- one field's fence, now the whole boundary.
// observerAliasPrefix is THE ONE PLACE the window-1 observer alias is spelled.
// Every strip goes through canonicalStoreKey and every identity through
// agentKey, so a second spelling of this prefix anywhere is a second
// translation edge -- which ini-yc03's source guard fails on.
const observerAliasPrefix = WindowOnePeerName + ":"

// canonicalStoreKey is the string-level form of agentKey's rule, for keys read
// off disk or the wire where no PaneView exists. It strips the window-1
// observer alias and nothing else: a real cross-machine host prefix is part of
// the agent's identity and survives.
func canonicalStoreKey(key string) string {
	return strings.TrimPrefix(key, observerAliasPrefix)
}

func agentKey(p PaneView) string {
	h := p.Host()
	if h == "" || h == WindowOnePeerName {
		return p.Name()
	}
	return h + ":" + p.Name()
}

// Compile-time assertion: Pane implements PaneView.
var _ PaneView = (*Pane)(nil)

// Pane represents a terminal pane backed by a PTY process.
// It uses a SafeEmulator from charmbracelet/x/vt for terminal emulation.
type Pane struct {
	agentReleaseDone chan struct{} // Closed when the claimed receipt is typed or restored.
	receipts         *receiptBook  // nil: the process's book (ini-yjcy); a test sets its own.
	frameChange                    // Content changed since the last frame (ini-ysr.1).
	cfg              PaneConfig    // Original config for restart.
	name             string
	// onSuspendedMessage fires when SendText queues for a suspended pane
	// (ini-g7fl): the TUI wires it to resume-on-message, because the pane
	// cannot respawn itself and entry points must not each remember to.
	onSuspendedMessage func(*Pane)
	fleetNum           int // Fleet-canonical number PLUS ONE (ini-6m4); zero value = unstamped, so struct-literal construction (tests, fakes) falls back to local numbering instead of reading as "stamped at 0". See fleetNumbered.
	ptmx               xpty.Pty
	cmd                *exec.Cmd
	pid                int // Cached PID from process start (avoids race with restart).
	emu                *vt.SafeEmulator
	mu                 sync.Mutex
	renderMu           sync.Mutex // Serializes readLoop writes with Render cell reads to prevent tearing.
	sendMu             sync.Mutex // Serializes IPC send operations to prevent keystroke interleaving.
	networkSink        io.Writer  // Optional: readLoop tees PTY bytes here for network streaming.
	sinkMu             sync.Mutex // Protects networkSink assignment.
	alive              bool
	closed             bool          // Set by Close: initech ended the process (stop, suspend, restart, quit), not the process exiting on its own (ini-2s7q).
	visible            bool          // Whether this pane is shown in the layout. Hidden panes keep running.
	activity           ActivityState // Current state: running when PTY bytes flowed recently, else idle.
	lastOutputTime     time.Time     // Last time readLoop received bytes from the PTY.
	tintUntil          time.Time     // Hold deadline for the running-pane background tint (ini-zmzg). Bumped while StateRunning; the tint shows until this passes, giving the bg its own hysteresis window decoupled from the 2s dot signal.
	lastIdleNotify     time.Time     // Last time an EventAgentIdleWithBead was emitted.
	// Screen-signature activity (ini-lnnk, Codex only): when the signature
	// first said idle -- the idle-with-bead clock for a pane whose bytes never
	// stop -- and the once-per-transition record of which rule decided the
	// state.
	sigIdleSince        time.Time
	activityTransitions int
	rest                restClock    // since when it is idle with nothing behind it (idle_sleep.go)
	codexBackground     bool         // Codex's screen last showed terminals still running
	timers              claudeTimers // the timers Claude set for itself
	journalReads        int          // conversation records read so far
	activityDecidedBy   string
	// activitySince is when the activity last changed (ini-9dv): while the
	// pane is idle, the start of its idle spell. Zero until the first change.
	activitySince         time.Time
	idleWithBeadThreshold time.Duration     // Silence duration before idle-with-bead fires. 0 = disabled.
	idleBeadNotified      bool              // True after idle-with-bead fires. Reset when output resumes.
	beadAssignedAt        time.Time         // When the current bead was assigned. Grace period starts here.
	waitingSince          time.Time         // When the currently-open blocking dialog was first seen. Zero = not waiting.
	waitingPreview        string            // What to show for this agent in the needs-input list. Empty is allowed.
	waitingTier           WaitingTier       // Confidence in the current wait. Zero value is the SILENT tier, deliberately.
	waitingModalSeen      bool              // The screen has confirmed this wait's dialog, so the screen may also retire it.
	attn                  *attentionSignal  // Mailbox the OSC 777 handler writes into. Leaf-locked; see attention_detect.go.
	stashModeLogged       atomic.Bool       // The pane logged once that its terminal mode could not be read (stash_mode.go).
	input                 paneInput         // Every write to the child goes through this queue (pane_input.go).
	opHold                operatorHold      // Operator input held while a send types (operator_hold.go).
	keyRate               keystrokeRate     // Recent agent keys per sender (keystroke_judge.go). Guarded by mu.
	boxText               *boxText          // The message typed and not yet seen to leave the box. Guarded by sendMu.
	boxStands             atomic.Bool       // boxText is set: read without sendMu.
	boxWaits              atomic.Bool       // initech still goes on with boxText: read without sendMu.
	boxTending            atomic.Bool       // One look at boxText at a time.
	untakenText           string            // OpenCode: exact message left unsubmitted. Guarded by sendMu.
	untakenOperatorKey    uint64            // Last operator input at the start of that send. Guarded by sendMu.
	outputPending         atomic.Bool       // PTY bytes read but not yet applied to the emulator.
	cursorHidden          atomic.Bool       // The child hid the terminal cursor (watchCursor).
	overlay               codexOverlayState // A Codex question over its input box, as last read. Guarded by mu.
	codexUnreadSince      time.Time         // Since when a Codex screen reads as neither dialog nor box (codexDialogNow). Guarded by mu.
	closingOnce           sync.Once         // Makes closingCh.
	closedOnce            sync.Once         // Closes closingCh once.
	closingCh             chan struct{}     // Closed when the pane starts closing; use closingC.
	ptyMu                 sync.Mutex        // Guards the ptmx field against teardown clearing it (ptyHandle).
	stopOnce              sync.Once         // Runs stopChild once.
	releaseOnce           sync.Once         // Runs releaseTerminal once.
	teardown              chan struct{}     // Closed when closeOffMain has finished. Guarded by mu.
	journal               []JournalEntry    // Ring buffer of recent JSONL entries (cap journalRingSize).
	jsonlDir              string            // Directory to search for session JSONL files.
	codexThread           string            // The conversation a Codex seat's process was started with, "" for a new one; set before the pane is shown.
	jsonlRealDir          string            // The same for the pane folder's real path, when a symlink makes it differ; "" otherwise.
	sessUse               sessionUsage      // The transcript's last context reading (ini-484).
	claudeCodeVersion     string            // The Claude Code version the pane's own transcript last named; "" before one does (ini-xl9).
	ctxWarned             map[string]bool   // Models whose footer and transcript context disagreement was logged.
	ctxFigure             *int              // Context used as the maintenance tick last read it; nil unknown (ini-sf5.2).
	attnScreen            bool              // The tick's snapshot showed a dialog or banner (ini-7w4).
	promptNotice          promptNoticeState // The open blocking prompt and whether super was told (ini-6if).
	eventCh               chan<- AgentEvent // Emits detected semantic events to the TUI. May be nil.
	eventQuit             <-chan struct{}   // Ends a sender report waiting for room in the TUI.
	safeGo                func(func())      // Launches a goroutine with panic recovery. Set by TUI after creation.
	goWg                  sync.WaitGroup    // Tracks goroutines launched by Start(). Wait in Close().
	turn                  claudeTurn        // Latest main turn published by the journal worker, under mu.
	emptySince            time.Time         // A steady empty composer before the first turn, under mu.
	jobDisagreement       jobDisagreement   // A status warning only. Guarded by mu.
	modelWatch            modelWatch        // The model and effort this process runs. Guarded by mu.
	evidenceMissingSince  time.Time         // First consecutive uncertain activity tick, under mu.
	claudeFrame           claudeFrameCache  // Maintenance goroutine only.
	sessionDesc           string            // Session description extracted from cursor row.
	beadIDs               []string          // The OVERRIDE's bead IDs (initech bead, assign, deliver); non-empty means an override is in force. First is primary.
	beadTitle             string            // The override's bead title.
	// The bead comes from bd (ini-wra.1): the derived fields hold what bd
	// says the role is on; an override set by initech bead wins until it is
	// cleared (beadIDs or the no-bead marker set: overrideLocked).
	// effectiveBeadsLocked is the one answer every reader uses.
	lastNamed        string    // The bead the pane last named, kept after a clear; breaks a two-bead tie.
	derivedBead      string    // bd's in_progress bead for the role, "" for none.
	derivedTitle     string    // Its title.
	derivedUpdatedAt time.Time // Its updated_at in bd.
	derivedSince     time.Time // When it first became the derived bead here (the poll time).
	derivedFrom      time.Time // When it became the role's work: its bd updated_at at that first poll (the claim), else that poll's time (ini-wra.2).
	overrideSince    time.Time // When initech bead last set or cleared the override (ini-wra.2).
	sessionID        string    // The Claude session id (transcript sessionId) of an entry written since the process started; "" until there is one (ini-wra.2).
	sessionSince     time.Time // The timestamp of the first entry carrying sessionID.
	beadStale        bool      // bd did not answer the last poll; the derived bead is the last one known.
	paceLine         string    // The header line of the pane's effort (ini-y0n.2), set once a minute; "" for none.
	headerInset      int       // Columns of the top edge the project badge covers (main loop only); the line starts after them.
	lastAnswer       []bdBead  // The role's in_progress beads at the last poll bd answered; a clear re-derives from it.
	answeredOnce     bool      // A poll has been answered here (or carried by a restart); lastAnswer is bd's word.
	// The bd status of each bead the pane shows, and of its last-named one, as
	// the last answered poll read it: the ribbon's state icon (ini-z9t).
	beadStatus map[string]string
	// Unattributed work (ini-wra.3): working time with no bead, counted on the
	// once-a-second maintenance tick, and that tick's last time.
	noBeadFor                    time.Duration
	noBeadTick                   time.Time
	noBeadWork                   string          // First words of work dispatched with no bead; "" when none. Never set alongside beadIDs.
	stallReported                bool            // True after emitting stall event. Reset on new activity.
	stuckReported                bool            // True after emitting stuck event. Reset on success.
	dedupEvents                  *dedup          // Dedup state for emitted events.
	startedAt                    time.Time       // When this pane's process was started. Used to filter stale JSONL.
	startupSettled               bool            // The child has been seen quiet once since it started; sends wait for that, once (ini-i35w). Guarded by mu.
	scrollOffset                 int             // Rows scrolled back from live view (0 = live).
	resizeSettleFrames           int             // Render frames remaining to skip after resize.
	resizeSettleDeadline         time.Time       // Hard deadline: skip content rendering until this time.
	lastClampedResize            [2]int          // Last clamped resize request logged (rows, cols); under renderMu.
	scrollAnchorLen              int             // Scrollback length when user last scrolled. Used to compensate for new output.
	memoryRSS                    int64           // RSS in kilobytes, updated by memory monitor goroutine.
	suspended                    bool            // True when auto-suspend policy has stopped this pane.
	messageQueue                 []QueuedMessage // Messages waiting for resume or modal-close. Capped at maxMessageQueue.
	idlePromptSince              time.Time       // When the pane last began rendering its idle composer (ini-gbqc).
	screenSkipSince              time.Time       // When the main loop first found this pane's emulator lock held (ini-psjt).
	screenSkipLogged             time.Time       // Last time that skip was logged; rate-limits the record.
	lastEmuCols, lastEmuRows     int             // Emulator size last seen under its lock (ini-psjt); emuSize's fallback.
	jobs                         claudeJobs      // Background jobs since this process started. Guarded by mu.
	bgWork                       backgroundWork  // Background work shown: the footer's, checked against the process tree (ini-b4l0, ini-d2sx).
	pendingInput                 string          // First line of text left unsent in the input box at the last tick, "" when none (ini-b5w).
	bgFooter                     backgroundWork  // The footer's own counts, and since when it has shown work (ini-d2sx).
	lastFrame                    []frameCell     // Content region as last drawn; replayed while the pane cannot be read.
	lastFrameCols, lastFrameRows int
	// perfBytes and perfEmuNs are this pane's PTY bytes read and time spent in
	// emu.Write since the last perf minute (ini-pqdy.1). readLoop adds; the
	// main loop swaps them to zero at each minute.
	perfBytes, perfEmuNs atomic.Int64
	// nativeQueued is the last count of messages the agent queued itself, as
	// its screen showed it (heldBackCount); kept for a frame whose screen
	// read is refused.
	nativeQueued atomic.Int32
	// reportSink receives this pane's delivery reports (hold, release, NOT
	// DELIVERED) beside eventCh. Only a serve daemon's panes have one: it
	// forwards them to the connected initech (ini-ei8l). Nil everywhere else.
	reportSink atomic.Pointer[reportSinkFn]
	// perfMarker is armed by a send carrying an IQPERF token (ini-pqdy.4);
	// readLoop logs the echo and disarms. Nil almost always.
	perfMarker                     atomic.Pointer[perfMarkerArm]
	lastStartRow, lastRenderOffset int                 // contentOffset as last computed under the lock.
	lastMaxScroll                  int                 // maxScrollOffset as last computed under the lock.
	pendingResize                  *[2]int             // rows, cols the main loop could not apply yet; retried each frame.
	claudeVersion                  *claudeVersionProbe // Nil uses the process/session cache; tests may isolate the lookup.
	waking                         bool                // A wake is in flight (ini-zffi). Guards against a burst of keystrokes each launching a respawn, and drives the "waking" pane display.
	modalDraining                  bool                // True while a modal-close queue drain is in flight (guarded by p.mu).
	protected                      bool                // Protected agents are never auto-suspended.
	resumeGrace                    time.Time           // Until this time, post-resume grace period is active.
	agentType                      string              // Semantic agent type: claude-code, codex, or generic.
	noBracketedPaste               bool                // True when injectText should use typed input instead of bracketed paste.
	submitKey                      string              // Key sequence to submit: "" or "enter" (Enter), "ctrl+enter" (Ctrl+Enter).
	region                         Region
	activeRunStart                 time.Time // Set on idle->running edge, cleared on running->idle.
	activeRunBytes                 int64     // Bytes received since last idle->running edge.
	lastMessageReceived            time.Time // Updated when injectText delivers a message to this pane.
	lastEventTime                  time.Time // Updated when an AgentEvent fires for this pane.

	// The machine ceiling's refusal (ini-49q), under mu: the words the pane
	// shows while a start or wake of it is refused, and whether its queued
	// mail was held by the ceiling, so the gate's clearing wakes it.
	ceilingNote string
	ceilingHeld bool

	// lastAltScreen is the child's alt-screen state as of the most recent
	// resize (ini-y97). Compared against p.emu.IsAltScreen() on every PTY
	// write (checkAltScreenTransition) to detect entry/exit and trigger the
	// PTY/emulator resize each requires. Zero value (false) matches a
	// freshly-started shell, which is not in alt-screen mode.
	lastAltScreen bool
	// modeRows is the last tile height applied by a rendering window. An unplaced
	// pane or a headless viewer keeps its exact size across buffer switches.
	modeRows atomic.Int32

	// strip is the list strip the agent set (initech strip); nil when none.
	strip atomic.Pointer[[]string]
	// reqRows, reqCols and reqExact are the size last requested (a tile, or a
	// viewer's) and how, before the strip took its rows, so a strip change can
	// apply the same request again.
	reqRows, reqCols atomic.Int32
	reqExact         atomic.Bool

	// dialogOpen latches an application-declared blocking dialog (ini-zjhg).
	// Raised from OSC 777, cleared by operator input; see modal_detect.go for
	// why the guard reads this rather than the attention row, and why the clear
	// is input-driven rather than screen-driven.
	//
	// A plain bool, deliberately: the attention MAILBOX (p.attn) is a pointer
	// that a directly-constructed Pane can leave nil, and a guard with an
	// optional dependency has an "absent" branch that silently degrades to the
	// old screen-only behaviour. A value field has no absent case to fall back
	// through -- the zero value is simply "no dialog declared".
	dialogOpen bool
	// dialogOpenAt is when the latch was raised, and dialogCorroborated records
	// whether SIGHT has confirmed it since (ini-9gvn). A latch raised falsely can
	// never earn its clear -- no dialog ever renders to be seen closing -- so
	// without these it is permanent, survives a restart, and holds the fleet's
	// mail forever. Measured live: eng2's pane deferred every send for ~30
	// minutes and through a restart.
	dialogOpenAt       time.Time
	dialogCorroborated bool

	// PTY output recording (ini-pqdy.2); nil when recording is off. Written
	// once in NewPane, read by readLoop and Close.
	rec *recording.Recorder

	// The held message a drain is handing to the send path right now, so the
	// modal guard can put it back at the front instead of re-queueing it as
	// new mail (ini-1898). Guarded by mu.
	redelivering *QueuedMessage

	// The held file (ini-8rkg): heldHook rewrites the owner's file after a
	// queue change; heldTyping and heldInHand are mail a loop took off the
	// queue to type one at a time (resume), kept in the file until typed.
	heldHook func(*Pane)
	// heldDurable reports whether the owner's held file holds the pane's
	// held mail as of its last write (ini-kbpo). nil: no held file.
	heldDurable func() bool
	sendAfter   bool // Only read or written under sendMu.
	sendUnread  bool // sendOrigin.Unread of the send being typed; under sendMu.
	byHand      bool // The send being typed is a person's paste. Guarded by sendMu.
	// sending is the message the send path is typing: a hold inside the send
	// points at it, and so keeps its sender and receipt. Under mu.
	sending *Message
	// readyWaiters run once the startup gate opens (whenReady, ini-kbpo).
	// Under mu.
	readyWaiters map[string]func()
	sendWaited   bool // a caller waits on the verdict of the send being typed (setSendWaited)
	heldTyping   *QueuedMessage
	heldBox      *heldEntry  // the text in the box, as the held file has it
	codexBoxSeen atomic.Bool // A restart creates a new pane with no observed composer.
	// boxWaitSince is when an agent pane's input box began to read neither
	// empty, busy, nor at a dialog; zero while it does (emptyBoxHoldBound).
	// Under mu.
	boxWaitSince time.Time
	// dialogSince is since when a dialog is up (noteDialogWait).
	dialogSince time.Time
	heldInHand  []QueuedMessage

	// Do-not-disturb (dnd.go): while set, sends wait on messageQueue.
	// Memory only, never saved. dndSince is when it went on, dndUntil when
	// its timer ends (zero: no timer, it ends at turn end). Guarded by mu.
	dnd      bool
	dndSince time.Time
	dndUntil time.Time
	// dndUntilOff is a hold with no end but dnd off or super's break: turn
	// ends and timers do not end it (ini-pt3j).
	dndUntilOff bool

	// Typing hold (typing_hold.go): when the operator last typed here, the
	// FIFO of messages waiting for a quiet gap, how many wait, and the clock.
	operatorKeys    atomic.Uint64 // Edits forwarded to the pane, excluding keys still on hold.
	lastOperatorKey atomic.Int64
	hold            holdLine
	heldCount       atomic.Int32
	holdClk         holdClock

	// Each sender's newest message (same_again.go), under a lock of its own.
	newest atomic.Pointer[newestMail]
}

// Region defines a rectangular area on screen (outer bounds including border).
type Region struct {
	X, Y, W, H int
}

// InnerSize returns the renderable content area (full width, minus 1 row for bottom ribbon).
func (r Region) InnerSize() (cols, rows int) {
	cols = r.W
	rows = r.H - 1
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	return
}

// TerminalSize returns the tile's visible columns and content rows. The
// terminal behind a tile can be taller than this viewport.
func (r Region) TerminalSize() (cols, rows int) {
	cols = r.W
	rows = r.H - 2
	if cols < 1 {
		cols = 1
	}
	if rows < 1 {
		rows = 1
	}
	return
}

// At 49 columns a 600-character paste left Claude's box cut off at nine
// rows and submitted at ten. Keep sizing separate from the send guard:
// shortPaneRows is about reading a terminal that is already small.
const (
	minTileRows           = 10
	shortTileTerminalRows = 40
	offscreenCols         = 80
)

func exactTerminalRows(rows int) int {
	if rows < minTileRows {
		return shortTileTerminalRows
	}
	return rows
}

// inheritViewport runs on main before the replacement starts reading. A
// viewer may own the PTY size even when this window still has an old region.
func (p *Pane) inheritViewport(old *Pane) {
	p.region = old.region
	p.modeRows.Store(old.modeRows.Load())
	if req := old.pendingResize; req != nil {
		p.resizeFromMainLoop(req[0], req[1])
		return
	}
	// A resize may have landed while the new process was spawning.
	cols, rows := old.emuSize()
	if cols > 0 && rows > 0 && (cols != p.lastEmuCols || exactTerminalRows(rows) != p.lastEmuRows) {
		if tileRows := int(p.modeRows.Load()); tileRows > 0 {
			p.resizeFromMainLoop(tileRows, cols)
		} else {
			p.ResizeExact(rows, cols)
		}
	}
}

// PaneConfig describes how to launch a pane's process.
type PaneConfig struct {
	OutputActivity   bool     // Unrecognised, untyped command. Keep delivery settings and use PTY recency for activity.
	Name             string   // Display name (role name).
	Command          []string // Command + args. Empty means use $SHELL.
	Dir              string   // Working directory. Empty means inherit.
	Env              []string // Extra env vars (KEY=VALUE). TERM is always set.
	AgentType        string   // Semantic agent type: claude-code (default), codex, or generic.
	NoBracketedPaste bool     // Final resolved injection mode. True uses typed input instead of bracketed paste.
	BeadsEnabled     bool     // When false, skip bead detection (detectBeadClaim, detectCompletion, detectStall).
	SubmitKey        string   // Key sequence to submit input: "enter" (default) or "ctrl+enter".
}

// NewPane creates a terminal pane running the configured command (or $SHELL).
func NewPane(cfg PaneConfig, rows, cols int) (*Pane, error) {
	reqRows, items := rows, processStripItems(cfg.Name)
	rows = exactTerminalRows(rows - stripHeight(items, rows, cols))
	emu := vt.NewSafeEmulator(cols, rows)
	agentType := cfg.AgentType
	if agentType == "" {
		agentType = config.AgentTypeClaudeCode
	}
	// A Codex seat starts only with its identity guard (codex_guard.go).
	if config.NormalizeAgentType(agentType) == config.AgentTypeCodex {
		argv, err := guardCodexSeat(cfg)
		if err != nil {
			return nil, err
		}
		cfg.Command = argv
	}
	submitKey := cfg.SubmitKey
	if submitKey == "" {
		submitKey = config.DefaultSubmitKey(agentType)
	}

	cmd := buildPaneCmd(cfg, rows, cols)

	ptmx, err := xpty.NewPty(cols, rows)
	if err != nil {
		return nil, fmt.Errorf("create pty: %w", err)
	}
	if err := ptmx.Start(cmd); err != nil {
		ptmx.Close()
		return nil, fmt.Errorf("start command: %w", err)
	}
	// The child holds the slave now; the parent's copy would keep the master
	// from ever hanging up when the child exits (ini-dyv, pane_tty.go).
	releaseParentSlave(ptmx, cfg.Name)

	// Determine the JSONL session directory for this pane.
	// Standard Claude: ~/.claude/projects/<encoded-cwd>/
	// CCS: $CLAUDE_CONFIG_DIR/projects/<encoded-cwd>/
	// None for a seat known to run another engine: a Claude seat may have run
	// in the folder, and its transcripts are not this seat's.
	jsonlDir, jsonlRealDir := "", ""
	if cfg.Dir != "" && KeepsClaudeTranscript((&Pane{cfg: cfg, agentType: agentType}).Engine()) {
		jsonlDir = sessionDirFor(cfg.Dir)
		jsonlRealDir = paneRealSessionDir(cfg.Name, cfg.Dir)
	}

	// Cache PID at creation time so it can be read without locking cmd.Process.
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}

	p := &Pane{
		cfg:  cfg,
		name: cfg.Name,

		ptmx:        ptmx,
		cmd:         cmd,
		pid:         pid,
		emu:         emu,
		lastEmuCols: cols, lastEmuRows: rows, // emuSize fallback before the first locked read (ini-psjt)
		alive:            true,
		visible:          true,
		activity:         StateIdle,
		jsonlDir:         jsonlDir,
		jsonlRealDir:     jsonlRealDir,
		dedupEvents:      newDedup(),
		agentType:        agentType,
		noBracketedPaste: cfg.NoBracketedPaste,
		submitKey:        submitKey,
		attn:             &attentionSignal{},
	}

	p.watchCursor() // before Start, like the handler below
	// Wire tier-1 attention detection (ini-2x8.2) BEFORE Start() spins up
	// readLoop. Registering an OSC handler mutates the emulator's handler map,
	// which Write reads -- doing it on a pane that is already reading is a data
	// race, not just a timing question.
	registerAttentionOSC(p)

	// Recording (ini-pqdy.2): nil unless the session started with it on.
	p.adoptStrip(items, reqRows, cols)
	p.rec = openPaneRecorder(cfg.Name, cols, rows)

	return p, nil
}

// NewParkedPane builds a pane in the suspended state WITHOUT starting a
// process: no fork, no PTY, no goroutines — construction cost is one emulator
// allocation. It is byte-for-byte the state parkPaneSuspended leaves behind
// (suspended=true, activity=StateSuspended, dead child), so every existing
// wake path — queued message, keystroke, `initech resume` — works on it
// unchanged via resumePane, which replaces the pane wholesale.
//
// Used at launch for agents whose suspension was persisted across the restart
// and for agents deferred by the spawn stagger. Cannot fail: there is nothing
// to exec.
func NewParkedPane(cfg PaneConfig, rows, cols int) *Pane {
	reqRows, items := rows, processStripItems(cfg.Name)
	rows = exactTerminalRows(rows - stripHeight(items, rows, cols))
	emu := vt.NewSafeEmulator(cols, rows)
	agentType := cfg.AgentType
	if agentType == "" {
		agentType = config.AgentTypeClaudeCode
	}
	submitKey := cfg.SubmitKey
	if submitKey == "" {
		submitKey = config.DefaultSubmitKey(agentType)
	}
	p := &Pane{
		cfg:         cfg,
		name:        cfg.Name,
		emu:         emu,
		lastEmuCols: cols, lastEmuRows: rows, // emuSize fallback before the first locked read (ini-psjt)
		alive:            false,
		visible:          true,
		suspended:        true,
		activity:         StateSuspended,
		dedupEvents:      newDedup(),
		agentType:        agentType,
		noBracketedPaste: cfg.NoBracketedPaste,
		submitKey:        submitKey,
		attn:             &attentionSignal{},
	}
	p.adoptStrip(items, reqRows, cols)
	return p
}

// Start launches the pane's background goroutines (PTY reader, response loop,
// JSONL watcher). Must be called after safeGo and eventCh are wired. If safeGo
// is nil, falls back to bare goroutine launches.
func (p *Pane) Start() {
	p.startTerminal()
	p.startJournal()
}

// A Codex resume can exit before it opens the conversation. Run just the
// terminal until the wake knows which process will own the pane and mail.
func (p *Pane) startTerminal() {
	p.startedAt = time.Now()
	p.startLoop(p.readLoop)
	p.startLoop(p.responseLoop)
}

func (p *Pane) startJournal() {
	if p.jsonlDir != "" {
		p.startLoop(p.watchJSONL)
	}
}

func (p *Pane) startLoop(fn func()) {
	launch := p.safeGo
	if launch == nil {
		launch = func(fn func()) { go fn() }
	}
	p.goWg.Add(1)
	launch(func() { defer p.goWg.Done(); fn() })
}

func (p *Pane) readLoop() {
	buf := make([]byte, 32*1024) // Match PTY buffer size for fewer syscalls.
	for {
		n, err := p.ptmx.Read(buf)
		if n > 0 {
			p.outputPending.Store(true)
			data := buf[:n]

			// Recording first, exactly as read (ini-pqdy.2). Copies and
			// queues; never blocks this loop. No-op when recording is off.
			p.rec.Output(data)
			// The efficiency rig's delivery probe (ini-pqdy.4); one atomic
			// load when no send carrying a marker is in flight.
			p.checkPerfMarker(data)

			p.mu.Lock()
			p.lastOutputTime = time.Now()
			p.activeRunBytes += int64(n)
			p.mu.Unlock()

			// Self-measurement (ini-pqdy.1): bytes read and time in emu.Write.
			// The clock starts AFTER renderMu is held, so the figure is the
			// write itself and not the wait for the render loop to let go.
			if perfExtras() {
				p.perfBytes.Add(int64(n))
			}
			p.renderMu.Lock()
			var w0 time.Time
			if perfExtras() {
				w0 = time.Now()
			}
			p.emu.Write(data)
			p.markFrameChanged()
			if perfExtras() {
				p.perfEmuNs.Add(int64(time.Since(w0)))
			}
			p.checkAltScreenTransition()
			p.outputPending.Store(false)
			p.renderMu.Unlock()

			// Re-deliver any sends that were deferred while a modal was open,
			// now that the latest output is on screen and the modal may have
			// closed (ini-7txh). Cheap no-op when the queue is empty.
			p.maybeDrainModalQueue()
			p.startBoxTend()

			// Tee to network sink if connected. AFTER emu.Write, so this
			// chunk is on window 1's screen before any window 2 sees it --
			// but the sink is synchronous in this loop body, so the NEXT
			// chunk waits behind it: a slow-but-alive window 2 holds window
			// 1's rendering of this pane for up to writeComplete's retry
			// bound (14s, multisink.go), a wedged one until the z8o
			// keepalive drops it (12s). The trade -- a late chunk over a
			// torn one -- is deliberate (ini-tk7z); per-writer async fan-out
			// is parked pending a design call.
			p.sinkMu.Lock()
			sink := p.networkSink
			p.sinkMu.Unlock()
			if sink != nil {
				sink.Write(data)
			}
		}
		if err != nil {
			p.mu.Lock()
			p.alive = false
			// A park sets the activity before its teardown closes the PTY, so
			// this exit can come after it (ini-7rd).
			if !p.suspended {
				p.activity = StateIdle
			}
			p.mu.Unlock()
			return
		}
	}
}

// responseLoop reads encoded sequences from the emulator (responses to
// DSR, DA, SendKey, etc.) and writes them to the PTY.
func (p *Pane) responseLoop() {
	buf := make([]byte, 256)
	for {
		n, err := p.emu.Read(buf)
		if n > 0 {
			// Never a blocking write here: readLoop writes the emulator's
			// replies to this pipe holding renderMu, so a reader that stops
			// reading on a stuck child freezes rendering (ini-7rd).
			p.writeInput(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// SendKey translates a tcell key event into a charmbracelet KeyPressEvent
// and sends it through the emulator, which encodes it for the PTY.
func (p *Pane) SendKey(ev *tcell.EventKey) {
	// A key with no encoding (Ctrl+Z, ini-ynix) is not input at all: nothing
	// is written and nothing is noted. handleKey already swallows it; this is
	// the second line, so a reordering there cannot revive the byte.
	kpe, ok := tcellKeyToUV(ev)
	if !ok {
		return
	}

	// Shift+Enter: write CSI-u encoded ESC[13;2u directly to the PTY in a
	// single atomic Write call. Claude Code's ink parser (parse-keypress.ts)
	// has a CSI_U_RE regex that decodes this as Shift+Enter, which inserts a
	// newline instead of submitting. The charmbracelet VT emulator doesn't
	// support kitty keyboard protocol, so we bypass it for this key combo.
	//
	// Claude Code assumes kitty keyboard is active based on TERM_PROGRAM
	// (inherited from the outer terminal). It sends CSI > 1 u to stdout,
	// which the emulator ignores, but the input parser still accepts CSI-u
	// sequences. The 50ms ESC disambiguation timeout in App.tsx means all 7
	// bytes must arrive in a single read() on stdin. A single ptmx.Write()
	// guarantees this for small writes on a PTY.
	if ev.Key() == tcell.KeyEnter && ev.Modifiers()&tcell.ModShift != 0 {
		p.operatorInput(operatorItem{typing: true, answersDialog: true, raw: []byte("\x1b[13;2u")})
		return
	}
	p.operatorInput(operatorItem{typing: true, answersDialog: true, key: kpe})
}

// SendPaste writes a bracketed paste marker to the PTY.
// On start=true it writes \x1b[200~ (paste start); on start=false it writes
// \x1b[201~ (paste end). The child process uses these delimiters to
// distinguish pasted content from typed keystrokes.
// No-op if the PTY is not open.
func (p *Pane) SendPaste(start bool) {
	if !p.hasPTY() {
		return
	}
	if start {
		p.operatorInput(operatorItem{typing: true, raw: []byte("\x1b[200~")})
	} else {
		p.operatorInput(operatorItem{typing: true, raw: []byte("\x1b[201~")})
	}
}

// FlushPaste hands the entire paste to the child as one write, wrapped in
// bracketed paste markers (unless noBracketedPaste is set). It returns at once.
func (p *Pane) FlushPaste(content []byte) {
	if len(content) == 0 || !p.hasPTY() {
		return
	}
	item := content
	if !p.noBracketedPaste {
		item = bracketedBody(string(content))
	}
	// One write, so nothing lands inside the paste. A send typing into this
	// pane holds it with the operator's keys, in arrival order, until its
	// Enter, so it never lands between a body and its Enter.
	p.operatorInput(operatorItem{typing: true, raw: item, paste: true})
}

// resizeSettleCount is the number of render frames to skip after a resize.
// One frame is insufficient: the child process needs to receive SIGWINCH,
// re-layout, and emit new-geometry output before the emulator content is valid.
const resizeSettleCount = 3

// resizeSettleDuration is the minimum wall-clock time to suppress content
// rendering after a resize, covering slow child redraws.
const resizeSettleDuration = 150 * time.Millisecond

// Resize updates the PTY and emulator dimensions to fit the given VISIBLE
// rows/cols. Resizes the PTY first so the child process receives the size
// change before the emulator buffer reorganizes. Holds renderMu across both
// operations to prevent readLoop from writing old-geometry PTY output into a
// new-geometry emulator buffer (ini-yah).
func (p *Pane) Resize(rows, cols int) {
	p.renderMu.Lock()
	defer p.renderMu.Unlock()
	p.resizeLocked(rows, cols)
}

// ResizeExact sizes the PTY and emulator to exactly rows x cols, with no
// scrollback growth factor. The 3x inflation exists so a LOCAL renderer can
// window scrolling content (see resizeLocked); a headless daemon has no
// renderer — its viewers do — and inflating there means the child paints its
// bottom rows (Claude's composer) at a height the viewer's true-sized
// emulator does not have: the input box vanished behind the hub's chrome
// (ini-ap3i, operator-observed 2026-08-15). Two emulators sharing one byte
// stream must share one size belief, and the viewer's is the true one.
func (p *Pane) ResizeExact(rows, cols int) {
	p.renderMu.Lock()
	defer p.renderMu.Unlock()
	rows, cols = p.clampResize(rows, cols)
	p.noteRequest(rows, cols, true)
	rows = exactTerminalRows(p.stripRows(rows, cols))
	p.modeRows.Store(0)
	if ptmx := p.ptyHandle(); ptmx != nil {
		ptmx.Resize(cols, rows)
	}
	p.emu.Resize(cols, rows)
	p.noteEmuSize(cols, rows)
	p.resizeSettleFrames = resizeSettleCount
	p.resizeSettleDeadline = time.Now().Add(resizeSettleDuration)
	p.lastAltScreen = p.emu.IsAltScreen()
}

// resizeLocked performs the actual PTY/emulator resize to fit the given
// VISIBLE rows/cols. Caller must hold renderMu.
//
// The emulator/PTY height is NOT simply the visible height: whether it gets
// inflated depends on the child's CURRENT screen mode, checked fresh here
// every call rather than cached, since a resize can itself be the trigger
// that needs to react to a mode that just changed (see
// checkAltScreenTransition).
//
// Below minTileRows both modes use the same 40-row terminal. Otherwise:
//
//   - Normal (non-alt-screen) child: inflate to effectiveEmuRows(rows) -- a
//     TALLER virtual screen so a live region (an AskUserQuestion modal, an
//     in-progress response) that exceeds the visible window renders into the
//     emulator in full rather than clipping. The render path windows the
//     bottom `rows` lines (pane_render live mode, contentOffset's bottom
//     anchor) and scrolling reveals the clipped top (ini-44hp).
//   - Alt-screen child (vim, htop, Claude Code's "tui":"fullscreen"): use the
//     visible rows, unmodified. An alt-screen child draws ABSOLUTELY
//     across whatever height it is told it has -- there is no bottom-anchor
//     to reveal a clipped portion the way there is for normal scrolling
//     content, so a 3x-inflated report can never fit a 1x visible window no
//     matter how the render path windows it. The child must be told the
//     truth (ini-y97).
func (p *Pane) resizeLocked(rows, cols int) {
	p.emu.Lock()
	defer p.emu.Unlock()
	p.resizeUnder(p.emu.Emulator, rows, cols)
}

// resizeUnder is the resize itself. Caller holds renderMu AND the emulator's
// write lock; e is the unlocked view (ini-psjt). The main loop reaches it
// through resizeFromMainLoop, which never waits for either lock; readLoop and
// the daemon reach it through resizeLocked, which does.
func (p *Pane) resizeUnder(e *vt.Emulator, rows, cols int) {
	// Bound the request on both axes before anything is sized from it
	// (ini-hup3 for columns, ini-41br for rows): an out-of-range count from a
	// resize control message otherwise flows straight into the emulator's
	// buffer, a makeslice panic or a multi-GB allocation in the process that
	// owns every agent's PTY.
	rows, cols = p.clampResize(rows, cols)
	p.modeRows.Store(int32(rows))
	p.noteRequest(rows, cols, false)
	// The strip takes its rows off every request applied here, whichever
	// window asked (D8), so the agent never draws under it.
	rows = p.stripRows(rows, cols)
	emuRows := exactTerminalRows(rows)
	if rows >= minTileRows && !e.IsAltScreen() {
		emuRows = effectiveEmuRows(rows)
	}
	p.resizeTerminal(e, emuRows, cols)
}

// resizeTerminal applies the final dimensions under both resize locks.
func (p *Pane) resizeTerminal(e *vt.Emulator, emuRows, cols int) {
	if ptmx := p.ptyHandle(); ptmx != nil {
		ptmx.Resize(cols, emuRows)
	}
	e.Resize(cols, emuRows)
	p.resizeSettleFrames = resizeSettleCount
	p.resizeSettleDeadline = time.Now().Add(resizeSettleDuration)
	p.lastAltScreen = e.IsAltScreen()
	p.noteEmuSize(cols, emuRows)
}

// resizeFromMainLoop is Resize for the UI main loop: it never waits on the
// pane (ini-psjt). A resize the pane cannot take right now -- its writer is
// wedged holding the emulator -- is remembered and retried at the top of every
// frame by applyPendingResize, and applied the moment the lock frees. Until
// then the pane keeps drawing its last frame; a wedged pane would not have
// repainted into the new size anyway.
func (p *Pane) resizeFromMainLoop(rows, cols int) {
	// A zero viewport means this window owns the pane but has no tile
	// for it. No strip or buffer-mode transition can consume its rows.
	if p.withScreenWrite(func(e *vt.Emulator) {
		if rows == 0 && cols == 0 {
			p.modeRows.Store(0)
			p.noteRequest(0, 0, true)
			p.resizeTerminal(e, shortTileTerminalRows, offscreenCols)
			return
		}
		p.resizeUnder(e, rows, cols)
	}) {
		p.pendingResize = nil
		return
	}
	p.pendingResize = &[2]int{rows, cols}
	p.noteScreenSkipped(time.Now(), "resize")
}

// applyPendingResize retries a resize the main loop could not apply. Main
// loop only.
func (p *Pane) applyPendingResize() {
	if p.pendingResize == nil {
		return
	}
	p.resizeFromMainLoop(p.pendingResize[0], p.pendingResize[1])
}

// checkAltScreenTransition detects a change in the child's alt-screen mode
// since the last check and, if one occurred, resizes the PTY/emulator to
// match (see resizeLocked): true visible dimensions on entry, the inflated
// scrollable-live-region height on exit. Called from readLoop after every
// PTY write, so the pane's own on-screen rectangle doesn't need to have
// changed -- the trigger is the child's rendering mode, not a layout event.
// Caller must hold renderMu (readLoop already does, around emu.Write).
//
// On ENTRY specifically, also clears scrollOffset/scrollAnchorLen (ini-i3v).
// Wheel input while alt-screen is active is forwarded to the child instead
// of mutating scrollOffset (see mouse.go), so scrollOffset cannot accumulate
// DURING alt-screen -- but a pane that was already mid-scrollback in normal
// mode before its child switched to alt-screen would otherwise carry that
// stale, invisible-during-alt-screen offset forward. Without this reset,
// exiting alt-screen would silently drop the pane into that stale scrollback
// position instead of resuming the live view.
func (p *Pane) checkAltScreenTransition() {
	nowAlt := p.emu.IsAltScreen()
	if nowAlt == p.lastAltScreen {
		return
	}
	if nowAlt {
		p.scrollOffset = 0
		p.scrollAnchorLen = 0
	}
	p.lastAltScreen = nowAlt
	if rows := int(p.modeRows.Load()); rows > 0 {
		p.resizeLocked(rows, p.emu.Width())
	}
}

// emuRowsGrowthFactor multiplies a pane's visible height to get its emulator
// height. 3x covers the confirmed worst case (a tall AskUserQuestion modal of
// ~25-30 rows in a 10-row pane) with headroom; see ini-44hp.
const emuRowsGrowthFactor = 3

// emuRowsCap bounds per-pane emulator memory regardless of visible height.
const emuRowsCap = 300

// emuColsCap bounds per-pane emulator width regardless of the requested column
// count, so a malicious or buggy resize can't panic (makeslice) or allocate
// unbounded memory in the emulator buffer (ini-hup3). Generous vs. real
// terminals (~80-400 cols) while keeping a width x height buffer tiny.
const emuColsCap = 1000

// clampResizeRequest bounds a resize request to [1, emuRowsCap] rows and
// [1, emuColsCap] columns, and reports whether it changed it (ini-41br). It
// is the one clamp every resize passes: the daemon's resize handler,
// ResizeExact and resizeUnder. Rows share emuRowsCap with the emulator's 3x
// growth, so neither the emulator nor the PTY is ever taller than it. A
// request above the cap is clamped, never refused: a viewer's own terminal
// can legitimately be tall.
func clampResizeRequest(rows, cols int) (int, int, bool) {
	r, c := rows, effectiveEmuCols(cols)
	if r < 1 {
		r = 1
	}
	if r > emuRowsCap {
		r = emuRowsCap
	}
	return r, c, r != rows || c != cols
}

// clampResize is clampResizeRequest for a pane, logging a clamped request
// once: a repeat of the request it last logged (the main loop's retry of a
// deferred resize) is not logged again. Caller holds renderMu.
func (p *Pane) clampResize(rows, cols int) (int, int) {
	r, c, clamped := clampResizeRequest(rows, cols)
	if clamped && p.lastClampedResize != [2]int{rows, cols} {
		p.lastClampedResize = [2]int{rows, cols}
		LogWarn("pane", "resize request clamped", "agent", p.name,
			"requested_rows", rows, "requested_cols", cols, "rows", r, "cols", c)
	}
	return r, c
}

// effectiveEmuCols clamps a requested column count to [1, emuColsCap].
func effectiveEmuCols(cols int) int {
	if cols < 1 {
		return 1
	}
	if cols > emuColsCap {
		return emuColsCap
	}
	return cols
}

// effectiveEmuRows returns the emulator/PTY height for a pane whose VISIBLE
// height is visibleRows. The emulator is grown to emuRowsGrowthFactor x the
// visible height (capped at emuRowsCap, and never smaller than the visible
// height) so the child renders its full live region into a scrollable buffer
// instead of clipping it to the small pane (ini-44hp).
func effectiveEmuRows(visibleRows int) int {
	if visibleRows < 1 {
		visibleRows = 1
	}
	emuRows := emuRowsGrowthFactor * visibleRows
	if emuRows > emuRowsCap {
		emuRows = emuRowsCap
	}
	if emuRows < visibleRows {
		emuRows = visibleRows
	}
	return emuRows
}

// ForwardMouse sends a mouse event to the emulator with pane-local content
// coordinates translated to emulator coordinates. The emulator silently
// drops the event if the child process hasn't enabled mouse reporting.
func (p *Pane) ForwardMouse(ev uv.MouseEvent) {
	p.operatorInput(operatorItem{answersDialog: true, mouse: ev})
}

// ForwardWheel translates pane-local content coordinates to emulator
// coordinates and sends a wheel event to a fullscreen child (ini-i3v): it
// owns and repaints its whole grid, so initech's job is to deliver the
// input, not interpret it. The emulator drops the event silently if the
// child never enabled mouse reporting.
func (p *Pane) ForwardWheel(lx, ly int, up bool, mods tcell.ModMask) {
	startRow, renderOffset := p.contentOffset()
	emuY := startRow + (ly - renderOffset)
	if emuY < 0 {
		emuY = 0
	}
	emuX := lx
	if emuX < 0 {
		emuX = 0
	}
	button := uv.MouseWheelUp
	if !up {
		button = uv.MouseWheelDown
	}
	p.ForwardMouse(uv.MouseWheelEvent{X: emuX, Y: emuY, Button: button, Mod: uvKeyMods(mods)})
}

// viewportRows is the number of agent rows visible above the list strip.
func (p *Pane) viewportRows() int {
	cols, rows := p.region.TerminalSize()
	return p.stripRows(rows, cols)
}

// maxScrollOffset returns the largest meaningful scrollOffset. Beyond this
// value the view window would extend past the top of the virtual buffer
// (scrollback + screen). The formula is scrollbackLen + emuHeight - termRows.
func (p *Pane) maxScrollOffset() int {
	var max int
	if p.withScreen(func(e *vt.Emulator) { max = p.maxScrollOffsetOn(e) }) {
		return max
	}
	return p.lastMaxScroll
}

// maxScrollOffsetOn is maxScrollOffset inside a withScreen region (ini-psjt).
// Remembers its answer for the non-blocking wrapper's fallback.
func (p *Pane) maxScrollOffsetOn(e *vt.Emulator) int {
	termRows := e.Height()
	if p.region.H > 0 {
		termRows = p.viewportRows()
	}
	max := maxScrollOffsetFor(e, termRows)
	p.lastMaxScroll = max
	return max
}

// applyScrollAnchor adjusts scrollOffset to compensate for new scrollback
// lines added since the user scrolled. Must be called before any cell drawing
// so the view window uses the corrected offset.
func (p *Pane) applyScrollAnchor() {
	p.withScreen(p.applyScrollAnchorOn)
}

// applyScrollAnchorOn is applyScrollAnchor inside a withScreen region.
func (p *Pane) applyScrollAnchorOn(e *vt.Emulator) {
	if p.scrollOffset > 0 && p.scrollAnchorLen > 0 {
		delta := e.ScrollbackLen() - p.scrollAnchorLen
		if delta > 0 {
			p.scrollOffset += delta
			p.scrollAnchorLen = e.ScrollbackLen()
		}
	}
	if max := p.maxScrollOffsetOn(e); p.scrollOffset > max {
		p.scrollOffset = max
	}
}

// contentOffset computes the mapping from screen-local content rows to
// emulator rows for bottom-anchored (non-alt-screen) content. A fullscreen child
// maps to the bottom of its terminal. In scrollback mode, startRow
// is the virtual row (scrollback + screen combined) of the view window top.
//
// Usage: emuRow = startRow + (screenRow - renderOffset)
func (p *Pane) contentOffset() (startRow, renderOffset int) {
	termRows := p.viewportRows()
	if p.withScreen(func(e *vt.Emulator) { startRow, renderOffset = p.contentOffsetOn(e, termRows) }) {
		return startRow, renderOffset
	}
	return p.lastStartRow, p.lastRenderOffset
}

// contentOffsetOn is contentOffset inside a withScreen region (ini-psjt).
// Anchor to the rows the renderer can draw above the strip. Using the full
// tile here clips the bottom of a scrolling terminal, including the prompt.
func (p *Pane) contentOffsetOn(e *vt.Emulator, termRows int) (startRow, renderOffset int) {
	defer func() { p.lastStartRow, p.lastRenderOffset = startRow, renderOffset }()
	if p.scrollOffset > 0 {
		return scrollbackViewTop(e, termRows, p.scrollOffset), 0
	}
	if e.IsAltScreen() {
		return max(0, e.Height()-termRows), 0
	}
	return max(0, drawnRows(e)-termRows), 0
}

// IsAlive returns whether the pane's shell process is still running.
func (p *Pane) IsAlive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.alive
}

// Name returns the pane's display name (role name).
func (p *Pane) Name() string {
	return p.name
}

// Host returns the hostname for this pane. Local panes always return "".
func (p *Pane) Host() string {
	return ""
}

// Emulator returns the pane's terminal emulator for cell-level access.
func (p *Pane) Emulator() *vt.SafeEmulator {
	return p.emu
}

// virtualCellOn returns the cell at virtual row vRow (scrollback + screen
// combined) from the unlocked emulator inside a withScreen/withEmulator
// region. vRow in [0, scrollbackLen) reads from scrollback; vRow in
// [scrollbackLen, scrollbackLen+emuRows) reads from the live screen buffer.
// The pointer aliases live emulator memory and is valid only inside the
// region (ini-wizq, ini-psjt).
func virtualCellOn(e *vt.Emulator, col, vRow int) *uv.Cell {
	scrollbackLen := e.ScrollbackLen()
	if vRow < scrollbackLen {
		return e.ScrollbackCellAt(col, vRow)
	}
	return e.CellAt(col, vRow-scrollbackLen)
}

// SubmitKey returns the configured submit key sequence for this pane.
func (p *Pane) SubmitKey() string { return p.submitKey }

// AgentType returns the configured semantic agent type for this pane.
func (p *Pane) AgentType() string { return p.agentType }

// SendText injects text into the pane using the harness-appropriate local
// delivery path. Claude panes use bracketed paste; raw-input panes like Codex
// write the body directly to the PTY and delay submit to avoid paste-burst
// suppression. The Codex ready-wait runs before acquiring sendMu so it does
// not block concurrent sends.
func (p *Pane) SendText(text string, enter bool) {
	p.sendText(text, enter, true, sendOrigin{})
}

// SendTextVerdict is SendText for a caller waiting on the answer (ini-69fy):
// it returns what the send learned about its own delivery.
func (p *Pane) SendTextVerdict(text string, enter bool) SendVerdict {
	return p.sendText(text, enter, true, sendOrigin{Waiting: true})
}

// SendTextFrom is SendText for a send whose sender is known.
func (p *Pane) SendTextFrom(text string, enter bool, o sendOrigin) {
	p.sendText(text, enter, true, o)
}

// SendTextVerdictFrom is SendTextVerdict for a send whose sender is known,
// which do-not-disturb judges (ini-x432).
func (p *Pane) SendTextVerdictFrom(text string, enter bool, o sendOrigin) SendVerdict {
	o.Waiting = true
	return p.sendNew(text, enter, o)
}

// SendOperatorText delivers text the operator produced (a paste from another
// window). It counts as typing and skips the quiet gap, but waits behind
// a message already being typed.
func (p *Pane) SendOperatorText(text string, enter bool) {
	p.sendText(text, enter, false, sendOrigin{From: operatorSender})
}

// sendText cleans the message (ini-47vy), delivers it and returns the
// verdict with the count removed. Cleaning here, before every hold, means a
// held or queued message is already clean and its verdict carries the count;
// sendPaneTextLocked cleans again before it types, for the queues filled
// without passing here. A body of only control characters is refused.
func (p *Pane) sendText(text string, enter, hold bool, o sendOrigin) SendVerdict {
	clean, removed := cleanMessage(text)
	if clean == "" && removed > 0 {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: onlyControlsReason(removed), Removed: removed}
	}
	if openCodeEmpty(p.AgentType(), clean, enter) {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: openCodeEmptyReason, Removed: removed}
	}
	o.Msg = o.message(clean, enter)
	v := p.deliverClean(clean, enter, hold, o)
	if v.Outcome == DeliveryNotDelivered && v.Reason == codexUnreadable {
		v = p.waitForCodexComposer(clean, enter, o)
	}
	v.Removed = removed
	return v
}

// deliverClean delivers a cleaned message and returns the verdict. A message
// queued for a suspended pane reads delivered: the wake it triggers delivers
// the queue.
func (p *Pane) deliverClean(text string, enter, hold bool, o sendOrigin) SendVerdict {
	// A SLASH COMMAND THAT WOULD PASTE (ini-hoy) is refused before every hold
	// below: held or queued, it would paste later, the same silent no-op. The
	// operator's own paste (hold false) is typing, and is not judged.
	if hold {
		if why := p.slashPasteRefusal(text); why != "" {
			return SendVerdict{Outcome: DeliveryNotDelivered, Reason: why}
		}
	}
	if o.After && p.agentReader() == noAgentReader {
		return SendVerdict{Outcome: DeliveryNotDelivered, Reason: afterUnsupportedReason}
	}
	var broke bool
	p.mu.Lock()
	p.lastMessageReceived = time.Now()
	p.mu.Unlock()

	if v, queued := p.queueIfSuspended(text, enter, o); queued {
		return v
	}
	// DO-NOT-DISTURB (ini-x432): held on the queue, nothing typed. The
	// operator's paste (hold false) is typing, not a send, and goes in.
	if hold {
		if v, held := p.dndGate(text, enter, o, &broke); held {
			return v
		}
	}
	// STARTUP GATE (ini-i35w): a child that is still booting is not listening.
	// Claude with a --continue transcript renders for seconds and flushes
	// stdin at raw-mode entry, so text that lands early is eaten. Every caller
	// waits here, bounded. On expiry this DELIVERS ANYWAY with a loud log,
	// the ini-hbj4 contract: many callers pop a message from a queue first,
	// and refusing here would drop it. Callers with a sender waiting on the
	// answer check awaitStartupSettled themselves BEFORE calling this, and
	// refuse with nothing popped and nothing written.
	if err := p.awaitStartupSettled(); err != nil {
		LogWarn("send", "delivering into a pane that never settled after start (cap reached)",
			"pane", p.name, "err", err)
	}
	waitForCodexReadyIfNeeded(p)
	if hold {
		// TYPING HOLD: wait for the operator to pause before touching the
		// composer. The turn is held through delivery so held messages go in
		// order. A pane suspended while the message waited queues it instead.
		release := p.waitTypingHold()
		defer release()
		if v, queued := p.queueIfSuspended(text, enter, o); queued {
			return v
		}
		// Do-not-disturb set while the message waited holds it too.
		if v, held := p.dndGate(text, enter, o, &broke); held {
			return v
		}
	} else {
		if v, held := p.heldOperatorCall(func() SendVerdict {
			return p.deliverCleanLocked(text, enter, false, o)
		}); held {
			return v
		}
	}
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	return p.deliverCleanLocked(text, enter, hold, o)
}

// deliverCleanLocked runs under sendMu, including for a held viewer paste.
func (p *Pane) deliverCleanLocked(text string, enter, hold bool, o sendOrigin) SendVerdict {
	if !hold {
		p.operatorKeys.Add(1) // A viewer paste can now change the composer.
	}
	p.sendAfter, p.sendUnread, p.byHand = o.After, o.Unread, !hold
	defer func() { p.sendAfter, p.sendUnread, p.byHand = false, false, false }()
	defer p.setSending(o.message(text, enter))() // a hold inside the send points at it (ini-8rkg, ini-yjcy)
	p.setSendWaited(o.Waiting)
	defer p.setSendWaited(false)
	if !hold && !enter && p.agentReader() != noAgentReader {
		if f := p.readAgentFrame(); f.box && !f.dialog && !p.dialogLatched() {
			if p.writeBody(bracketedBody(text), "operator-paste") == childWritten {
				return SendVerdict{Outcome: DeliveryDelivered}
			}
			return SendVerdict{Outcome: DeliveryUnconfirmed, Reason: stoppedReadingVerdictReason}
		}
	}
	return sendPaneTextLocked(p, text, enter)
}

// queueIfSuspended queues a message for a suspended pane and wakes it,
// reporting whether the pane was suspended, and the refusal when its queue
// is at the cap (ini-pt3j): then nothing is queued and nothing woken.
func (p *Pane) queueIfSuspended(text string, enter bool, o sendOrigin) (SendVerdict, bool) {
	p.mu.Lock()
	suspended := p.suspended
	cb := p.onSuspendedMessage
	p.mu.Unlock()

	// SUSPENSION GUARD AT THE PRIMITIVE (ini-g7fl). A suspended pane's
	// process is gone and its PTY is closed; writing there is silent loss.
	// The guard lived only in the IPC handler, and three other entry points
	// (forward_send, the daemon's two send sites) called this primitive
	// directly -- window-2 and cross-machine sends to a suspended agent
	// vanished with success reported upstream (ini-9imx, measured). Guarding
	// HERE means every present and future caller inherits queue-on-suspended
	// without knowing suspension exists: structural, not per-caller vigilance.
	if suspended {
		v := p.queueForWake(text, enter, o)
		if v.Outcome == DeliveryNotDelivered {
			return v, true
		}
		// Resume-on-message, via the callback the TUI wires at pane
		// creation/adoption -- the pane cannot resume itself (respawn needs
		// TUI state), and entry points must not each remember to trigger it.
		if cb != nil {
			cb(p)
		}
		return v, true
	}
	return SendVerdict{}, false
}

// ErrPaneStillStarting reports an agent that has not settled since its
// process started. A sender-facing entry point that gets it refuses the send
// and writes nothing to the pane.
var ErrPaneStillStarting = errors.New("not delivered — agent still starting")

// ErrPaneNotRunning reports an agent whose process is not running: stopped
// by initech, or exited on its own (ini-2s7q). A sender-facing entry point
// that gets it refuses the send and writes nothing; the CLI matches the
// prefix, as it does ErrPaneStillStarting's.
var ErrPaneNotRunning = errors.New("not delivered — agent not running")

// notRunningReason is the refusal for a send to this pane when its process is
// not running, or nil when a send can go ahead (ini-2s7q).
//
// Only a process that is gone is refused. A starting pane is alive from the
// fork in NewPane; a slow one stays alive; a suspended one (including a pane
// parked by the spawn stagger) is not refused, because a send wakes it.
// Callers read this on the main goroutine together with the suspended check:
// parkPaneSuspended runs there too and sets alive=false and suspended=true in
// one action, so a pane being suspended is never seen half-parked.
func (p *Pane) notRunningReason() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.alive || p.suspended {
		return nil
	}
	if p.closed {
		return fmt.Errorf("%w: agent %s is stopped; start it with initech start %s", ErrPaneNotRunning, p.name, p.name)
	}
	return fmt.Errorf("%w: agent %s has exited; restart it with initech restart %s", ErrPaneNotRunning, p.name, p.name)
}

// startupGateWindow bounds when a pane counts as starting. Past it, a pane
// still producing output is busy, not booting, and a send to a busy agent is
// the submit belt's business, never a reason to wait here.
const startupGateWindow = 60 * time.Second

// The gate's own clock, the wake drain's values by default (ini-hbj4).
// Atomic only so a test can shorten them (setSettleClock) while a drain on
// another goroutine reads them; nothing in production writes.
var startupSettleStableNS, startupSettleCapNS atomic.Int64

func init() { setSettleClock(resumeQuiesceStable, StartupSettleBound) }

// settleStable is how long a starting child must be quiet to read settled.
func settleStable() time.Duration { return time.Duration(startupSettleStableNS.Load()) }

// settleCap is the longest a send waits for a starting child to settle.
func settleCap() time.Duration { return time.Duration(startupSettleCapNS.Load()) }

// setSettleClock sets the gate's clock: tests only.
func setSettleClock(stable, cap time.Duration) {
	startupSettleStableNS.Store(int64(stable))
	startupSettleCapNS.Store(int64(cap))
}

// StartupSettleBound is the longest a send, or a send_ready query, waits for
// a booting agent to settle before answering. Exported so a CLI client sets
// its own deadline from the server's number rather than a copy of it: a
// client that gives up first reads silence as "go ahead" (ini-i35w, qa2).
const StartupSettleBound = resumeQuiesceCap

// awaitStartupSettled waits, once per pane, for the child to go quiet after
// it starts, by the same rule the wake drain uses (ini-hbj4: produced first
// output is not accepting input). Once seen settled the gate is open for
// good, so ordinary sends to an agent mid-turn are never delayed by it.
func (p *Pane) awaitStartupSettled() error {
	// These readers check the actual composer under sendMu, including startup menus.
	if p.agentReader() != noAgentReader {
		return nil
	}
	p.mu.Lock()
	settled := p.startupSettled
	started := p.startedAt
	p.mu.Unlock()
	if settled || !p.hasPTY() {
		return nil // no live child to wait for: the send path reports that itself
	}
	if started.IsZero() || time.Since(started) >= startupGateWindow ||
		waitForQuiescence(p.LastOutputTime, settleStable(), settleCap(), nil) {
		p.mu.Lock()
		p.startupSettled = true
		p.mu.Unlock()
		p.runReadyWaiters() // a watch line waiting in STARTING (ini-kbpo)
		return nil
	}
	return fmt.Errorf("%w: %s started %s ago and has not gone quiet for %s; resend when it is ready",
		ErrPaneStillStarting, p.name, time.Since(started).Round(time.Second), settleStable())
}

// WakeOnStreamInput is the remote twin of wakeSuspendedPaneFromKeystroke's
// swallow-and-wake: input arriving over a window stream at a suspended pane
// is a WAKE GESTURE, not text — the process is gone and its PTY is closed,
// so writing would be silent loss, and delivering the bytes post-wake would
// forge input the operator aimed at a parked pane, not at whatever prompt
// the respawned process shows. Returns true when the input was consumed as
// a gesture; the pump must not write it anywhere.
func (p *Pane) WakeOnStreamInput() bool {
	p.mu.Lock()
	suspended := p.suspended
	cb := p.onSuspendedMessage
	p.mu.Unlock()
	if !suspended {
		return false
	}
	if cb != nil {
		cb(p)
	}
	return true
}

// SetOnSuspendedMessage wires the resume-on-message trigger (ini-g7fl). Called
// by the TUI when it adopts a pane; fired (on the caller's goroutine) when a
// message arrives for a suspended pane, after the message is safely queued.
func (p *Pane) SetOnSuspendedMessage(fn func(*Pane)) {
	p.mu.Lock()
	p.onSuspendedMessage = fn
	p.mu.Unlock()
}

// sendSubmitKey sends the appropriate submit key sequence to an emulator
// based on the configured submit key. Default ("" or "enter") sends Enter.
// "ctrl+enter" sends Ctrl+Enter for agents like Codex that use it for submit.
func sendSubmitKey(emu *vt.SafeEmulator, key string) {
	switch key {
	case "ctrl+enter":
		emu.SendKey(uv.KeyPressEvent(uv.Key{Code: uv.KeyEnter, Mod: uv.ModCtrl}))
	default:
		emu.SendKey(uv.KeyPressEvent(uv.Key{Code: uv.KeyEnter}))
	}
}

// emulatorBottomTextBlocking joins the bottom lines of the screen, WAITING for
// the emulator's lock. For the send path, which should wait for the screen.
// Never the main loop: see screen_read.go, and the allowlist in
// lock_discipline_test.go that names every caller of this function.
func emulatorBottomTextBlocking(emu *vt.SafeEmulator, lines int) string {
	return bottomTextFromRows(emuRowsBlocking(emu), lines)
}

// emuRowsBlocking reads every row of the screen, WAITING for the emulator's
// lock. Same contract as emulatorBottomTextBlocking; the main loop reads
// through tryScreenRows instead.
func emuRowsBlocking(emu *vt.SafeEmulator) []string {
	cols := emu.Width()
	height := emu.Height()
	rows := make([]string, height)
	for y := 0; y < height; y++ {
		// RowText copies the row under a single lock, so this cannot observe
		// a torn cell from a concurrent readLoop write (ini-wizq).
		rows[y] = emu.RowText(y, cols)
	}
	return rows
}

// bottomTextFromRows joins the last lines of a screen, trailing spaces
// trimmed, one row per line.
func bottomTextFromRows(rows []string, lines int) string {
	if lines <= 0 || lines > len(rows) {
		lines = len(rows)
	}
	var buf strings.Builder
	for _, row := range rows[len(rows)-lines:] {
		buf.WriteString(strings.TrimRight(row, " "))
		buf.WriteByte('\n')
	}
	return buf.String()
}

func isCodexReadyPrompt(text string) bool {
	normalized := strings.ToLower(text)
	normalized = strings.ReplaceAll(normalized, "’", "'")
	for _, pattern := range codexNotReadyPromptPatterns {
		if strings.Contains(compactPromptText(normalized), compactPromptText(pattern)) {
			return false
		}
	}

	lines := strings.Split(normalized, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		for _, prompt := range []string{"›", ">"} {
			if line == prompt {
				return true
			}
			if strings.HasPrefix(line, prompt+" ") {
				rest := strings.TrimSpace(strings.TrimPrefix(line, prompt))
				if rest == "" {
					return true
				}
				if rest[0] >= '0' && rest[0] <= '9' {
					return false
				}
				return true
			}
		}
		return false
	}
	return false
}

func isCodexTrustPrompt(text string) bool {
	normalized := strings.ToLower(text)
	normalized = strings.ReplaceAll(normalized, "’", "'")
	for _, pattern := range codexTrustPromptPatterns {
		if !strings.Contains(compactPromptText(normalized), compactPromptText(pattern)) {
			return false
		}
	}
	return true
}

func compactPromptText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, text)
}

func (p *Pane) isCodexReadyForSend() bool {
	p.mu.Lock()
	alive := p.alive
	lastOutput := p.lastOutputTime
	agentType := p.agentType
	p.mu.Unlock()
	if !alive {
		return false
	}
	if agentType == config.AgentTypeOpenCode {
		ready, _ := p.openCodeReady()
		return ready
	}
	if paneUsesCodexScreenActivity(agentType) {
		// Codex's idle prompt animates, so the byte-silence gate below never
		// opens for it and every direct send would wait out codexReadyTimeout
		// (ini-lnnk). The screen signature IS the ready check: composer at
		// rest, no Working line, no startup screen.
		if p.codexQuestionOpen() {
			return false // the box below a question reads free, and is not
		}
		p.renderMu.Lock()
		rows := emuRowsBlocking(p.emu)
		p.renderMu.Unlock()
		if state, ok := codexScreenSignature(rows); ok {
			return state == StateIdle
		}
		// No 0.154.0 signature on screen: the legacy rule (byte silence, then
		// the last-line composer check, which also accepts a plain ">").
	}
	if time.Since(lastOutput) < ptyIdleTimeout {
		return false
	}

	p.renderMu.Lock()
	text := emulatorBottomTextBlocking(p.emu, p.emu.Height())
	p.renderMu.Unlock()
	return isCodexReadyPrompt(text)
}

func (p *Pane) waitForCodexReady(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	trustAccepted := false
	var readySince time.Time
	for {
		var ready bool
		if p.AgentType() == config.AgentTypeOpenCode {
			var poll bool
			ready, poll = p.openCodeReady()
			if !poll {
				return false
			}
		} else {
			p.renderMu.Lock()
			text := emulatorBottomTextBlocking(p.emu, p.emu.Height())
			p.renderMu.Unlock()
			if !trustAccepted && isCodexTrustPrompt(text) && p.hasPTY() {
				p.writeInput([]byte("\r"))
				trustAccepted = true
			}
			ready = p.isCodexReadyForSend()
		}
		if ready {
			if readySince.IsZero() {
				readySince = time.Now()
			} else if time.Since(readySince) >= codexReadyStableDuration {
				return true
			}
		} else {
			readySince = time.Time{}
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(codexReadyPollInterval)
	}
}

// GetRegion returns the pane's screen region.
func (p *Pane) GetRegion() Region {
	return p.region
}

// SetNetworkSink sets the writer that receives a copy of all PTY output.
// Used by the daemon to stream bytes to a connected client. The sink
// receives each chunk after the emulator has it, and readLoop blocks on the
// sink before reading the next chunk: a slow sink delays window 1's NEXT
// frame of this pane by up to writeComplete's bound (14s, multisink.go). It
// never tears or reorders what window 1 shows (ini-tk7z).
func (p *Pane) SetNetworkSink(w io.Writer) {
	p.sinkMu.Lock()
	p.networkSink = w
	p.sinkMu.Unlock()
}

// ClearNetworkSink removes the network sink. Safe to call if no sink is set.
func (p *Pane) ClearNetworkSink() {
	p.sinkMu.Lock()
	p.networkSink = nil
	p.sinkMu.Unlock()
}

// Visible returns whether the pane is included in the current layout.
// Hidden panes keep their emulator running at their last visible size.
func (p *Pane) Visible() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.visible
}

// SetVisible controls whether the pane appears in the layout.
// Hiding a pane does not stop its process or resize its emulator.
func (p *Pane) SetVisible(v bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.visible = v
}

// IsSuspended returns whether the pane has been stopped by the auto-suspend
// policy. A suspended pane is distinct from dead (crashed) and will
// auto-resume when a message arrives.
func (p *Pane) IsSuspended() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.suspended
}

// SetSuspended marks the pane as suspended or resumed by the auto-suspend
// policy.
func (p *Pane) SetSuspended(v bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.suspended = v
}

// IsProtected reports whether the operator has protected this pane from
// auto-suspension. Protected panes are always kept running.
func (p *Pane) IsProtected() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.protected
}

// SetProtected marks the pane as protected (true) or unprotected (false).
func (p *Pane) SetProtected(v bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.protected = v
}

// SessionDesc returns the session description extracted from Claude's cursor row.
func (p *Pane) SessionDesc() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessionDesc
}

// effectiveBeadsLocked is the pane's bead as every reader sees it: the
// override when one is in force, else the bead derived from bd (ini-wra.1).
// The returned slice is the caller's. p.mu must be held.
func (p *Pane) effectiveBeadsLocked() (ids []string, title string) {
	if p.overrideLocked() {
		if len(p.beadIDs) == 0 {
			return nil, ""
		}
		return append([]string(nil), p.beadIDs...), p.beadTitle
	}
	if p.derivedBead == "" {
		return nil, ""
	}
	return []string{p.derivedBead}, p.derivedTitle
}

// overrideLocked reports whether an override is in force: a bead set by
// initech bead (or assign, deliver, the journal detector), or the no-bead
// marker, which the dispatcher said. p.mu must be held.
func (p *Pane) overrideLocked() bool {
	return len(p.beadIDs) > 0 || p.noBeadWork != ""
}

// primaryBeadLocked is the effective primary bead, or "". p.mu must be held.
func (p *Pane) primaryBeadLocked() string {
	ids, _ := p.effectiveBeadsLocked()
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// BeadID returns the first (primary) bead ID, or empty string.
func (p *Pane) BeadID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.primaryBeadLocked()
}

// BeadIDs returns all the pane's bead IDs: the override's, or the derived one.
func (p *Pane) BeadIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	ids, _ := p.effectiveBeadsLocked()
	return ids
}

// BeadTitle returns the title of the primary bead, or empty string.
func (p *Pane) BeadTitle() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, title := p.effectiveBeadsLocked()
	return title
}

// BeadStale reports whether the bead shown is a derived one that bd could not
// refresh at the last poll. An override is never stale: it does not come
// from bd.
func (p *Pane) BeadStale() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.beadStale && !p.overrideLocked() && p.derivedBead != ""
}

// DerivedBeadSince returns the derived bead, its updated_at in bd, and when
// it first became the pane's derived bead here; "" when there is none.
func (p *Pane) DerivedBeadSince() (id string, updatedAt, since time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.derivedBead, p.derivedUpdatedAt, p.derivedSince
}

// applyDerivedBeads applies one bd poll (ini-wra.1). answered false (bd
// failed or timed out) keeps the last derived bead and marks it stale; it
// never clears. An answer clears the mark and sets the derived bead, which
// the override, when set, still outranks.
func (p *Pane) applyDerivedBeads(beads []bdBead, answered bool, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cleanStoredBeadsLocked()
	if !answered {
		p.beadStale = true
		return
	}
	p.beadStale = false
	p.lastAnswer = p.lastAnswer[:0]
	for _, b := range beads {
		if b.Assignee == p.name && b.Status == "in_progress" {
			p.lastAnswer = append(p.lastAnswer, b)
		}
	}
	p.answeredOnce = true
	p.rederiveLocked(now)
	p.noteBeadStatusLocked(beads)
}

// noteBeadStatusLocked keeps, from the poll's answer, the status of each bead
// the pane shows and of its last-named one, for the ribbon's state icon
// (ini-z9t). A bead named after this poll has none until the next one.
func (p *Pane) noteBeadStatusLocked(beads []bdBead) {
	ids, _ := p.effectiveBeadsLocked()
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	if p.lastNamed != "" {
		want[p.lastNamed] = true
	}
	p.beadStatus = map[string]string{}
	for _, b := range beads {
		if want[b.ID] {
			p.beadStatus[b.ID] = b.Status
		}
	}
}

// BeadStatus is the bd status of the pane's primary bead as the last poll
// read it, "" when none was read (ini-z9t).
func (p *Pane) BeadStatus() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.beadStatus[p.primaryBeadLocked()]
}

// cleanStoredBeadsLocked keeps only ids in the override and the last-named
// memory (ini-5qf): a value stored with its title joined on, as initech bead
// stored them before, is cut to its id, and one with no id in it is dropped,
// each with one log line naming it. An override left with no id is cleared,
// and the pane is back on bd.
func (p *Pane) cleanStoredBeadsLocked() {
	var kept []string
	changed := false
	for _, b := range p.beadIDs {
		id := CutBeadID(b)
		if id != b {
			changed = true
			LogWarn("beads", "a stored bead was not an id; kept its id, or dropped it", "pane", p.name, "value", b, "kept", id)
		}
		if id != "" {
			kept = append(kept, id)
		}
	}
	if changed {
		p.beadIDs = kept // nil when no id is left: the override is gone, the pane is back on bd
	}
	if p.lastNamed != "" && !IsBeadID(p.lastNamed) {
		p.lastNamed = CutBeadID(p.lastNamed)
	}
}

// rederiveLocked sets the derived bead from the last answer bd gave, by the
// tie rule (deriveBead): the poll calls it with each answer, and a clear
// calls it so the last-named bead shows at once rather than at the next
// poll (ini-8xf).
func (p *Pane) rederiveLocked(now time.Time) {
	b, ok := deriveBead(p.name, p.lastAnswer, p.lastNamed)
	if !ok {
		if p.derivedBead != "" {
			p.derivedFrom = now
		}
		p.derivedBead, p.derivedTitle = "", ""
		p.derivedUpdatedAt, p.derivedSince = time.Time{}, time.Time{}
		return
	}
	if b.ID != p.derivedBead {
		p.derivedSince = now
		// The interval the session-bead record opens starts at the claim, not
		// at this poll (ini-wra.2): bd's updated_at as first seen. A missing
		// or future value falls back to the poll time.
		p.derivedFrom = now
		if !b.UpdatedAt.IsZero() && !b.UpdatedAt.After(now) {
			p.derivedFrom = b.UpdatedAt
		}
		if !p.overrideLocked() {
			// A new bead on the ribbon starts the idle-with-bead grace, as an
			// initech bead call does (ini-t42).
			p.beadAssignedAt = now
			p.idleBeadNotified = false
		}
	}
	p.derivedBead, p.derivedTitle, p.derivedUpdatedAt = b.ID, b.Title, b.UpdatedAt
}

// SetBead sets a single bead ID (backward compat). Pass "" to clear.
// When assigning a non-empty bead, resets the idle-with-bead grace window
// so the notification doesn't fire on stale lastOutputTime (ini-t42).
//
// A non-empty id is a manual override that wins over the bead derived from
// bd until it is cleared; "" clears it and returns the pane to the derived
// bead at once (ini-wra.1).
func (p *Pane) SetBead(id, title string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.noBeadWork = "" // Any bead registration, a clear included, ends the no-bead marker.
	p.overrideSince = time.Now()
	if id == "" {
		p.beadIDs = nil
		p.rederiveOnClearLocked()
	} else {
		p.beadIDs = []string{id}
		p.lastNamed = id
		p.beadAssignedAt = time.Now()
		p.idleBeadNotified = false
	}
	p.beadTitle = title
}

// SetBeads sets multiple bead IDs. Pass nil to clear.
// When assigning non-empty beads, resets the idle-with-bead grace window
// so the notification doesn't fire on stale lastOutputTime (ini-t42).
// Like SetBead, a non-empty set is an override and an empty one clears it.
func (p *Pane) SetBeads(ids []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.noBeadWork = ""
	p.overrideSince = time.Now()
	if len(ids) == 0 {
		p.beadIDs = nil
		p.rederiveOnClearLocked()
	} else {
		p.beadIDs = make([]string, len(ids))
		copy(p.beadIDs, ids)
		p.lastNamed = ids[0]
		p.beadAssignedAt = time.Now()
		p.idleBeadNotified = false
	}
	p.beadTitle = ""
}

// rederiveOnClearLocked re-derives the bead from bd's last answer when an
// override is cleared, so the pane returns at once to the bead the tie rule
// picks. Before any answer, or while bd is unreachable (stale), the pane
// keeps the value it has; nothing is guessed.
func (p *Pane) rederiveOnClearLocked() {
	if !p.answeredOnce || p.beadStale {
		return
	}
	p.rederiveLocked(time.Now())
}

// SetNoBeadWork marks the pane as working without a bead: the ribbon shows
// "no bead" and words (the first words of the dispatched message) instead of
// a bead. It replaces any bead the pane showed, and ends the way a bead does:
// the next SetBead/SetBeads, a clear included, removes it. It is never a bead
// id, so BeadID and BeadIDs stay empty while it is set.
func (p *Pane) SetNoBeadWork(words string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.beadIDs = nil
	p.beadTitle = ""
	p.overrideSince = time.Now()
	// The marker is said by the dispatcher, so it is an override too
	// (overrideLocked): it stands over any bead bd shows until the next
	// registration or clear.
	p.noBeadWork = words
}

// NoBeadWork returns the no-bead marker's words, or "" when none is set.
func (p *Pane) NoBeadWork() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.noBeadWork
}

// RecentEntries returns a copy of the recent JSONL entries ring buffer.
func (p *Pane) RecentEntries() []JournalEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	cp := make([]JournalEntry, len(p.journal))
	copy(cp, p.journal)
	return cp
}

// Activity returns the current activity state based on JSONL session tailing.
func (p *Pane) Activity() ActivityState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activityLocked()
}

func (p *Pane) activityLocked() ActivityState {
	// A quiet pane with text left in its input box is pending input
	// (ini-b5w); one with background work is background (ini-pi8p). Only an
	// idle pane: running, waiting, suspended and dead are stronger. Pending
	// outranks background: text stuck in the box needs the operator.
	if p.activity == StateIdle {
		if p.pendingInput != "" {
			return StatePendingInput
		}
		if p.currentWorkLocked().busy() {
			return StateBackground
		}
	}
	return p.activity
}

// SetWaitingInput marks the pane as blocked on the operator at the LIST-ONLY
// tier -- it appears in the needs-input list and stays silent.
//
// Silent is the default on purpose. The operator's standing rule is that a false
// chime is a defect, and that when a tier's confidence is in doubt the row
// renders while the chime stays quiet. Making the quiet tier the zero value
// means a detector has to opt IN to making noise, so a new detector added later
// cannot become audible by forgetting to say anything.
func (p *Pane) SetWaitingInput(preview string) {
	p.SetWaitingInputTier(preview, WaitingTierListOnly)
}

// SetWaitingInputTier marks the pane as blocked on the operator at an explicit
// tier. Idempotent on the timestamp: a detector that re-asserts the same open
// dialog every tick must not restart the wait clock, or the list's durations
// never advance and the 2-minute chime reminder never comes due. Only the FIRST
// call since the last clear sets waitingSince.
//
// preview and tier are refreshed on every call, so a detector that learns more
// later -- a screen scrape arriving after the edge signal, or a hook confirming
// what a heuristic guessed -- can upgrade the row without costing it the wait it
// has already accumulated.
func (p *Pane) SetWaitingInputTier(preview string, tier WaitingTier) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.waitingSince.IsZero() {
		p.waitingSince = time.Now()
	}
	p.waitingPreview = preview
	p.waitingTier = tier
}

// WaitingTierOf returns the tier of the current wait. Meaningless when the pane
// is not waiting.
func (p *Pane) WaitingTierOf() WaitingTier {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitingTier
}

// ClearWaitingInput marks the pane as no longer blocked on the operator.
// Safe to call when it was not waiting.
func (p *Pane) ClearWaitingInput() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waitingSince = time.Time{}
	p.waitingPreview = ""
	p.waitingTier = WaitingTierListOnly
	p.waitingModalSeen = false
}

// WaitingInput reports whether the operator is being waited on, since when, and
// what to show. since is zero exactly when waiting is false.
func (p *Pane) WaitingInput() (waiting bool, since time.Time, preview string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.waitingSince.IsZero(), p.waitingSince, p.waitingPreview
}

// ActiveRunStart returns when the current running streak began.
func (p *Pane) ActiveRunStart() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activeRunStart
}

// ActiveRunBytes returns bytes received during the current running streak.
func (p *Pane) ActiveRunBytes() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activeRunBytes
}

// LastMessageReceived returns when a message was last delivered to this pane.
func (p *Pane) LastMessageReceived() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastMessageReceived
}

// LastEventTime returns when an AgentEvent last fired for this pane.
func (p *Pane) LastEventTime() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastEventTime
}

// MemoryRSS returns the pane's last polled RSS in kilobytes.
// Returns 0 if the memory monitor has not yet polled or the process is dead.
func (p *Pane) MemoryRSS() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.memoryRSS
}

// setMemoryRSS updates the pane's cached RSS value. Called by the memory
// monitor goroutine.
func (p *Pane) setMemoryRSS(kb int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.memoryRSS = kb
}

// LastOutputTime returns the last time PTY output was received.
func (p *Pane) LastOutputTime() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastOutputTime
}

// InResumeGrace returns true if the pane is within the post-resume grace
// period. During this window the pane is exempt from auto-suspend and
// idle-with-bead notifications.
func (p *Pane) InResumeGrace() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return time.Now().Before(p.resumeGrace)
}

// SetResumeGrace sets the post-resume grace period expiration.
func (p *Pane) SetResumeGrace(until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.resumeGrace = until
}

// sessionDirFor is where Claude Code keeps the session transcripts of an agent
// working in dir: $CLAUDE_CONFIG_DIR/projects/<encoded dir>, ~/.claude when
// that is unset.
func sessionDirFor(dir string) string {
	configDir := os.Getenv("CLAUDE_CONFIG_DIR")
	if configDir == "" {
		home, _ := os.UserHomeDir()
		configDir = filepath.Join(home, ".claude")
	}
	return claude.ProjectDir(configDir, dir)
}

// realSessionDir is the session folder for dir's real path, "" when that is
// the folder sessionDirFor already names. Claude Code names the folder after
// the working directory it sees, the real path, so a pane folder reached
// through a symlink (every rig under /tmp on macOS) has its transcripts here.
// A dir that does not exist, or a symlink loop, is the error; resolving stops
// by itself on a loop.
func realSessionDir(dir string) (string, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if d := sessionDirFor(real); d != sessionDirFor(dir) {
		return d, nil
	}
	return "", nil
}

// paneRealSessionDir is realSessionDir for a starting pane: a folder that
// cannot be resolved logs one line and the pane reads the spelled folder alone.
func paneRealSessionDir(name, dir string) string {
	d, err := realSessionDir(dir)
	if err != nil {
		LogWarn("pane", "pane folder has no real path; its transcripts are looked for as spelled", "agent", name, "err", err)
	}
	return d
}

// NewestTranscript is the newest session transcript of an agent working in
// dir, "" for none: what a pane's session_file names, for a TUI too old to
// send it.
func NewestTranscript(dir string) string {
	realDir, _ := realSessionDir(dir)
	return newestJSONLIn(sessionDirFor(dir), realDir)
}

// containsArg returns true if flag appears exactly in args.
// shellQuoteArgs shell-quotes each element of args and joins them with spaces.
// Each argument is wrapped in single quotes with any embedded single-quote
// characters escaped as '"'"', making the result safe to pass to sh -c.
// This prevents shell injection when user-supplied values appear in args.
func shellQuoteArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		// Replace ' with '"'"' (end quote, literal single quote, reopen quote)
		// then wrap the whole thing in single quotes.
		quoted[i] = "'" + strings.ReplaceAll(a, "'", "'\"'\"'") + "'"
	}
	return strings.Join(quoted, " ")
}

func containsArg(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// removeArg returns a copy of args with all occurrences of flag removed.
func removeArg(args []string, flag string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if a != flag {
			out = append(out, a)
		}
	}
	return out
}

// ScrollUp moves the viewport up (into scrollback history) by n rows.
func (p *Pane) ScrollUp(n int) {
	p.markFrameChanged()
	p.scrollOffset += n
	read := p.withScreen(func(e *vt.Emulator) {
		if max := p.maxScrollOffsetOn(e); p.scrollOffset > max {
			p.scrollOffset = max
		}
		p.scrollAnchorLen = e.ScrollbackLen()
	})
	if !read && p.scrollOffset > p.lastMaxScroll {
		// Pane unreadable (ini-psjt): clamp to the last known bound, keep the
		// anchor; a wedged pane's scrollback is not growing.
		p.scrollOffset = p.lastMaxScroll
	}
}

// ScrollDown moves the viewport down (toward live output) by n rows.
// When scrollOffset reaches 0, the pane returns to live view.
func (p *Pane) ScrollDown(n int) {
	p.markFrameChanged()
	p.scrollOffset -= n
	if p.scrollOffset < 0 {
		p.scrollOffset = 0
	}
	// When returning to live edge, clear the anchor so auto-scroll resumes.
	if p.scrollOffset == 0 {
		p.scrollAnchorLen = 0
	}
}

// InScrollback returns true when the pane is viewing scrollback history.
func (p *Pane) InScrollback() bool {
	return p.scrollOffset > 0
}

// Close terminates the PTY, kills the process, and signals goroutines to exit.
func (p *Pane) Close() {
	p.beginClose()
	p.stopOnce.Do(p.stopChild)
	// Under sendMu, as closeOffMain does: a send in flight reads ptmx and emu,
	// and releasing them beside it was a data race (ini-tca). markClosing has
	// run, so that send ends at its next write or check and lets go promptly.
	// Close is never called on the main goroutine (the census holds that).
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	p.releaseOnce.Do(p.releaseTerminal)
}

// closeHoldingSendMu is Close for a caller that already holds sendMu.
func (p *Pane) closeHoldingSendMu() {
	p.beginClose()
	p.stopOnce.Do(p.stopChild)
	p.releaseOnce.Do(p.releaseTerminal)
}

// closeOffMain closes the pane from the main goroutine, which never waits on a
// pane (ini-7rd). The pane reads closed when this returns; stopping the child,
// which can take the busy grace or wait on a stuck write, runs on its own
// goroutine, and the terminal is released under sendMu, so a send in flight
// finishes on a live emulator. A send sees the close and ends, so it cannot
// hold the kill: stopping the child takes no lock.
func (p *Pane) closeOffMain() {
	p.beginClose()
	done := make(chan struct{})
	p.mu.Lock()
	p.teardown = done
	p.mu.Unlock()
	run := func() {
		defer close(done)
		p.stopOnce.Do(p.stopChild)
		p.sendMu.Lock()
		defer p.sendMu.Unlock()
		p.releaseOnce.Do(p.releaseTerminal)
	}
	if p.safeGo != nil {
		p.safeGo(run)
	} else {
		go run()
	}
}

// awaitTeardown waits for a closeOffMain to finish, at most d, and reports
// whether it did. A pane with none has nothing to wait for. A descendant that
// holds the terminal can keep a teardown from ever finishing, so a caller
// never waits unbounded.
func (p *Pane) awaitTeardown(d time.Duration) bool {
	p.mu.Lock()
	done := p.teardown
	p.mu.Unlock()
	if done == nil {
		return true
	}
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// beginClose makes the pane read closed. It never blocks.
func (p *Pane) beginClose() {
	// Signal watchJSONL and readLoop to exit.
	p.mu.Lock()
	p.alive = false
	p.closed = true
	p.mu.Unlock()
	// A send in flight ends, and nothing queued is written after this.
	p.markClosing()
}

// stopChild closes the PTY, stops the child and waits for the pane's
// goroutines. It may wait: the busy grace, or a descendant holding the terminal.
func (p *Pane) stopChild() {
	// Close PTY first so readLoop's ptmx.Read() errors out immediately.
	// (The field is nil'd at the END of Close, after goWg.Wait -- see below.)
	if p.ptmx != nil {
		p.ptmx.Close()
	}
	// Close only the emulator's input pipe writer so responseLoop's blocking
	// e.pr.Read() returns EOF and the goroutine exits. We must NOT call
	// emu.Close() here because it writes e.closed=true which races with
	// responseLoop's concurrent Read() that also checks e.closed. After
	// goWg.Wait() confirms responseLoop has exited, it is safe to call
	// emu.Close() without any concurrent reader.
	if p.emu != nil {
		if pw, ok := p.emu.InputPipe().(*io.PipeWriter); ok {
			pw.CloseWithError(io.EOF)
		}
	}
	// BUSY-ONLY GRACE (ini-ap3i, operator-decided 2026-08-15): a RUNNING
	// agent gets SIGTERM and up to 2s before the kill, so an in-flight child
	// command (a git push, a file write) can finish or die cleanly instead of
	// being orphaned mid-operation. IDLE agents — the overwhelmingly common
	// case at quit — keep the instant kill: Claude Code persists its
	// transcript incrementally, so there is nothing to save, and a blanket
	// grace would re-add the multi-second quit tax measured and removed the
	// same evening. If SIGTERM is unsupported (Windows) the grace is skipped
	// rather than waited out.
	//
	// THIS SIGNAL ERROR MEANS "CAPABILITY UNSUPPORTED", NOT "PROCESS DEAD",
	// and the distinction is why this site is correct while resumePane's was
	// not (ini-uop2). Reading the same error as liveness is what made every
	// Windows wake report a dead process; here the error only skips an
	// optional grace and the Kill/Wait below still run. Verified as intended,
	// unchanged by uop2, and deliberately NOT given a Windows grace path in
	// that bead.
	var waited chan struct{}
	if p.cmd != nil && p.cmd.Process != nil {
		if p.Activity() == StateRunning {
			if err := p.cmd.Process.Signal(syscall.SIGTERM); err == nil {
				waited = make(chan struct{})
				go func() { p.cmd.Wait(); close(waited) }() //nolint:errcheck
				select {
				case <-waited:
				case <-time.After(2 * time.Second):
				}
			}
		}
		p.cmd.Process.Kill() //nolint:errcheck // No-op if the grace already reaped it.
		if waited != nil {
			<-waited
		} else {
			p.cmd.Wait() //nolint:errcheck
		}
	}

	// Wait for all goroutines started by Start() to exit before touching
	// emu or ptmx fields, preventing data races detected by the race detector.
	p.goWg.Wait()
}

// releaseTerminal frees what a send reads: the emulator and the PTY field. A
// caller off the main goroutine holds sendMu, so no send is using them.
func (p *Pane) releaseTerminal() {
	p.endClosedBoxText()
	// readLoop has exited, so nothing records after this.
	closePaneRecorder(p.name, p.rec)
	// responseLoop has exited; safe to call emu.Close() now.
	if p.emu != nil {
		p.emu.Close()
	}
	// NIL THE PTY LAST (ini-g7fl), after every goroutine that read it has
	// exited: a closed-but-not-nil ptmx made later writes vanish into the
	// dead descriptor with the error discarded -- sendPaneTextLocked's
	// nil-guard existed and never fired (measured: queue=0, ptmx_nil=false,
	// message gone). With the field nil, any dead-pane write path that slips
	// past the suspension guard hits the explicit early-return instead of a
	// silent discard. This runs under sendMu, so no send is mid-way through it.
	p.ptyMu.Lock()
	p.ptmx = nil
	p.ptyMu.Unlock()
}

// tcellKeyToUV translates a tcell key event to a charmbracelet KeyPressEvent,
// or reports false for a key that must never reach a pane: Ctrl+Z, the
// terminal's suspend byte (ini-ynix).
func tcellKeyToUV(ev *tcell.EventKey) (uv.KeyPressEvent, bool) {
	if ev.Key() == tcell.KeyCtrlZ {
		return uv.KeyPressEvent{}, false
	}
	return keyEventToUV(ev), true
}

// keyEventToUV is tcellKeyToUV's mapping for every key a pane may receive.
func keyEventToUV(ev *tcell.EventKey) uv.KeyPressEvent {
	var mod uv.KeyMod
	if ev.Modifiers()&tcell.ModCtrl != 0 {
		mod |= uv.ModCtrl
	}
	if ev.Modifiers()&tcell.ModAlt != 0 {
		mod |= uv.ModAlt
	}
	if ev.Modifiers()&tcell.ModShift != 0 {
		mod |= uv.ModShift
	}

	switch ev.Key() {
	case tcell.KeyRune:
		r := ev.Rune()
		return uv.KeyPressEvent(uv.Key{Code: r, Text: string(r), Mod: mod})
	case tcell.KeyEnter:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyEnter, Mod: mod})
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyBackspace, Mod: mod})
	case tcell.KeyTab:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyTab, Mod: mod})
	case tcell.KeyBacktab:
		// Shift+Tab: tcell reports this as a distinct key, not Tab+Shift.
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyTab, Mod: mod | uv.ModShift})
	case tcell.KeyEscape:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyEscape, Mod: mod})
	case tcell.KeyUp:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyUp, Mod: mod})
	case tcell.KeyDown:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyDown, Mod: mod})
	case tcell.KeyRight:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyRight, Mod: mod})
	case tcell.KeyLeft:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyLeft, Mod: mod})
	case tcell.KeyHome:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyHome, Mod: mod})
	case tcell.KeyEnd:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyEnd, Mod: mod})
	case tcell.KeyDelete:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyDelete, Mod: mod})
	case tcell.KeyPgUp:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyPgUp, Mod: mod})
	case tcell.KeyPgDn:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyPgDown, Mod: mod})
	case tcell.KeyInsert:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyInsert, Mod: mod})
	case tcell.KeyF1:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF1, Mod: mod})
	case tcell.KeyF2:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF2, Mod: mod})
	case tcell.KeyF3:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF3, Mod: mod})
	case tcell.KeyF4:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF4, Mod: mod})
	case tcell.KeyF5:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF5, Mod: mod})
	case tcell.KeyF6:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF6, Mod: mod})
	case tcell.KeyF7:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF7, Mod: mod})
	case tcell.KeyF8:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF8, Mod: mod})
	case tcell.KeyF9:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF9, Mod: mod})
	case tcell.KeyF10:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF10, Mod: mod})
	case tcell.KeyF11:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF11, Mod: mod})
	case tcell.KeyF12:
		return uv.KeyPressEvent(uv.Key{Code: uv.KeyF12, Mod: mod})
	default:
		// Ctrl+letter: tcell Key values 1-26 map to Ctrl+A through Ctrl+Z.
		if ev.Key() >= tcell.KeyCtrlA && ev.Key() <= tcell.KeyCtrlZ {
			letter := rune('a' + ev.Key() - tcell.KeyCtrlA)
			return uv.KeyPressEvent(uv.Key{Code: letter, Mod: mod | uv.ModCtrl})
		}
	}

	// Fallback: space.
	return uv.KeyPressEvent(uv.Key{Code: uv.KeySpace})
}

// Ensure io.Writer is implemented (used by readLoop calling emu.Write).
var _ io.Writer = (*vt.SafeEmulator)(nil)

// QueuedMessageCount reports how many messages are waiting for this pane to
// resume. Read before a wake so a success message can name what the operator's
// action actually delivered: resumePane drains the queue as part of waking, so
// counting afterwards always reports zero (ini-zffi).
func (p *Pane) QueuedMessageCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.messageQueue)
}

// IsWaking reports whether a wake is currently in flight for this pane
// (ini-zffi). The display uses it so a parked pane visibly changes the moment
// the operator's gesture lands, rather than sitting on "[suspended]" for the
// ~1.1s the respawn takes and looking like the keystroke was ignored.
func (p *Pane) IsWaking() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waking
}
